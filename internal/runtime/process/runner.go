//go:build windows

package process

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ProgressFunc receives stage, percentage (0..100), and human-readable status message.
type ProgressFunc func(stage string, percent float64, message string)

// Runner supervises a hidden Windows child process attached to a Job Object
// so child processes cannot become orphans if Tide Node exits unexpectedly.
type Runner struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	job      windows.Handle
	running  bool
	lastLine string
	onLog    func(line string)
}

func NewRunner(onLog func(line string)) *Runner {
	return &Runner{onLog: onLog}
}

type StartOptions struct {
	Binary string
	Args   []string
	Dir    string
	Env    []string
}

func (r *Runner) Start(ctx context.Context, opts StartOptions) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return nil
	}
	if opts.Binary == "" {
		return fmt.Errorf("empty binary path")
	}

	cmd := exec.Command(opts.Binary, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = append(os.Environ(), opts.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	job, jobErr := createKillOnCloseJob()
	if err := cmd.Start(); err != nil {
		if jobErr == nil && job != 0 {
			_ = windows.CloseHandle(job)
		}
		return fmt.Errorf("start %s: %w", filepath.Base(opts.Binary), err)
	}

	if jobErr == nil && job != 0 {
		if assignErr := assignProcessToJob(job, cmd.Process.Pid); assignErr != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}

	r.cmd = cmd
	r.job = job
	r.running = true
	r.lastLine = ""

	go r.readPipe(stdout)
	go r.readPipe(stderr)
	go func() {
		_ = cmd.Wait()
		r.mu.Lock()
		if r.cmd == cmd {
			r.running = false
			r.cmd = nil
			if r.job != 0 {
				_ = windows.CloseHandle(r.job)
				r.job = 0
			}
		}
		r.mu.Unlock()
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(150 * time.Millisecond):
		return nil
	}
}

func (r *Runner) Stop(ctx context.Context) error {
	r.mu.Lock()
	cmd := r.cmd
	job := r.job
	running := r.running
	r.job = 0
	r.running = false
	r.cmd = nil
	r.mu.Unlock()

	if !running || cmd == nil {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
		return nil
	}

	if job != 0 {
		// Closing a KILL_ON_JOB_CLOSE job terminates the entire process tree cleanly.
		_ = windows.TerminateJobObject(job, 0)
		_ = windows.CloseHandle(job)
	} else if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}

func (r *Runner) IsRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

func (r *Runner) LastOutput() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastLine
}

func (r *Runner) readPipe(rc io.ReadCloser) {
	scanner := bufio.NewScanner(rc)
	buf := make([]byte, 0, 16*1024)
	scanner.Buffer(buf, 256*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			r.mu.Lock()
			r.lastLine = line
			r.mu.Unlock()
			if r.onLog != nil {
				r.onLog(line)
			}
		}
	}
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func assignProcessToJob(job windows.Handle, pid int) error {
	hProc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(hProc)
	return windows.AssignProcessToJobObject(job, hProc)
}

// DownloadFile downloads url to destPath with resume support and optional SHA256 verification.
func DownloadFile(ctx context.Context, rawURL, destPath, expectedSHA256 string, progress ProgressFunc) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	partPath := destPath + ".part"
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
		offset = 0
		_ = os.Remove(partPath)
		return DownloadFile(ctx, rawURL, destPath, expectedSHA256, progress)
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
			if progress != nil && time.Since(lastReport) >= 200*time.Millisecond {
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

	if expectedSHA256 != "" {
		if err := verifySHA256(partPath, expectedSHA256); err != nil {
			_ = os.Remove(partPath)
			return err
		}
	}

	if progress != nil {
		progress("downloading", 100, "下载完成")
	}
	_ = os.Remove(destPath)
	return os.Rename(partPath, destPath)
}

func verifySHA256(path, expected string) error {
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

// ExtractZip extracts zipPath safely into destDir with Zip-Slip protection.
func ExtractZip(ctx context.Context, zipPath, destDir string, progress ProgressFunc) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)

	total := len(zr.File)
	for i, f := range zr.File {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		target := filepath.Clean(filepath.Join(destDir, f.Name))
		if !strings.HasPrefix(target, cleanDest) && target != filepath.Clean(destDir) {
			return fmt.Errorf("illegal zip path: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cpErr := io.Copy(out, rc)
		_ = rc.Close()
		_ = out.Close()
		if cpErr != nil {
			return cpErr
		}
		if progress != nil && total > 0 {
			progress("extracting", float64(i+1)*100.0/float64(total), fmt.Sprintf("解压中 (%d/%d): %s", i+1, total, filepath.Base(f.Name)))
		}
	}
	return nil
}

// ExtractZipSubdir extracts only entries under a matching sub-directory marker (e.g. "/machine-learning/")
// directly into destDir, stripping the leading archive prefix, with Zip-Slip protection.
func ExtractZipSubdir(ctx context.Context, zipPath, subdirMarker, destDir string, progress ProgressFunc) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	marker := "/" + strings.Trim(strings.ReplaceAll(subdirMarker, `\`, "/"), "/") + "/"

	var matched []*zip.File
	for _, f := range zr.File {
		norm := "/" + strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		if strings.Contains(norm, marker) {
			matched = append(matched, f)
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("压缩包中未找到目录 %s", subdirMarker)
	}

	for i, f := range matched {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		norm := "/" + strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		_, rel, ok := strings.Cut(norm, marker)
		if !ok || rel == "" {
			continue
		}
		target := filepath.Clean(filepath.Join(destDir, filepath.FromSlash(rel)))
		if !strings.HasPrefix(target, cleanDest) && target != filepath.Clean(destDir) {
			return fmt.Errorf("illegal zip path: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, cpErr := io.Copy(out, rc)
		_ = rc.Close()
		_ = out.Close()
		if cpErr != nil {
			return cpErr
		}
		if progress != nil {
			progress("extracting", float64(i+1)*100.0/float64(len(matched)), fmt.Sprintf("解压源码 (%d/%d): %s", i+1, len(matched), filepath.Base(target)))
		}
	}
	return nil
}

// RunCommandHidden runs a short-lived Windows command without flashing a console window,
// streaming combined stdout/stderr line-by-line to onLine.
func RunCommandHidden(ctx context.Context, opts StartOptions, onLine func(string)) error {
	cmd := exec.CommandContext(ctx, opts.Binary, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = append(os.Environ(), opts.Env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	buf := make([]byte, 0, 16*1024)
	scanner.Buffer(buf, 256*1024)
	var lastErrLine string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lastErrLine = line
		if onLine != nil {
			onLine(line)
		}
	}
	if err := cmd.Wait(); err != nil {
		if lastErrLine != "" {
			return fmt.Errorf("%w (%s)", err, lastErrLine)
		}
		return err
	}
	return nil
}
