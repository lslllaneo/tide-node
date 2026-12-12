package process

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	chunkedMinBytes  int64 = 4 * 1024 * 1024 // Enable multi-threaded chunked download for files >= 4 MB
	defaultChunkSize int64 = 4 * 1024 * 1024 // 4 MB chunks for fine-grained pause/resume
	defaultWorkers         = 6               // 6 concurrent HTTP range streams
	maxChunkRetries        = 3
)

type chunkDownloadMeta struct {
	TotalSize int64  `json:"total_size"`
	ChunkSize int64  `json:"chunk_size"`
	Done      []bool `json:"done"`
}

// DownloadFile downloads rawURL to destPath with automatic multi-threaded chunked concurrency
// (for Range-capable files >= 4MB), persistent chunk-level pause/resume, strict byte-length verification,
// and optional SHA256 integrity verification.
func DownloadFile(ctx context.Context, rawURL, destPath, expectedSHA256 string, progress ProgressFunc) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	partPath := destPath + ".part"
	metaPath := partPath + ".meta.json"

	totalSize, supportsRange := probeDownloadMeta(ctx, rawURL)
	if ctx.Err() != nil {
		return ctx.Err()
	}

	var dlErr error
	if supportsRange && totalSize >= chunkedMinBytes {
		dlErr = downloadFileChunked(ctx, rawURL, partPath, metaPath, totalSize, progress)
	} else {
		dlErr = downloadFileSingle(ctx, rawURL, partPath, totalSize, progress)
	}
	if dlErr != nil {
		return dlErr
	}

	// Verify final file size whenever totalSize is known.
	if totalSize > 0 {
		if st, err := os.Stat(partPath); err != nil {
			return err
		} else if st.Size() != totalSize {
			return fmt.Errorf("文件大小不完整: 实际 %d 字节，预期 %d 字节", st.Size(), totalSize)
		}
	}

	// Verify SHA256 integrity before promoting .part to final destination.
	if strings.TrimSpace(expectedSHA256) != "" {
		if progress != nil {
			progress("verifying", 99.5, "正在校验 SHA256 完整性...")
		}
		if err := VerifySHA256(partPath, expectedSHA256); err != nil {
			_ = os.Remove(partPath)
			_ = os.Remove(metaPath)
			return err
		}
	}

	_ = os.Remove(metaPath)
	_ = os.Remove(destPath)
	if err := os.Rename(partPath, destPath); err != nil {
		return err
	}
	if progress != nil {
		progress("downloading", 100, "下载与校验完成")
	}
	return nil
}

func probeDownloadMeta(ctx context.Context, rawURL string) (totalSize int64, supportsRange bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	// 1. Try HEAD first (fast & lightweight).
	if req, err := http.NewRequestWithContext(probeCtx, http.MethodHead, rawURL, nil); err == nil {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if resp.ContentLength > 0 {
					totalSize = resp.ContentLength
				}
				if strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes") {
					supportsRange = true
				}
				if totalSize > 0 && supportsRange {
					return totalSize, true
				}
			}
		}
	}

	// 2. Fallback: probe Range: bytes=0-0 (works even when CDNs omit Accept-Ranges on HEAD or reject HEAD).
	if req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, rawURL, nil); err == nil {
		req.Header.Set("Range", "bytes=0-0")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_, _ = io.CopyN(io.Discard, resp.Body, 16)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusPartialContent {
				supportsRange = true
				if cr := resp.Header.Get("Content-Range"); cr != "" {
					// Format: "bytes 0-0/12345678"
					if idx := strings.LastIndex(cr, "/"); idx >= 0 {
						if sz, pErr := strconv.ParseInt(strings.TrimSpace(cr[idx+1:]), 10, 64); pErr == nil && sz > 0 {
							totalSize = sz
						}
					}
				}
			} else if resp.StatusCode == http.StatusOK && resp.ContentLength > 0 && totalSize == 0 {
				totalSize = resp.ContentLength
			}
		}
	}
	return totalSize, supportsRange
}

