package core

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
	"tide-node/internal/version"
)

// NodeState represents the global lifecycle state of the compute node.
type NodeState string

const (
	StateInitializing NodeState = "initializing"
	StateReady        NodeState = "ready"
	StateDND          NodeState = "dnd"
	StateShuttingDown NodeState = "shutting_down"
)

// GatewayController decouples Core from the HTTP server implementation while keeping one-way control.
type GatewayController interface {
	Start() error
	Shutdown(ctx context.Context) error
	ReloadRoutes(routes []providers.RouteSpec)
	UpdateConfig(cfg config.GatewayConfig)
	ListenAddr() string
}

// HealthProviderSummary is exposed inside GET /health.
type HealthProviderSummary struct {
	Online      bool                   `json:"online"`
	Enabled     bool                   `json:"enabled"`
	Resource    providers.ResourceType `json:"resource"`
	ActiveModel string                 `json:"active_model,omitempty"`
	Error       string                 `json:"error,omitempty"`
}

// HealthResponse matches Section 4.3 of docs/SPEC.md.
type HealthResponse struct {
	Version          string                           `json:"version,omitempty"`
	Status           NodeState                        `json:"status"`
	Reason           string                           `json:"reason,omitempty"`
	AcceptingGPUJobs bool                             `json:"accepting_gpu_jobs"`
	GPU              *GPUSnapshot                     `json:"gpu,omitempty"`
	Providers        map[string]HealthProviderSummary `json:"providers"`
}

// ProviderStatusCard is a UI-friendly snapshot of a single provider.
type ProviderStatusCard struct {
	Meta         providers.ProviderMeta
	Enabled      bool
	Env          providers.EnvReport
	Health       providers.HealthStatus
	Version      string
	HasModels    bool
	CanUpgrade   bool
}

// GatewayMetrics aggregates lightweight lock-free request counts for the Overview dashboard.
type GatewayMetrics struct {
	TotalRequests int64
	ErrorRequests int64
	AvgLatencyMs  int64
	LastRequestAt time.Time
	OllamaReqs    int64
	LAMQReqs      int64
	ImmichReqs    int64
	DecisionReqs  int64
	VisionReqs    int64
	WhisperReqs   int64
}

// UpdateInfo compares a provider's local installed version against the latest GitHub release tag.
type UpdateInfo struct {
	ProviderID string
	Current    string
	Latest     string
	HasUpdate  bool
	Error      string
}

// ProbeResult is one item in an end-to-end 4-route gateway self-check.
type ProbeResult struct {
	ID      string
	Name    string
	OK      bool
	Status  int
	Latency time.Duration
	Detail  string
}

// EndpointCard represents a copy-ready consumer integration card for the UI.
type EndpointCard struct {
	ID          string
	Title       string
	Subtitle    string
	URL         string
	AuthHeader  string
	ExampleCurl string
	Enabled     bool
}

// EnvCheckSummary aggregates system diagnostics for the onboarding wizard.
type EnvCheckSummary struct {
	GPU        GPUSnapshot
	DiskFreeGB float64
	Firewall   FirewallStatus
	LANIP      string
	Providers  map[string]providers.EnvReport
}

// Manager is the Single Source of Truth orchestrating state, providers, gateway, GPU telemetry, and logs.
type Manager struct {
	cfgPath   string
	cfgMu     sync.RWMutex
	cfg       *config.Config
	catalog   *config.Catalog
	registry  *providers.Registry
	bus       *EventBus
	logs      *RingLog
	gpu       *GPUMonitor
	scheduler *Scheduler

	gwMu sync.RWMutex
	gw   GatewayController

	stateMu     sync.RWMutex
	state       NodeState
	stateReason string
	dndPaused   map[string]bool // GPU providers stopped/paused on DND entry to resume later

	uiActive    atomic.Int32
	pollMu      sync.Mutex
	pollCancel  context.CancelFunc
	lastGPU     atomic.Pointer[GPUSnapshot]
	rootCtx     context.Context
	rootCancel  context.CancelFunc

	opMu      sync.Mutex
	activeOps map[string]context.CancelFunc

	// Lightweight lock-free gateway business call metrics
	mTotalReqs   atomic.Int64
	mErrorReqs   atomic.Int64
	mLatencyMs   atomic.Int64
	mLastReqUnix atomic.Int64
	mOllamaReqs  atomic.Int64
	mLAMQReqs    atomic.Int64
	mImmichReqs  atomic.Int64
	mDecideReqs  atomic.Int64
	mVisionReqs  atomic.Int64
	mWhisperReqs atomic.Int64
}

func NewManager(cfgPath string, cfg *config.Config, catalog *config.Catalog, reg *providers.Registry) *Manager {
	rootCtx, rootCancel := context.WithCancel(context.Background())
	m := &Manager{
		cfgPath:    cfgPath,
		cfg:        cfg,
		catalog:    catalog,
		registry:   reg,
		bus:        NewEventBus(),
		logs:       NewRingLog(500),
		gpu:        NewGPUMonitor(),
		state:      StateInitializing,
		dndPaused:  make(map[string]bool),
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		activeOps:  make(map[string]context.CancelFunc),
	}
	m.scheduler = NewScheduler(m)
	return m
}

