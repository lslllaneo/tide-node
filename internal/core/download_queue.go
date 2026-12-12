package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"tide-node/internal/providers"
)

type DownloadStatus string

const (
	DownloadQueued      DownloadStatus = "queued"
	DownloadRunning     DownloadStatus = "downloading"
	DownloadPaused      DownloadStatus = "paused"
	DownloadCompleted   DownloadStatus = "completed"
	DownloadFailed      DownloadStatus = "failed"
)

// DownloadTask describes a model pull item in the multi-model download queue.
type DownloadTask struct {
	ID         string
	ProviderID string
	ModelID    string
	Status     DownloadStatus
	Percent    float64
	Message    string
	Error      string
	UpdatedAt  time.Time
}

type managedDownload struct {
	task            DownloadTask
	cancel          context.CancelFunc
	pauseRequested  bool
	cancelRequested bool
}

// DownloadQueue orchestrates queued multi-model downloads with Pause, Resume, and Cancel support.
type DownloadQueue struct {
	mgr *Manager

	mu        sync.Mutex
	items     []*managedDownload
	notifyCh  chan struct{}
	stopCh    chan struct{}
	stopOnce  sync.Once
	lastEmit  time.Time
}

func NewDownloadQueue(mgr *Manager) *DownloadQueue {
	q := &DownloadQueue{
		mgr:      mgr,
		notifyCh: make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
	}
	go q.workerLoop()
	return q
}

func (q *DownloadQueue) Stop() {
	q.stopOnce.Do(func() {
		close(q.stopCh)
		q.mu.Lock()
		for _, it := range q.items {
			if it.cancel != nil {
				it.pauseRequested = true
				it.cancel()
			}
		}
		q.mu.Unlock()
	})
}

func downloadTaskID(providerID, modelID string) string {
	return strings.ToLower(strings.TrimSpace(providerID)) + "::" + strings.ToLower(strings.TrimSpace(modelID))
}

func (q *DownloadQueue) signalWorker() {
	select {
	case q.notifyCh <- struct{}{}:
	default:
	}
}

func (q *DownloadQueue) emit(force bool) {
	q.mu.Lock()
	if !force && time.Since(q.lastEmit) < 120*time.Millisecond {
		q.mu.Unlock()
		return
	}
	q.lastEmit = time.Now()
	q.mu.Unlock()
	q.mgr.bus.Publish(Event{Type: EventDownloadQueue})
}

// Snapshot returns an ordered copy of all tasks currently in the queue.
func (q *DownloadQueue) Snapshot() []DownloadTask {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]DownloadTask, 0, len(q.items))
	for _, it := range q.items {
		out = append(out, it.task)
	}
	return out
}

// Enqueue adds a model download to the queue (or resumes it if paused/failed).
// Returns (task, alreadyActive).
func (q *DownloadQueue) Enqueue(providerID, modelID string) (DownloadTask, bool) {
	prov := strings.TrimSpace(providerID)
	if prov == "" {
		prov = "ollama"
	}
	model := strings.TrimSpace(modelID)
	id := downloadTaskID(prov, model)

	q.mu.Lock()
	for _, it := range q.items {
		if it.task.ID == id {
			switch it.task.Status {
			case DownloadQueued, DownloadRunning:
				cp := it.task
				q.mu.Unlock()
				return cp, true
			case DownloadPaused, DownloadFailed, DownloadCompleted:
				it.task.Status = DownloadQueued
				it.task.Error = ""
				it.task.Message = "排队等待继续下载..."
				it.task.UpdatedAt = time.Now()
				it.pauseRequested = false
				it.cancelRequested = false
				cp := it.task
				q.mu.Unlock()
				q.emit(true)
				q.signalWorker()
				return cp, false
			}
		}
	}

	item := &managedDownload{
		task: DownloadTask{
			ID:         id,
			ProviderID: prov,
			ModelID:    model,
			Status:     DownloadQueued,
			Message:    "排队等待下载...",
			UpdatedAt:  time.Now(),
		},
	}
	q.items = append(q.items, item)
	cp := item.task
	q.mu.Unlock()

	q.mgr.Log(LogInfo, prov, fmt.Sprintf("已加入下载队列: %s", model))
	q.emit(true)
	q.signalWorker()
	return cp, false
}

// Pause pauses an active or queued download while preserving downloaded chunks/blobs on disk.
func (q *DownloadQueue) Pause(taskID string) bool {
	q.mu.Lock()
	for _, it := range q.items {
		if it.task.ID != taskID {
			continue
		}
		switch it.task.Status {
		case DownloadRunning:
			it.pauseRequested = true
			it.task.Message = "正在暂停并保存断点..."
			it.task.UpdatedAt = time.Now()
			cancel := it.cancel
			q.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			q.emit(true)
			return true
		case DownloadQueued:
			it.task.Status = DownloadPaused
			it.task.Message = "已暂停（点击继续可恢复下载）"
			it.task.UpdatedAt = time.Now()
			q.mu.Unlock()
			q.emit(true)
			return true
		}
	}
	q.mu.Unlock()
	return false
}

// Resume moves a paused or failed task back into the active download queue.
func (q *DownloadQueue) Resume(taskID string) bool {
	q.mu.Lock()
	for _, it := range q.items {
		if it.task.ID != taskID {
			continue
		}
		if it.task.Status == DownloadPaused || it.task.Status == DownloadFailed {
			it.task.Status = DownloadQueued
			it.task.Error = ""
			it.task.Message = "已恢复，排队继续下载..."
			it.task.UpdatedAt = time.Now()
			it.pauseRequested = false
			it.cancelRequested = false
			q.mu.Unlock()
			q.emit(true)
			q.signalWorker()
			return true
		}
	}
	q.mu.Unlock()
	return false
}