func downloadFileChunked(ctx context.Context, rawURL, partPath, metaPath string, totalSize int64, progress ProgressFunc) error {
	chunkSize := defaultChunkSize
	numChunks := int((totalSize + chunkSize - 1) / chunkSize)
	if numChunks < 1 {
		numChunks = 1
	}

	// Load existing chunk bitmap if compatible, otherwise initialize fresh sparse file.
	var meta chunkDownloadMeta
	resumed := false
	if b, err := os.ReadFile(metaPath); err == nil {
		if json.Unmarshal(b, &meta) == nil &&
			meta.TotalSize == totalSize &&
			meta.ChunkSize == chunkSize &&
			len(meta.Done) == numChunks {
			if st, statErr := os.Stat(partPath); statErr == nil && st.Size() == totalSize {
				resumed = true
			}
		}
	}

	var f *os.File
	var err error
	if resumed {
		f, err = os.OpenFile(partPath, os.O_RDWR, 0o644)
	} else {
		meta = chunkDownloadMeta{
			TotalSize: totalSize,
			ChunkSize: chunkSize,
			Done:      make([]bool, numChunks),
		}
		f, err = os.OpenFile(partPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
		if err == nil {
			if tErr := f.Truncate(totalSize); tErr != nil {
				_ = f.Close()
				return tErr
			}
		}
	}
	if err != nil {
		return err
	}
	defer f.Close()

	var alreadyDone int64
	pending := make([]int, 0, numChunks)
	for i := 0; i < numChunks; i++ {
		cLen := chunkByteLen(i, chunkSize, totalSize)
		if meta.Done[i] {
			alreadyDone += cLen
		} else {
			pending = append(pending, i)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	workers := defaultWorkers
	if len(pending) < workers {
		workers = len(pending)
	}

	var metaMu sync.Mutex
	persistMeta := func() {
		metaMu.Lock()
		b, _ := json.Marshal(&meta)
		metaMu.Unlock()
		tmp := metaPath + ".tmp"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, metaPath)
		}
	}
	if !resumed {
		persistMeta()
	}

	var completedBytes atomic.Int64
	completedBytes.Store(alreadyDone)
	var sessionBytes atomic.Int64
	startTime := time.Now()

	reportMu := sync.Mutex{}
	lastReport := time.Time{}
	emitProgress := func(force bool) {
		if progress == nil {
			return
		}
		reportMu.Lock()
		if !force && time.Since(lastReport) < 180*time.Millisecond {
			reportMu.Unlock()
			return
		}
		lastReport = time.Now()
		reportMu.Unlock()

		doneNow := completedBytes.Load()
		if doneNow > totalSize {
			doneNow = totalSize
		}
		pct := float64(doneNow) * 100.0 / float64(totalSize)
		elapsed := time.Since(startTime).Seconds()
		speedMBs := 0.0
		if elapsed > 0.25 {
			speedMBs = float64(sessionBytes.Load()) / (1024 * 1024) / elapsed
		}
		msg := fmt.Sprintf("%d 线程 %.1f / %.1f MB", workers, float64(doneNow)/(1024*1024), float64(totalSize)/(1024*1024))
		if speedMBs >= 0.05 {
			msg += fmt.Sprintf(" (%.1f MB/s)", speedMBs)
		}
		progress("downloading", pct, msg)
	}
	emitProgress(true)

	workCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	jobs := make(chan int, len(pending))
	for _, idx := range pending {
		jobs <- idx
	}
	close(jobs)

	var firstErr error
	var errMu sync.Mutex
	setErr := func(e error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
			cancelAll()
		}
		errMu.Unlock()
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64*1024)
			for chunkIdx := range jobs {
				if workCtx.Err() != nil {
					return
				}
				start := int64(chunkIdx) * chunkSize
				cLen := chunkByteLen(chunkIdx, chunkSize, totalSize)
				end := start + cLen - 1

				var chunkErr error
				for attempt := 0; attempt < maxChunkRetries; attempt++ {
					if workCtx.Err() != nil {
						return
					}
					var deltaWritten int64
					chunkErr = fetchRangeToFile(workCtx, rawURL, f, start, end, buf, func(n int64) {
						deltaWritten += n
						completedBytes.Add(n)
						sessionBytes.Add(n)
						emitProgress(false)
					})
					if chunkErr == nil {
						metaMu.Lock()
						meta.Done[chunkIdx] = true
						metaMu.Unlock()
						persistMeta()
						break
					}
					// Roll back partial byte count for this failed attempt before retrying.
					if deltaWritten > 0 {
						completedBytes.Add(-deltaWritten)
						sessionBytes.Add(-deltaWritten)
					}
					if errors.Is(chunkErr, context.Canceled) || workCtx.Err() != nil {
						break
					}
					select {
					case <-workCtx.Done():
						return
					case <-time.After(time.Duration(attempt+1) * 400 * time.Millisecond):
					}
				}
				if chunkErr != nil {
					setErr(chunkErr)
					return
				}
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return firstErr
	}
	emitProgress(true)
	return nil
}

