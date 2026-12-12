package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type LogLevel string

const (
	LogInfo  LogLevel = "INFO"
	LogWarn  LogLevel = "WARN"
	LogError LogLevel = "ERROR"
	LogAudit LogLevel = "AUDIT"
)

// LogEntry is a single structured record kept inside the fixed-capacity RingLog.
type LogEntry struct {
	Seq       uint64    `json:"seq"`
	Timestamp time.Time `json:"timestamp"`
	Level     LogLevel  `json:"level"`
	Source    string    `json:"source"`
	Message   string    `json:"message"`
}

// RingLog is a thread-safe, fixed-capacity circular log buffer preventing unbounded memory growth,
// with an optional size-rotating file sink so crash/startup logs survive restarts.
type RingLog struct {
	mu      sync.RWMutex
	entries []LogEntry
	cap     int
	head    int
	count   int
	nextSeq uint64

	fileMu   sync.Mutex
	file     *os.File
	filePath string
	fileSize int64
	maxBytes int64
}

func NewRingLog(capacity int) *RingLog {
	if capacity <= 0 {
		capacity = 500
	}
	return &RingLog{
		entries: make([]LogEntry, capacity),
		cap:     capacity,
	}
}

// EnableFileSink attaches an append-only rotating log file at path (defaults to 5 MB cap).
func (r *RingLog) EnableFileSink(path string, maxBytes int64) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = 5 * 1024 * 1024
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	var curSize int64
	if st, err := f.Stat(); err == nil {
		curSize = st.Size()
	}

	r.fileMu.Lock()
	if r.file != nil {
		_ = r.file.Close()
	}
	r.file = f
	r.filePath = path
	r.fileSize = curSize
	r.maxBytes = maxBytes
	r.fileMu.Unlock()
	return nil
}

// FilePath returns the active persistent log file path, or "" if file logging is not enabled.
func (r *RingLog) FilePath() string {
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	return r.filePath
}

// Close flushes and closes the persistent log file if open.
func (r *RingLog) Close() error {
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

func (r *RingLog) Add(level LogLevel, source, message string) LogEntry {
	r.mu.Lock()
	r.nextSeq++
	entry := LogEntry{
		Seq:       r.nextSeq,
		Timestamp: time.Now(),
		Level:     level,
		Source:    source,
		Message:   message,
	}
	if r.count < r.cap {
		idx := (r.head + r.count) % r.cap
		r.entries[idx] = entry
		r.count++
	} else {
		r.entries[r.head] = entry
		r.head = (r.head + 1) % r.cap
	}
	r.mu.Unlock()

	r.writeToFile(entry)
	return entry
}

func (r *RingLog) writeToFile(e LogEntry) {
	r.fileMu.Lock()
	defer r.fileMu.Unlock()
	if r.file == nil {
		return
	}
	line := fmt.Sprintf("%s [%s] [%s] %s\n",
		e.Timestamp.Format("2006-01-02 15:04:05"), e.Level, e.Source, e.Message)
	n, err := r.file.WriteString(line)
	if err != nil {
		return
	}
	r.fileSize += int64(n)
	if r.maxBytes > 0 && r.fileSize >= r.maxBytes {
		_ = r.file.Close()
		prevPath := strings.TrimSuffix(r.filePath, filepath.Ext(r.filePath)) + ".prev" + filepath.Ext(r.filePath)
		_ = os.Remove(prevPath)
		_ = os.Rename(r.filePath, prevPath)
		if f, openErr := os.OpenFile(r.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); openErr == nil {
			r.file = f
			r.fileSize = 0
		} else {
			r.file = nil
		}
	}
}

// SnapshotNewestFirst returns entries from newest to oldest (ideal for live log panels).
func (r *RingLog) SnapshotNewestFirst() []LogEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]LogEntry, r.count)
	for i := 0; i < r.count; i++ {
		idx := (r.head + r.count - 1 - i) % r.cap
		out[i] = r.entries[idx]
	}
	return out
}

// SnapshotOldestFirst returns entries in chronological order.
func (r *RingLog) SnapshotOldestFirst() []LogEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]LogEntry, r.count)
	for i := 0; i < r.count; i++ {
		idx := (r.head + i) % r.cap
		out[i] = r.entries[idx]
	}
	return out
}

func (r *RingLog) Clear() {
	r.mu.Lock()
	r.head = 0
	r.count = 0
	r.mu.Unlock()
}

func (r *RingLog) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.count
}