func (m *Manager) registerOp(key string, parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	m.opMu.Lock()
	if prev, ok := m.activeOps[key]; ok {
		prev()
	}
	m.activeOps[key] = cancel
	m.opMu.Unlock()
	cleanup := func() {
		cancel()
		m.opMu.Lock()
		delete(m.activeOps, key)
		m.opMu.Unlock()
	}
	return ctx, cleanup
}

// CancelOperation cancels an in-flight download, install, or model pull by key (or all when key == "").
func (m *Manager) CancelOperation(key string) bool {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if key == "" {
		cancelled := len(m.activeOps) > 0
		for k, fn := range m.activeOps {
			fn()
			delete(m.activeOps, k)
		}
		if cancelled {
			m.Log(LogWarn, "core", "用户已取消当前进行中的下载/安装任务")
		}
		return cancelled
	}
	if fn, ok := m.activeOps[key]; ok {
		fn()
		delete(m.activeOps, key)
		m.Log(LogWarn, "core", fmt.Sprintf("用户已取消任务: %s", key))
		return true
	}
	return false
}

func (m *Manager) AttachGateway(gw GatewayController) {
	m.gwMu.Lock()
	m.gw = gw
	m.gwMu.Unlock()
}

func (m *Manager) Bus() *EventBus             { return m.bus }
func (m *Manager) Logs() *RingLog             { return m.logs }
func (m *Manager) Registry() *providers.Registry { return m.registry }
func (m *Manager) Catalog() *config.Catalog   { return m.catalog }
func (m *Manager) ConfigPath() string         { return m.cfgPath }
func (m *Manager) InstallStatus() InstallStatus {
	return CurrentInstallStatus(m.cfgPath)
}

func (m *Manager) Config() *config.Config {
	m.cfgMu.RLock()
	defer m.cfgMu.RUnlock()
	return m.cfg.Clone()
}

func (m *Manager) State() NodeState {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.state
}

// NodeStateString satisfies gateway.NodeBridge.
func (m *Manager) NodeStateString() string {
	return string(m.State())
}

// HealthJSON satisfies gateway.NodeBridge.
func (m *Manager) HealthJSON(ctx context.Context) (string, any) {
	payload := m.HealthPayload(ctx)
	return string(payload.Status), payload
}

func (m *Manager) StateWithReason() (NodeState, string) {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.state, m.stateReason
}

func (m *Manager) setState(st NodeState, reason string) {
	m.stateMu.Lock()
	m.state = st
	m.stateReason = reason
	m.stateMu.Unlock()

	m.Log(LogInfo, "core", fmt.Sprintf("节点状态切换 -> %s (%s)", st, reason))
	m.bus.Publish(Event{
		Type:   EventStateChanged,
		State:  st,
		Reason: reason,
	})
}

func (m *Manager) Log(level LogLevel, source, msg string) {
	entry := m.logs.Add(level, source, msg)
	m.bus.Publish(Event{
		Type: EventLog,
		Log:  &entry,
	})
}

// AuditLog is called by the Gateway middleware to record every incoming API request.
func (m *Manager) AuditLog(remoteIP, method, redactedPath string, status int, latency time.Duration) {
	msg := fmt.Sprintf("%s %s %s -> %d (%dms)", remoteIP, method, redactedPath, status, latency.Milliseconds())
	m.Log(LogAudit, "gateway", msg)

	// Track business endpoint call counters (exclude /health polling noise).
	if redactedPath != "/health" {
		m.mTotalReqs.Add(1)
		if status >= 400 {
			m.mErrorReqs.Add(1)
		}
		m.mLatencyMs.Add(latency.Milliseconds())
		m.mLastReqUnix.Store(time.Now().Unix())
		switch {
		case strings.HasPrefix(redactedPath, "/v1/systemone"):
			m.mDecideReqs.Add(1)
		case strings.HasPrefix(redactedPath, "/v1/vision/"):
			m.mVisionReqs.Add(1)
		case strings.HasPrefix(redactedPath, "/v1/audio/"):
			m.mWhisperReqs.Add(1)
		case strings.HasPrefix(redactedPath, "/immich/"):
			m.mImmichReqs.Add(1)
		case strings.HasPrefix(redactedPath, "/lamq/"):
			m.mLAMQReqs.Add(1)
		case strings.HasPrefix(redactedPath, "/v1/"):
			m.mOllamaReqs.Add(1)
		}
	}
}

// Metrics returns a lock-free snapshot of today's gateway request statistics.
func (m *Manager) Metrics() GatewayMetrics {
	total := m.mTotalReqs.Load()
	var avg int64
	if total > 0 {
		avg = m.mLatencyMs.Load() / total
	}
	var last time.Time
	if ts := m.mLastReqUnix.Load(); ts > 0 {
		last = time.Unix(ts, 0)
	}
	return GatewayMetrics{
		TotalRequests: total,
		ErrorRequests: m.mErrorReqs.Load(),
		AvgLatencyMs:  avg,
		LastRequestAt: last,
		OllamaReqs:    m.mOllamaReqs.Load(),
		LAMQReqs:      m.mLAMQReqs.Load(),
		ImmichReqs:    m.mImmichReqs.Load(),
		DecisionReqs:  m.mDecideReqs.Load(),
		VisionReqs:    m.mVisionReqs.Load(),
		WhisperReqs:   m.mWhisperReqs.Load(),
	}
}