func chunkByteLen(idx int, chunkSize, totalSize int64) int64 {
	start := int64(idx) * chunkSize
	rem := totalSize - start
	if rem > chunkSize {
		return chunkSize
	}
	return rem
}

func fetchRangeToFile(ctx context.Context, rawURL string, f *os.File, start, end int64, buf []byte, onBytes func(int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("分片下载失败 (bytes=%d-%d): HTTP %d", start, end, resp.StatusCode)
	}

	expected := end - start + 1
	var got int64
	for got < expected {
		toRead := int64(len(buf))
		if rem := expected - got; rem < toRead {
			toRead = rem
		}
		n, rErr := resp.Body.Read(buf[:toRead])
		if n > 0 {
			if _, wErr := f.WriteAt(buf[:n], start+got); wErr != nil {
				return wErr
			}
			got += int64(n)
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return rErr
		}
	}
	if got != expected {
		return fmt.Errorf("分片不完整 (bytes=%d-%d): 实际 %d / 预期 %d", start, end, got, expected)
	}
	return nil
}

func downloadFileSingle(ctx context.Context, rawURL, partPath string, knownTotal int64, progress ProgressFunc) error {
	var offset int64
	if st, err := os.Stat(partPath); err == nil {
		offset = st.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		_ = os.Remove(partPath)
		return downloadFileSingle(ctx, rawURL, partPath, knownTotal, progress)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	flags := os.O_CREATE | os.O_WRONLY
	if resp.StatusCode == http.StatusPartialContent && offset > 0 {
		flags |= os.O_APPEND
	} else {
		offset = 0
		flags |= os.O_TRUNC
	}

	f, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return err
	}

	total := resp.ContentLength
	if total > 0 && offset > 0 {
		total += offset
	}
	if total <= 0 && knownTotal > 0 {
		total = knownTotal
	}
	written := offset
	buf := make([]byte, 64*1024)
	lastReport := time.Time{}

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				_ = f.Close()
				return wErr
			}
			written += int64(n)
			if progress != nil && time.Since(lastReport) >= 180*time.Millisecond {
				lastReport = time.Now()
				pct := 0.0
				if total > 0 {
					pct = float64(written) * 100.0 / float64(total)
				}
				progress("downloading", pct, fmt.Sprintf("下载中 %.1f MB / %.1f MB", float64(written)/(1024*1024), float64(total)/(1024*1024)))
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = f.Close()
			return rErr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	if total > 0 && written != total {
		return fmt.Errorf("下载中断不完整: 已写入 %d / %d 字节", written, total)
	}
	return nil
}

// VerifySHA256 computes the SHA-256 hex digest of path and verifies it matches expected (case-insensitive).
func VerifySHA256(path, expected string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, strings.TrimSpace(expected)) {
		return fmt.Errorf("SHA256 校验失败: got %s, want %s", got, expected)
	}
	return nil
}
