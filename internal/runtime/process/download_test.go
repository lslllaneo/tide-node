package process

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadFile_ChunkedConcurrentResumeAndSHA256(t *testing.T) {
	// 10 MB synthetic payload (> 4 MB chunk threshold -> triggers multi-threaded chunked download)
	payload := make([]byte, 10*1024*1024+12345)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xFF)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	var rangeRequests atomic.Int32
	var cancelAfterFirst atomic.Bool
	var cancelFn context.CancelFunc

	rt := rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodHead {
			h := make(http.Header)
			h.Set("Accept-Ranges", "bytes")
			h.Set("Content-Length", strconv.Itoa(len(payload)))
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        h,
				ContentLength: int64(len(payload)),
				Body:          io.NopCloser(bytes.NewReader(nil)),
			}, nil
		}
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			spec := strings.TrimPrefix(rng, "bytes=")
			parts := strings.Split(spec, "-")
			start, _ := strconv.Atoi(parts[0])
			end := len(payload) - 1
			if len(parts) > 1 && parts[1] != "" {
				end, _ = strconv.Atoi(parts[1])
			}
			if end >= len(payload) {
				end = len(payload) - 1
			}
			slice := payload[start : end+1]
			n := rangeRequests.Add(1)
			if cancelAfterFirst.Load() && n >= 2 && cancelFn != nil {
				cancelFn()
			}
			h := make(http.Header)
			h.Set("Accept-Ranges", "bytes")
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			h.Set("Content-Length", strconv.Itoa(len(slice)))
			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				Header:        h,
				ContentLength: int64(len(slice)),
				Body:          io.NopCloser(bytes.NewReader(slice)),
			}, nil
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        make(http.Header),
			ContentLength: int64(len(payload)),
			Body:          io.NopCloser(bytes.NewReader(payload)),
		}, nil
	})

	prev := http.DefaultClient.Transport
	http.DefaultClient.Transport = rt
	t.Cleanup(func() { http.DefaultClient.Transport = prev })

	dest := filepath.Join(t.TempDir(), "weights.bin")

	// 1. Simulate pausing mid-download after first chunk completes.
	ctx1, c1 := context.WithCancel(context.Background())
	cancelFn = c1
	cancelAfterFirst.Store(true)
	err := DownloadFile(ctx1, "https://mock.local/weights.bin", dest, wantSHA, nil)
	if err == nil {
		// In fast in-memory runs all 3 chunks may finish before cancel fires; handle both cleanly.
		if _, statErr := os.Stat(dest); statErr != nil {
			t.Fatalf("unexpected nil err without dest file")
		}
	} else {
		// Verify dest was NOT promoted prematurely while paused.
		if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
			t.Fatalf("dest file must not exist after paused/canceled download")
		}
		// 2. Resume to completion with SHA256 verification.
		cancelAfterFirst.Store(false)
		if err := DownloadFile(context.Background(), "https://mock.local/weights.bin", dest, wantSHA, nil); err != nil {
			t.Fatalf("resumed DownloadFile failed: %v", err)
		}
	}

	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded bytes mismatch (err=%v, len=%d/%d)", err, len(got), len(payload))
	}
	if rangeRequests.Load() < 3 {
		t.Fatalf("expected multi-chunk Range requests (>=3), got %d", rangeRequests.Load())
	}

	// 3. SHA256 mismatch must fail and remove destination/part.
	badDest := filepath.Join(t.TempDir(), "bad.bin")
	badSHA := strings.Repeat("0", 64)
	if err := DownloadFile(context.Background(), "https://mock.local/weights.bin", badDest, badSHA, nil); err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("expected SHA256 failure, got %v", err)
	}
	if _, statErr := os.Stat(badDest); !os.IsNotExist(statErr) {
		t.Fatalf("corrupted file must not exist after SHA256 mismatch")
	}
}