// Notify publishes a lightweight OS desktop notification event to the UI controller.
func (m *Manager) Notify(title, body string) {
	m.bus.Publish(Event{
		Type:   EventNotify,
		Title:  title,
		Reason: body,
	})
}

func (m *Manager) IsProviderEnabled(id string) bool {
	m.cfgMu.RLock()
	defer m.cfgMu.RUnlock()
	switch id {
	case "ollama":
		return m.cfg.Providers.Ollama.Enabled
	case "lamq":
		return m.cfg.Providers.LAMQ.Enabled
	case "immich_ml":
		return m.cfg.Providers.ImmichML.Enabled
	case "decision":
		return m.cfg.Providers.Decision.Enabled
	case "vision":
		return m.cfg.Providers.Vision.Enabled
	case "whisper":
		return m.cfg.Providers.Whisper.Enabled
	default:
		return true
	}
}

func (m *Manager) SetProviderEnabled(ctx context.Context, id string, enabled bool) error {
	if err := m.UpdateConfig(func(c *config.Config) {
		switch id {
		case "ollama":
			c.Providers.Ollama.Enabled = enabled
		case "lamq":
			c.Providers.LAMQ.Enabled = enabled
		case "immich_ml":
			c.Providers.ImmichML.Enabled = enabled
		case "decision":
			c.Providers.Decision.Enabled = enabled
		case "vision":
			c.Providers.Vision.Enabled = enabled
		case "whisper":
			c.Providers.Whisper.Enabled = enabled
		}
	}); err != nil {
		return err
	}

	p, ok := m.registry.Get(id)
	if !ok {
		return fmt.Errorf("unknown provider: %s", id)
	}
	var opErr error
	if enabled {
		if m.State() != StateDND || p.Meta().Resource == providers.ResourceCPU {
			opErr = p.Start(ctx)
		}
	} else {
		opErr = p.Stop(ctx)
	}
	m.ReloadGatewayRoutes()
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: id})
	return opErr
}

// UpdateConfig mutates configuration atomically, persists config.yaml, and refreshes gateway & providers.
func (m *Manager) UpdateConfig(fn func(*config.Config)) error {
	m.cfgMu.Lock()
	next := m.cfg.Clone()
	fn(next)
	next.Normalize()
	if err := config.Save(m.cfgPath, next); err != nil {
		m.cfgMu.Unlock()
		return err
	}
	m.cfg = next
	m.cfgMu.Unlock()

	for _, p := range m.registry.All() {
		if c, ok := p.(providers.Configurable); ok {
			c.RefreshConfig()
		}
	}

	m.gwMu.RLock()
	gw := m.gw
	m.gwMu.RUnlock()
	if gw != nil {
		gw.UpdateConfig(next.Gateway)
	}
	m.ReloadGatewayRoutes()
	m.bus.Publish(Event{Type: EventConfigChanged})
	return nil
}

// ReloadGatewayRoutes gathers routes from all enabled providers and atomically updates the gateway router.
func (m *Manager) ReloadGatewayRoutes() {
	m.gwMu.RLock()
	gw := m.gw
	m.gwMu.RUnlock()
	if gw == nil {
		return
	}
	var routes []providers.RouteSpec
	for _, p := range m.registry.All() {
		if !m.IsProviderEnabled(p.Meta().ID) {
			continue
		}
		for _, r := range p.Routes() {
			r.ProviderID = p.Meta().ID
			routes = append(routes, r)
		}
	}
	gw.ReloadRoutes(routes)
}

// Start initializes data dirs, mounts gateway routes, starts enabled providers, and transitions to Ready.
func (m *Manager) Start(ctx context.Context) error {
	cfg := m.Config()
	_ = os.MkdirAll(cfg.Node.DataDir, 0o755)
	_ = m.logs.EnableFileSink(filepath.Join(cfg.Node.DataDir, "logs", "tide-node.log"), 5*1024*1024)
	m.setState(StateInitializing, "正在初始化算力节点")

	m.ReloadGatewayRoutes()

	m.gwMu.RLock()
	gw := m.gw
	m.gwMu.RUnlock()
	if gw != nil {
		if err := gw.Start(); err != nil {
			fe := TranslateError(err)
			m.Log(LogError, "gateway", fmt.Sprintf("%s: %s", fe.Title, fe.Detail))
			return err
		}
		m.Log(LogInfo, "gateway", fmt.Sprintf("统一局域网网关已启动，监听 %s", gw.ListenAddr()))
	}

	// Start enabled providers concurrently so startup stays snappy.
	var wg sync.WaitGroup
	for _, p := range m.registry.All() {
		if !m.IsProviderEnabled(p.Meta().ID) {
			continue
		}
		wg.Add(1)
		go func(prov providers.Provider) {
			defer wg.Done()
			id := prov.Meta().ID
			startCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := prov.Start(startCtx); err != nil {
				m.Log(LogWarn, id, fmt.Sprintf("启动未就绪: %v", err))
			} else {
				m.Log(LogInfo, id, "引擎已启动并监听本地回环")
			}
			m.bus.Publish(Event{Type: EventProviderUpdated, Provider: id})
		}(p)
	}
	wg.Wait()

	m.setState(StateReady, "算力节点已就绪")
	m.scheduler.Start(m.rootCtx)
	return nil
}

