package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Scheduler handles automatic process-avoidance DND switching and idle webhook notifications.
type Scheduler struct {
	mgr *Manager

	mu            sync.Mutex
	autoDNDActive bool
	matchedProc   string
	lastSeenAt    time.Time
	webhookSent   bool
	cancel        context.CancelFunc
}

func NewScheduler(mgr *Manager) *Scheduler {
	return &Scheduler{mgr: mgr}
}

func (s *Scheduler) Start(parent context.Context) {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.mu.Unlock()

	go s.runLoop(ctx)
}

func (s *Scheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Scheduler) runLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// Brief delay after startup before evaluating idle webhook.
	bootTimer := time.NewTimer(15 * time.Second)
	defer bootTimer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-bootTimer.C:
			s.trySendIdleWebhook(ctx)
		case <-ticker.C:
			s.checkAvoidProcesses(ctx)
		}
	}
}

func (s *Scheduler) checkAvoidProcesses(ctx context.Context) {
	cfg := s.mgr.Config()
	if len(cfg.Schedule.AvoidProcesses) == 0 {
		s.mu.Lock()
		wasAuto := s.autoDNDActive
		s.autoDNDActive = false
		s.matchedProc = ""
		s.mu.Unlock()
		if wasAuto && s.mgr.State() == StateDND {
			_ = s.mgr.SetDND(ctx, false, "避让名单已清空，自动恢复算力模式")
		}
		return
	}

	// Don't scan when shutting down.
	st := s.mgr.State()
	if st == StateShuttingDown || st == StateInitializing {
		return
	}

	running, err := ListRunningProcesses()
	if err != nil {
		return
	}
	runningSet := make(map[string]struct{}, len(running))
	for _, p := range running {
		runningSet[strings.ToLower(p)] = struct{}{}
	}

	matched := ""
	for _, avoid := range cfg.Schedule.AvoidProcesses {
		name := strings.TrimSpace(avoid)
		if name == "" {
			continue
		}
		if _, ok := runningSet[strings.ToLower(name)]; ok {
			matched = name
			break
		}
	}

	s.mu.Lock()
	if matched != "" {
		s.lastSeenAt = time.Now()
		needTrigger := !s.autoDNDActive && st == StateReady
		if needTrigger {
			s.autoDNDActive = true
			s.matchedProc = matched
		}
		s.mu.Unlock()
		if needTrigger {
			_ = s.mgr.SetDND(ctx, true, fmt.Sprintf("检测到避让进程 %s，自动切入勿扰并释放显存", matched))
			s.mgr.Notify("已自动切入勿扰模式", fmt.Sprintf("检测到 %s 启动，已释放显卡显存并暂停外部 GPU 请求。", matched))
		}
		return
	}

	// No avoided process currently running.
	if s.autoDNDActive {
		idleSec := cfg.Schedule.ResumeIdleSeconds
		if idleSec <= 0 {
			idleSec = 180
		}
		if time.Since(s.lastSeenAt) >= time.Duration(idleSec)*time.Second {
			prevProc := s.matchedProc
			s.autoDNDActive = false
			s.matchedProc = ""
			s.mu.Unlock()
			if s.mgr.State() == StateDND {
				_ = s.mgr.SetDND(ctx, false, fmt.Sprintf("避让进程 %s 已退出并空闲 %d 秒，自动恢复算力模式", prevProc, idleSec))
				s.mgr.Notify("已恢复算力服务模式", fmt.Sprintf("%s 已退出并空闲，局域网算力节点重新上线。", prevProc))
				s.trySendIdleWebhook(ctx)
			}
			return
		}
	}
	s.mu.Unlock()
}

// ResetManualDND clears the auto-DND flag whenever the user manually toggles mode.
func (s *Scheduler) ResetManualDND() {
	s.mu.Lock()
	s.autoDNDActive = false
	s.matchedProc = ""
	s.mu.Unlock()
}

func (s *Scheduler) trySendIdleWebhook(ctx context.Context) {
	cfg := s.mgr.Config()
	url := strings.TrimSpace(cfg.Schedule.IdleWebhookURL)
	if url == "" {
		return
	}
	if s.mgr.State() != StateReady {
		return
	}
	gpu := s.mgr.SampleGPU()
	if gpu.Available && gpu.UtilGPU > 35 {
		return
	}

	payload := s.mgr.HealthPayload(ctx)
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "TideNode/1.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.mgr.Log(LogWarn, "scheduler", fmt.Sprintf("空闲 Webhook 通知失败: %v", err))
		return
	}
	_ = resp.Body.Close()
	s.mu.Lock()
	s.webhookSent = true
	s.mu.Unlock()
	s.mgr.Log(LogInfo, "scheduler", fmt.Sprintf("已发送开机/空闲补扫 Webhook 至 %s (HTTP %d)", url, resp.StatusCode))
}