// Cancel stops (if running) and removes a task from the queue.
func (q *DownloadQueue) Cancel(taskID string) bool {
	q.mu.Lock()
	for i, it := range q.items {
		if it.task.ID != taskID {
			continue
		}
		if it.task.Status == DownloadRunning {
			it.cancelRequested = true
			it.pauseRequested = false
			cancel := it.cancel
			q.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			q.emit(true)
			return true
		}
		q.items = append(q.items[:i], q.items[i+1:]...)
		q.mu.Unlock()
		q.emit(true)
		return true
	}
	q.mu.Unlock()
	return false
}

// ClearFinished removes all completed and failed tasks from the visible queue.
func (q *DownloadQueue) ClearFinished() {
	q.mu.Lock()
	next := make([]*managedDownload, 0, len(q.items))
	for _, it := range q.items {
		if it.task.Status == DownloadCompleted || it.task.Status == DownloadFailed {
			continue
		}
		next = append(next, it)
	}
	q.items = next
	q.mu.Unlock()
	q.emit(true)
}

func (q *DownloadQueue) nextQueued() *managedDownload {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, it := range q.items {
		if it.task.Status == DownloadQueued {
			return it
		}
	}
	return nil
}

func (q *DownloadQueue) workerLoop() {
	for {
		select {
		case <-q.stopCh:
			return
		default:
		}

		item := q.nextQueued()
		if item == nil {
			select {
			case <-q.stopCh:
				return
			case <-q.notifyCh:
				continue
			}
		}

		q.runOne(item)
	}
}

func (q *DownloadQueue) runOne(item *managedDownload) {
	ctx, cancel := context.WithCancel(q.mgr.rootCtx)
	q.mu.Lock()
	if item.task.Status != DownloadQueued {
		q.mu.Unlock()
		cancel()
		return
	}
	item.cancel = cancel
	item.pauseRequested = false
	item.cancelRequested = false
	item.task.Status = DownloadRunning
	item.task.Error = ""
	if item.task.Percent <= 0 {
		item.task.Message = "准备下载..."
	} else {
		item.task.Message = "正在断点续传..."
	}
	item.task.UpdatedAt = time.Now()
	provID := item.task.ProviderID
	modelID := item.task.ModelID
	q.mu.Unlock()
	q.emit(true)

	p, ok := q.mgr.registry.Get(provID)
	var err error
	if !ok {
		err = fmt.Errorf("未找到引擎: %s", provID)
	} else if mm, ok := p.(providers.ModelManager); !ok {
		err = fmt.Errorf("引擎 %s 不支持模型拉取", provID)
	} else {
		ch := make(chan providers.Progress, 32)
		var progWG sync.WaitGroup
		progWG.Add(1)
		go func() {
			defer progWG.Done()
			for prog := range ch {
				q.mu.Lock()
				if item.task.Status == DownloadRunning {
					if prog.Percent > 0 {
						item.task.Percent = prog.Percent
					}
					if prog.Message != "" {
						item.task.Message = prog.Message
					}
					item.task.UpdatedAt = time.Now()
				}
				q.mu.Unlock()
				q.emit(false)
			}
		}()
		err = mm.PullModel(ctx, modelID, ch)
		close(ch)
		progWG.Wait()
	}
	cancel()

	q.mu.Lock()
	item.cancel = nil
	paused := item.pauseRequested
	cancelled := item.cancelRequested
	if err == nil {
		item.task.Status = DownloadCompleted
		item.task.Percent = 100
		item.task.Message = "下载与完整性校验完成"
		item.task.Error = ""
		item.task.UpdatedAt = time.Now()
		q.mu.Unlock()
		q.mgr.Log(LogInfo, provID, fmt.Sprintf("模型 %s 下载并校验完成", modelID))
		q.mgr.Notify("模型下载完成", fmt.Sprintf("%s 已下载并校验完成，可前往模型页开启。", modelID))
		q.mgr.bus.Publish(Event{Type: EventProviderUpdated, Provider: provID})
		q.emit(true)
		return
	}

	if cancelled {
		// Remove cancelled task from queue.
		for i, it := range q.items {
			if it == item {
				q.items = append(q.items[:i], q.items[i+1:]...)
				break
			}
		}
		q.mu.Unlock()
		q.mgr.Log(LogWarn, provID, fmt.Sprintf("模型 %s 下载已取消", modelID))
		q.emit(true)
		return
	}

	if paused || errors.Is(err, context.Canceled) {
		item.task.Status = DownloadPaused
		item.task.Error = ""
		item.task.Message = "已暂停（已保留断点分片，点击继续即可续传）"
		item.task.UpdatedAt = time.Now()
		q.mu.Unlock()
		q.mgr.Log(LogInfo, provID, fmt.Sprintf("模型 %s 下载已暂停 (%.0f%%)", modelID, item.task.Percent))
		q.emit(true)
		return
	}

	item.task.Status = DownloadFailed
	item.task.Error = err.Error()
	item.task.Message = "下载失败: " + err.Error()
	item.task.UpdatedAt = time.Now()
	q.mu.Unlock()
	q.mgr.Log(LogError, provID, fmt.Sprintf("拉取模型 %s 失败: %v", modelID, err))
	q.emit(true)
}