// SetDND switches between Compute (Ready) and Do Not Disturb (DND) modes.
// Entering DND immediately flips state (gateway returns 503 in <1ms) and concurrently unloads VRAM.
func (m *Manager) SetDND(ctx context.Context, enable bool, reason string) error {
	if m.State() == StateShuttingDown {
		return nil
	}
	if enable {
		if reason == "" {
			reason = "用户手动切换至勿扰模式"
		}
		m.setState(StateDND, reason)
		return m.unloadAllGPUProviders(ctx, true)
	}

	if reason == "" {
		reason = "恢复算力服务模式"
	}
	m.scheduler.ResetManualDND()

	// Resume any GPU providers that were paused upon entering DND.
	m.stateMu.Lock()
	toResume := make([]string, 0, len(m.dndPaused))
	for id := range m.dndPaused {
		toResume = append(toResume, id)
	}
	m.dndPaused = make(map[string]bool)
	m.stateMu.Unlock()

	var wg sync.WaitGroup
	for _, id := range toResume {
		if !m.IsProviderEnabled(id) {
			continue
		}
		p, ok := m.registry.Get(id)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(prov providers.Provider) {
			defer wg.Done()
			rCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := prov.Start(rCtx); err != nil {
				m.Log(LogWarn, prov.Meta().ID, fmt.Sprintf("从勿扰恢复引擎失败: %v", err))
			}
			m.bus.Publish(Event{Type: EventProviderUpdated, Provider: prov.Meta().ID})
		}(p)
	}
	wg.Wait()

	m.setState(StateReady, reason)
	return nil
}

// UnloadAllVRAM immediately clears VRAM across all GPU providers without changing DND state.
func (m *Manager) UnloadAllVRAM(ctx context.Context) error {
	m.Log(LogInfo, "core", "正在并发卸载所有 GPU 显存占用...")
	return m.unloadAllGPUProviders(ctx, false)
}

func (m *Manager) unloadAllGPUProviders(ctx context.Context, trackForResume bool) error {
	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex

	for _, p := range m.registry.All() {
		meta := p.Meta()
		if meta.Resource != providers.ResourceGPU {
			continue
		}
		if !m.IsProviderEnabled(meta.ID) {
			continue
		}
		wg.Add(1)
		go func(prov providers.Provider) {
			defer wg.Done()
			uCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := prov.UnloadVRAM(uCtx); err != nil {
				m.Log(LogWarn, prov.Meta().ID, fmt.Sprintf("释放显存警告: %v", err))
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			} else {
				m.Log(LogInfo, prov.Meta().ID, "已完成显存释放")
				if trackForResume && (prov.Meta().ID == "immich_ml" || prov.Meta().ID == "lamq") {
					m.stateMu.Lock()
					m.dndPaused[prov.Meta().ID] = true
					m.stateMu.Unlock()
				}
			}
			m.bus.Publish(Event{Type: EventProviderUpdated, Provider: prov.Meta().ID})
		}(p)
	}
	wg.Wait()
	if m.uiActive.Load() > 0 {
		m.SampleGPUAndPublish()
	}
	return firstErr
}

// BeginSuspend is invoked on Windows sleep/suspend to immediately return 503 and release VRAM.
func (m *Manager) BeginSuspend(ctx context.Context) {
	if m.State() == StateShuttingDown {
		return
	}
	m.setState(StateDND, "系统即将休眠，暂停算力节点")
	_ = m.unloadAllGPUProviders(ctx, true)
}

// ResumeFromSuspend restores Ready mode after Windows wakes up (unless user was manually in DND).
func (m *Manager) ResumeFromSuspend(ctx context.Context) {
	st, reason := m.StateWithReason()
	if st == StateDND && reason == "系统即将休眠，暂停算力节点" {
		_ = m.SetDND(ctx, false, "系统已唤醒，恢复算力节点")
	}
}

// Shutdown gracefully marks shutting_down (gateway returns 503 immediately), stops all providers & HTTP server.
func (m *Manager) Shutdown(ctx context.Context) {
	if m.State() == StateShuttingDown {
		return
	}
	m.setState(StateShuttingDown, "节点正在优雅下线")
	m.scheduler.Stop()
	m.stopGPUPoller()
	m.rootCancel()

	// Brief grace window so any probing NAS sees 503 shutting_down before socket closes.
	var wg sync.WaitGroup
	for _, p := range m.registry.All() {
		wg.Add(1)
		go func(prov providers.Provider) {
			defer wg.Done()
			sCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = prov.Stop(sCtx)
		}(p)
	}
	wg.Wait()

	m.gwMu.RLock()
	gw := m.gw
	m.gwMu.RUnlock()
	if gw != nil {
		sCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = gw.Shutdown(sCtx)
		cancel()
	}

	m.gpu.Close()
	_ = m.logs.Close()
}

// InstallProvider executes zero-CLI installation of a provider and streams progress via EventBus.
func (m *Manager) InstallProvider(ctx context.Context, id string) error {
	p, ok := m.registry.Get(id)
	if !ok {
		return fmt.Errorf("未找到引擎插件: %s", id)
	}
	opCtx, done := m.registerOp("install:"+id, ctx)
	defer done()

	ch := make(chan providers.Progress, 16)
	var progWG sync.WaitGroup
	progWG.Add(1)
	go func() {
		defer progWG.Done()
		for prog := range ch {
			prog.ProviderID = id
			prog.Kind = "engine"
			m.bus.Publish(Event{Type: EventProgress, Provider: id, Progress: &prog})
		}
	}()
	err := p.Install(opCtx, ch)
	close(ch)
	progWG.Wait()
	// Emit explicit terminal clear signal so progress bars never stick at 100%.
	m.bus.Publish(Event{Type: EventProgress, Provider: id, Progress: &providers.Progress{ProviderID: id, Kind: "engine", Stage: "done"}})

	if err != nil {
		if opCtx.Err() == context.Canceled {
			m.Log(LogWarn, id, "安装已由用户取消")
			return context.Canceled
		}
		m.Log(LogError, id, fmt.Sprintf("安装失败: %v", err))
		return err
	}
	m.Log(LogInfo, id, "引擎安装/拉取完成")
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: id})
	return nil
}

func (m *Manager) StartProvider(ctx context.Context, id string) error {
	p, ok := m.registry.Get(id)
	if !ok {
		return fmt.Errorf("未找到引擎插件: %s", id)
	}
	err := p.Start(ctx)
	if err != nil {
		m.Log(LogError, id, fmt.Sprintf("启动失败: %v", err))
	} else {
		m.Log(LogInfo, id, "已启动")
	}
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: id})
	return err
}

func (m *Manager) StopProvider(ctx context.Context, id string) error {
	p, ok := m.registry.Get(id)
	if !ok {
		return fmt.Errorf("未找到引擎插件: %s", id)
	}
	err := p.Stop(ctx)
	if err != nil {
		m.Log(LogError, id, fmt.Sprintf("停止失败: %v", err))
	} else {
		m.Log(LogInfo, id, "已停止")
	}
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: id})
	return err
}

// ModelManager pass-through helpers (keeps UI decoupled from concrete providers).
func (m *Manager) ListModels(ctx context.Context, providerID string) ([]providers.ModelInfo, error) {
	p, ok := m.registry.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("未找到引擎: %s", providerID)
	}
	mm, ok := p.(providers.ModelManager)
	if !ok {
		return nil, fmt.Errorf("引擎 %s 不支持模型管理", providerID)
	}
	return mm.ListModels(ctx)
}

func (m *Manager) PullModel(ctx context.Context, providerID, modelID string) error {
	p, ok := m.registry.Get(providerID)
	if !ok {
		return fmt.Errorf("未找到引擎: %s", providerID)
	}
	mm, ok := p.(providers.ModelManager)
	if !ok {
		return fmt.Errorf("引擎 %s 不支持模型拉取", providerID)
	}
	opCtx, done := m.registerOp("pull:"+providerID, ctx)
	defer done()

	ch := make(chan providers.Progress, 16)
	var progWG sync.WaitGroup
	progWG.Add(1)
	go func() {
		defer progWG.Done()
		for prog := range ch {
			prog.ProviderID = providerID
			prog.Kind = "model"
			m.bus.Publish(Event{Type: EventProgress, Provider: providerID, Progress: &prog})
		}
	}()
	err := mm.PullModel(opCtx, modelID, ch)
	close(ch)
	progWG.Wait()
	m.bus.Publish(Event{Type: EventProgress, Provider: providerID, Progress: &providers.Progress{ProviderID: providerID, Kind: "model", Stage: "done"}})

	if err != nil {
		if opCtx.Err() == context.Canceled {
			m.Log(LogWarn, providerID, fmt.Sprintf("模型 %s 下载已取消", modelID))
			return context.Canceled
		}
		m.Log(LogError, providerID, fmt.Sprintf("拉取模型 %s 失败: %v", modelID, err))
		return err
	}
	m.Log(LogInfo, providerID, fmt.Sprintf("模型 %s 拉取完成", modelID))
	m.Notify("模型拉取完成", fmt.Sprintf("模型 %s 已下载至数据盘，可直接调用。", modelID))
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: providerID})
	return nil
}

// AlreadyUpToDateError indicates the provider is already on the requested version.
type AlreadyUpToDateError struct {
	Version string
}

func (e AlreadyUpToDateError) Error() string {
	return fmt.Sprintf("当前已是版本 %s，无需重复下载", e.Version)
}

// UpgradeProvider invokes manual version upgrade or version switching on a VersionedProvider.
func (m *Manager) UpgradeProvider(ctx context.Context, id, targetVersion string) error {
	p, ok := m.registry.Get(id)
	if !ok {
		return fmt.Errorf("未找到引擎插件: %s", id)
	}
	vp, ok := p.(providers.VersionedProvider)
	if !ok {
		return fmt.Errorf("引擎 %s 不支持在线切换/升级版本", id)
	}
	opCtx, done := m.registerOp("install:"+id, ctx)
	defer done()

	ch := make(chan providers.Progress, 16)
	var progWG sync.WaitGroup
	progWG.Add(1)
	go func() {
		defer progWG.Done()
		for prog := range ch {
			prog.ProviderID = id
			prog.Kind = "engine"
			m.bus.Publish(Event{Type: EventProgress, Provider: id, Progress: &prog})
		}
	}()
	err := vp.Upgrade(opCtx, targetVersion, ch)
	close(ch)
	progWG.Wait()
	m.bus.Publish(Event{Type: EventProgress, Provider: id, Progress: &providers.Progress{ProviderID: id, Kind: "engine", Stage: "done"}})

	if err != nil {
		if strings.HasPrefix(err.Error(), "ALREADY_UP_TO_DATE:") {
			ver := strings.TrimPrefix(err.Error(), "ALREADY_UP_TO_DATE:")
			m.Log(LogInfo, id, fmt.Sprintf("已是目标版本 %s，跳过下载", ver))
			return AlreadyUpToDateError{Version: ver}
		}
		if opCtx.Err() == context.Canceled {
			m.Log(LogWarn, id, "版本切换/升级已取消")
			return context.Canceled
		}
		m.Log(LogError, id, fmt.Sprintf("升级/切换版本失败: %v", err))
		return err
	}
	m.Log(LogInfo, id, fmt.Sprintf("版本更新完成 (%s)", targetVersion))
	m.Notify("引擎版本已更新", fmt.Sprintf("%s 已切换/更新至 %s", p.Meta().Name, targetVersion))
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: id})
	return nil
}

// CheckAllUpdates concurrently checks GitHub latest releases for all VersionedProviders.
func (m *Manager) CheckAllUpdates(ctx context.Context) map[string]UpdateInfo {
	out := make(map[string]UpdateInfo)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, p := range m.registry.All() {
		vp, ok := p.(providers.VersionedProvider)
		if !ok {
			continue
		}
		id := p.Meta().ID
		wg.Add(1)
		go func(provID string, vprov providers.VersionedProvider) {
			defer wg.Done()
			cur := vprov.CurrentVersion(ctx)
			latest, err := vprov.LatestVersion(ctx)
			info := UpdateInfo{
				ProviderID: provID,
				Current:    cur,
				Latest:     latest,
			}
			if err != nil {
				info.Error = err.Error()
			} else if latest != "" && !strings.EqualFold(strings.TrimPrefix(cur, "v"), strings.TrimPrefix(latest, "v")) {
				info.HasUpdate = true
			}
			mu.Lock()
			out[provID] = info
			mu.Unlock()
		}(id, vp)
	}
	wg.Wait()
	return out
}

func (m *Manager) DeleteModel(ctx context.Context, providerID, modelID string) error {
	p, ok := m.registry.Get(providerID)
	if !ok {
		return fmt.Errorf("未找到引擎: %s", providerID)
	}
	mm, ok := p.(providers.ModelManager)
	if !ok {
		return fmt.Errorf("引擎 %s 不支持模型删除", providerID)
	}
	err := mm.DeleteModel(ctx, modelID)
	if err == nil {
		m.Log(LogInfo, providerID, fmt.Sprintf("已删除模型 %s", modelID))
		m.bus.Publish(Event{Type: EventProviderUpdated, Provider: providerID})
	}
	return err
}

// SearchModels queries remote or catalog model listings through a provider implementing ModelSearcher.
func (m *Manager) SearchModels(ctx context.Context, providerID, query string) ([]providers.ModelSearchResult, error) {
	p, ok := m.registry.Get(providerID)
	if !ok {
		return nil, fmt.Errorf("未找到引擎: %s", providerID)
	}
	ms, ok := p.(providers.ModelSearcher)
	if !ok {
		return nil, fmt.Errorf("引擎 %s 不支持在线模型搜索", providerID)
	}
	return ms.SearchModels(ctx, query)
}

// SampleGPU samples nvml.dll on demand without spawning background timers.
func (m *Manager) SampleGPU() GPUSnapshot {
	snap := m.gpu.Sample()
	m.lastGPU.Store(&snap)
	return snap
}

func (m *Manager) SampleGPUAndPublish() GPUSnapshot {
	snap := m.SampleGPU()
	m.bus.Publish(Event{
		Type: EventGPUUpdated,
		GPU:  &snap,
	})
	return snap
}

// SetUIActive controls on-demand NVML polling: active ONLY while a UI window is open (0% idle CPU when closed).
func (m *Manager) SetUIActive(active bool) {
	if active {
		if m.uiActive.Add(1) == 1 {
			m.startGPUPoller()
		}
	} else {
		if m.uiActive.Add(-1) <= 0 {
			m.uiActive.Store(0)
			m.stopGPUPoller()
		}
	}
}

func (m *Manager) startGPUPoller() {
	m.pollMu.Lock()
	if m.pollCancel != nil {
		m.pollMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.rootCtx)
	m.pollCancel = cancel
	m.pollMu.Unlock()

	go func() {
		m.SampleGPUAndPublish()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.SampleGPUAndPublish()
			}
		}
	}()
}

func (m *Manager) stopGPUPoller() {
	m.pollMu.Lock()
	cancel := m.pollCancel
	m.pollCancel = nil
	m.pollMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// HealthPayload builds the JSON payload returned by GET /health.
func (m *Manager) HealthPayload(ctx context.Context) HealthResponse {
	st, reason := m.StateWithReason()
	gpuSnap := m.SampleGPU()
	var gpuPtr *GPUSnapshot
	if gpuSnap.Available {
		gpuPtr = &gpuSnap
	}

	provs := make(map[string]HealthProviderSummary)
	for _, p := range m.registry.All() {
		meta := p.Meta()
		enabled := m.IsProviderEnabled(meta.ID)
		summary := HealthProviderSummary{
			Enabled:  enabled,
			Resource: meta.Resource,
		}
		if enabled {
			hCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			h := p.Health(hCtx)
			cancel()
			summary.Online = h.Online
			summary.ActiveModel = h.ActiveModel
			summary.Error = h.Error
		}
		provs[meta.ID] = summary
	}

	return HealthResponse{
		Version:          version.Version,
		Status:           st,
		Reason:           reason,
		AcceptingGPUJobs: st == StateReady && gpuSnap.Available,
		GPU:              gpuPtr,
		Providers:        provs,
	}
}

// ProviderCards builds status snapshots for the UI Engines page.
func (m *Manager) ProviderCards(ctx context.Context) []ProviderStatusCard {
	all := m.registry.All()
	cards := make([]ProviderStatusCard, 0, len(all))
	for _, p := range all {
		meta := p.Meta()
		eCtx, cancelE := context.WithTimeout(ctx, 2*time.Second)
		env := p.CheckEnv(eCtx)
		cancelE()

		hCtx, cancelH := context.WithTimeout(ctx, 1500*time.Millisecond)
		health := p.Health(hCtx)
		cancelH()

		_, hasModels := p.(providers.ModelManager)
		vp, canUpgrade := p.(providers.VersionedProvider)
		ver := health.Version
		if ver == "" && canUpgrade {
			vCtx, cancelV := context.WithTimeout(ctx, 1200*time.Millisecond)
			ver = vp.CurrentVersion(vCtx)
			cancelV()
		}
		cards = append(cards, ProviderStatusCard{
			Meta:       meta,
			Enabled:    m.IsProviderEnabled(meta.ID),
			Env:        env,
			Health:     health,
			Version:    ver,
			HasModels:  hasModels,
			CanUpgrade: canUpgrade,
		})
	}
	return cards
}

// Endpoints returns ready-to-copy consumer integration cards for the Overview page & Wizard.
func (m *Manager) Endpoints() []EndpointCard {
	cfg := m.Config()
	ip := PrimaryLANIP()
	port := cfg.ListenPort()
	base := fmt.Sprintf("http://%s:%s", ip, port)

	var llmBackends []string
	if cfg.Providers.Ollama.Enabled {
		llmBackends = append(llmBackends, "Ollama")
	}
	if cfg.Providers.LAMQ.Enabled {
		llmBackends = append(llmBackends, "LookAtMyQuant")
	}
	llmSubtitle := "供内网 AI 工具、OpenWebUI、自建媒体工具调用（按 model 自动路由到对应推理引擎）"
	if len(llmBackends) > 0 {
		llmSubtitle = fmt.Sprintf("统一聚合 %s，按请求 model 字段自动路由，/v1/models 合并展示全部模型", strings.Join(llmBackends, " + "))
	}

	return []EndpointCard{
		{
			ID:          "openai",
			Title:       "OpenAI 兼容统一大模型接口 (LLM)",
			Subtitle:    llmSubtitle,
			URL:         base + "/v1",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl %s/v1/models -H "Authorization: Bearer %s"`, base, cfg.Gateway.BearerToken),
			Enabled:     cfg.Providers.Ollama.Enabled || cfg.Providers.LAMQ.Enabled,
		},
		{
			ID:          "immich",
			Title:       "群晖 Immich 远程机器学习 (Remote ML)",
			Subtitle:    "填入 Immich 管理后台 -> 机器学习 -> URL",
			URL:         fmt.Sprintf("%s/immich/%s", base, cfg.Gateway.ImmichPathKey),
			AuthHeader:  "路径密钥鉴权（已内嵌于 URL）",
			ExampleCurl: fmt.Sprintf(`curl %s/immich/%s/ping`, base, cfg.Gateway.ImmichPathKey),
			Enabled:     cfg.Providers.ImmichML.Enabled,
		},
		{
			ID:          "vision",
			Title:       "视觉分析接口 (Vision ONNX)",
			Subtitle:    "动漫角色标签、动漫人脸聚类向量与照片整图物体分类（支持多图 Batch）",
			URL:         base + "/v1/vision/analyze",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl -X POST %s/v1/vision/analyze -H "Authorization: Bearer %s" -F "tasks=tags,anime_faces,objects" -F "images=@test.jpg"`, base, cfg.Gateway.BearerToken),
			Enabled:     cfg.Providers.Vision.Enabled,
		},
		{
			ID:          "whisper",
			Title:       "语音转字幕接口 (Whisper)",
			Subtitle:    "兼容 OpenAI /v1/audio/transcriptions，支持 JSON / SRT / VTT 字幕输出",
			URL:         base + "/v1/audio/transcriptions",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl -X POST %s/v1/audio/transcriptions -H "Authorization: Bearer %s" -F "file=@audio.mp3" -F "response_format=srt"`, base, cfg.Gateway.BearerToken),
			Enabled:     cfg.Providers.Whisper.Enabled,
		},
		{
			ID:          "decision",
			Title:       "System One 结构化决策接口 (CPU)",
			Subtitle:    "零显存占用，绕过 GPU 并发锁，支持布尔/单选/打分",
			URL:         base + "/v1/systemone",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl -X POST %s/v1/systemone -H "Authorization: Bearer %s" -H "Content-Type: application/json" -d "{\"state\":{\"filename\":\"shot.png\"},\"questions\":{\"is_shot\":{\"type\":\"bool\"}}}"`, base, cfg.Gateway.BearerToken),
			Enabled:     cfg.Providers.Decision.Enabled,
		},
		{
			ID:          "health",
			Title:       "节点健康探针 (Health Probe)",
			Subtitle:    "返回节点状态、显存余量与在线引擎清单（仅受局域网白名单保护）",
			URL:         base + "/health",
			AuthHeader:  "无需密钥（局域网 IP 白名单）",
			ExampleCurl: fmt.Sprintf(`curl %s/health`, base),
			Enabled:     true,
		},
	}
}

// RunEnvCheck performs a full diagnostic for the onboarding wizard.
func (m *Manager) RunEnvCheck(ctx context.Context) EnvCheckSummary {
	cfg := m.Config()
	diskGB, _ := FreeDiskSpaceGB(cfg.Node.DataDir)
	provEnv := make(map[string]providers.EnvReport)
	for _, p := range m.registry.All() {
		cCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		provEnv[p.Meta().ID] = p.CheckEnv(cCtx)
		cancel()
	}
	return EnvCheckSummary{
		GPU:        m.SampleGPU(),
		DiskFreeGB: diskGB,
		Firewall:   CheckFirewallRule(ctx, cfg.ListenPort()),
		LANIP:      PrimaryLANIP(),
		Providers:  provEnv,
	}
}

// ProbeSelf checks /health specifically (used by the onboarding wizard).
func (m *Manager) ProbeSelf(ctx context.Context) (int, time.Duration, error) {
	results := m.ProbeAll(ctx)
	if len(results) == 0 {
		return 0, 0, fmt.Errorf("probe returned no results")
	}
	r := results[0]
	if r.Status == 0 {
		return 0, r.Latency, fmt.Errorf("%s", r.Detail)
	}
	return r.Status, r.Latency, nil
}

// ProbeAll runs an end-to-end 4-route self-check against the local gateway port.
func (m *Manager) ProbeAll(ctx context.Context) []ProbeResult {
	cfg := m.Config()
	base := fmt.Sprintf("http://127.0.0.1:%s", cfg.ListenPort())
	client := &http.Client{Timeout: 3 * time.Second}

	run := func(id, name, method, path, authBearer string, body []byte) ProbeResult {
		var bodyReader *bytes.Reader
		if body != nil {
			bodyReader = bytes.NewReader(body)
		} else {
			bodyReader = bytes.NewReader(nil)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
		if err != nil {
			return ProbeResult{ID: id, Name: name, OK: false, Detail: err.Error()}
		}
		if authBearer != "" {
			req.Header.Set("Authorization", "Bearer "+authBearer)
		}
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		start := time.Now()
		resp, err := client.Do(req)
		elapsed := time.Since(start)
		if err != nil {
			return ProbeResult{ID: id, Name: name, OK: false, Latency: elapsed, Detail: "连接失败"}
		}
		_ = resp.Body.Close()
		ok := resp.StatusCode == http.StatusOK
		detail := fmt.Sprintf("HTTP %d (%dms)", resp.StatusCode, elapsed.Milliseconds())
		if resp.StatusCode == http.StatusServiceUnavailable {
			detail = "勿扰模式 (503)"
		} else if resp.StatusCode == http.StatusBadGateway {
			detail = "引擎未启动 (502)"
		} else if resp.StatusCode == http.StatusNotFound {
			detail = "引擎已禁用 (404)"
		}
		return ProbeResult{ID: id, Name: name, OK: ok, Status: resp.StatusCode, Latency: elapsed, Detail: detail}
	}

	sysBody := []byte(`{"state":{"filename":"probe.png","has_exif_camera":false},"questions":{"ok":{"type":"bool","prompt":"probe"}}}`)
	return []ProbeResult{
		run("health", "网关 /health", http.MethodGet, "/health", "", nil),
		run("openai", "统一 LLM /v1", http.MethodGet, "/v1/models", cfg.Gateway.BearerToken, nil),
		run("immich", "Immich ML", http.MethodGet, "/immich/"+cfg.Gateway.ImmichPathKey+"/ping", "", nil),
		run("vision", "Vision", http.MethodGet, "/v1/vision/health", cfg.Gateway.BearerToken, nil),
		run("whisper", "Whisper", http.MethodGet, "/v1/audio/health", cfg.Gateway.BearerToken, nil),
		run("decision", "System One", http.MethodPost, "/v1/systemone", cfg.Gateway.BearerToken, sysBody),
	}
}
