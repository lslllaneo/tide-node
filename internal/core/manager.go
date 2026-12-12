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
	CanReinstall bool
	PublicPath   string // Exposed LAN gateway path, e.g. "/v1/*", "/v1/systemone"
	ModelCount   int    // Number of locally installed models or caches
}

// ActiveModelEntry represents a model currently resident in GPU VRAM or system RAM.
type ActiveModelEntry struct {
	ProviderID   string
	ProviderName string
	ModelName    string
	Device       string // "GPU" | "CPU"
	VRAMUsedMB   uint64
	Unloadable   bool
}

// ExposedModelPill describes a callable model or active binding exposed under a gateway endpoint.
type ExposedModelPill struct {
	ID           string // Exact model parameter to copy into API clients
	ProviderID   string
	ProviderName string
	Running      bool   // Currently loaded in VRAM/RAM
	Device       string // "GPU" | "CPU" | ""
	VRAMUsedMB   uint64
	RoleHint     string // Short lifecycle hint, e.g. "按需加载" | "按需切换" | "内置规则"
}

// OverviewSnapshot aggregates live provider cards, real endpoint topology, active loaded models, and metrics.
type OverviewSnapshot struct {
	Cards        []ProviderStatusCard
	Endpoints    []EndpointCard
	ActiveModels []ActiveModelEntry
	Metrics      GatewayMetrics
	OnlineCount  int
	TotalCount   int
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
	ID                   string
	Title                string
	Subtitle             string
	URL                  string
	AuthHeader           string
	ExampleCurl          string
	Enabled              bool
	Status               string             // "ready" | "warning" | "disabled"
	StatusText           string             // e.g. "在线可用" | "引擎未启动" | "待下载模型" | "已停用"
	Backends             []string           // e.g. ["Ollama · 在线", "LookAtMyQuant · 按需切换"]
	Models               []ExposedModelPill // Callable models / active bindings under this endpoint
	DecisionGPU          bool               // For decision card: true when running on GPU
	DecisionCanToggleGPU bool               // For decision card: true when an Ollama model is bound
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
	downloads *DownloadQueue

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
	m.downloads = NewDownloadQueue(m)
	return m
}

// Download queue pass-through methods for multi-model queued downloads with pause/resume/cancel.
func (m *Manager) EnqueueModelDownload(providerID, modelID string) (DownloadTask, bool) {
	return m.downloads.Enqueue(providerID, modelID)
}
func (m *Manager) PauseModelDownload(taskID string) bool  { return m.downloads.Pause(taskID) }
func (m *Manager) ResumeModelDownload(taskID string) bool { return m.downloads.Resume(taskID) }
func (m *Manager) CancelModelDownload(taskID string) bool { return m.downloads.Cancel(taskID) }
func (m *Manager) ClearFinishedDownloads()                { m.downloads.ClearFinished() }
func (m *Manager) DownloadTasks() []DownloadTask          { return m.downloads.Snapshot() }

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

// modelIDMatches checks whether a requested API model identifier refers to a configured model ID,
// normalizing case, Ollama ":latest" tags, HuggingFace "--" dir separators, and short repo names.
func modelIDMatches(configured, requested string) bool {
	c := strings.ToLower(strings.TrimSpace(configured))
	r := strings.ToLower(strings.TrimSpace(requested))
	if c == "" || r == "" {
		return false
	}
	if c == r {
		return true
	}
	cBase := strings.TrimSuffix(c, ":latest")
	rBase := strings.TrimSuffix(r, ":latest")
	if cBase == rBase {
		return true
	}
	cSlash := strings.Replace(c, "--", "/", 1)
	rSlash := strings.Replace(r, "--", "/", 1)
	if cSlash == rSlash {
		return true
	}
	if _, cShort, ok := strings.Cut(cSlash, "/"); ok && cShort != "" && cShort == rSlash {
		return true
	}
	if _, rShort, ok := strings.Cut(rSlash, "/"); ok && rShort != "" && rShort == cSlash {
		return true
	}
	return false
}

// IsModelExposed returns true when the user has explicitly enabled modelID for external /v1/* access.
func (m *Manager) IsModelExposed(providerID, modelID string) bool {
	cfg := m.Config()
	var list []string
	switch providerID {
	case "ollama":
		list = cfg.Providers.Ollama.ExposedModels
	case "lamq":
		list = cfg.Providers.LAMQ.ExposedModels
	default:
		return false
	}
	for _, item := range list {
		if modelIDMatches(item, modelID) {
			return true
		}
	}
	return false
}

// IsLLMModelExposed satisfies gateway.LLMModelBridge.
func (m *Manager) IsLLMModelExposed(providerID, modelID string) bool {
	if !m.IsProviderEnabled(providerID) {
		return false
	}
	return m.IsModelExposed(providerID, modelID)
}

// SetModelExposed explicitly enables or disables a downloaded model for external /v1/* exposure.
// Turning a model off also immediately evicts it from VRAM/RAM if currently loaded.
func (m *Manager) SetModelExposed(ctx context.Context, providerID, modelID string, exposed bool) error {
	name := strings.TrimSpace(modelID)
	if name == "" {
		return fmt.Errorf("模型名称不能为空")
	}
	updateSlice := func(cur []string) []string {
		next := make([]string, 0, len(cur)+1)
		for _, item := range cur {
			if !modelIDMatches(item, name) {
				next = append(next, item)
			}
		}
		if exposed {
			next = append(next, name)
		}
		return next
	}
	if err := m.UpdateConfig(func(c *config.Config) {
		switch providerID {
		case "ollama":
			c.Providers.Ollama.ExposedModels = updateSlice(c.Providers.Ollama.ExposedModels)
		case "lamq":
			c.Providers.LAMQ.ExposedModels = updateSlice(c.Providers.LAMQ.ExposedModels)
			if exposed && strings.TrimSpace(c.Providers.LAMQ.Model) == "" {
				c.Providers.LAMQ.Model = name
			}
		}
	}); err != nil {
		return err
	}
	if !exposed {
		_ = m.UnloadModel(ctx, providerID, name)
		m.Log(LogInfo, providerID, fmt.Sprintf("已关闭模型对外服务: %s", name))
	} else {
		m.Log(LogInfo, providerID, fmt.Sprintf("已开启模型对外服务: %s", name))
	}
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: providerID})
	return nil
}

// LocalLLMModels satisfies gateway.LLMModelBridge by returning locally downloaded & user-enabled
// model IDs for on-demand single-model engines (e.g. LookAtMyQuant).
func (m *Manager) LocalLLMModels(ctx context.Context, providerID string) []string {
	if !m.IsProviderEnabled(providerID) {
		return nil
	}
	p, ok := m.registry.Get(providerID)
	if !ok {
		return nil
	}
	// Only inject on-disk models for engines that load a single model per process on demand.
	if _, isOnDemand := p.(providers.OnDemandModelLoader); !isOnDemand {
		return nil
	}
	mm, ok := p.(providers.ModelManager)
	if !ok {
		return nil
	}
	models, err := mm.ListModels(ctx)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(models))
	for _, item := range models {
		if strings.TrimSpace(item.Name) != "" && m.IsModelExposed(providerID, item.Name) {
			ids = append(ids, item.Name)
		}
	}
	return ids
}

// EnsureLLMModelReady satisfies gateway.LLMModelBridge by triggering transparent on-demand
// model switching/loading for providers implementing OnDemandModelLoader.
func (m *Manager) EnsureLLMModelReady(ctx context.Context, providerID, modelID string) error {
	if !m.IsProviderEnabled(providerID) {
		return fmt.Errorf("引擎 %s 未启用", providerID)
	}
	p, ok := m.registry.Get(providerID)
	if !ok {
		return fmt.Errorf("未找到引擎: %s", providerID)
	}
	loader, ok := p.(providers.OnDemandModelLoader)
	if !ok {
		return nil
	}
	if err := loader.EnsureModelLoaded(ctx, modelID); err != nil {
		return err
	}
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: providerID})
	return nil
}

// UnloadModel evicts a single loaded model from VRAM/RAM if supported by the provider.
func (m *Manager) UnloadModel(ctx context.Context, providerID, modelID string) error {
	p, ok := m.registry.Get(providerID)
	if !ok {
		return fmt.Errorf("未找到引擎: %s", providerID)
	}
	var err error
	if unloader, ok := p.(providers.ModelUnloader); ok {
		err = unloader.UnloadModel(ctx, modelID)
	} else {
		err = p.UnloadVRAM(ctx)
	}
	if err != nil {
		return err
	}
	m.Log(LogInfo, providerID, fmt.Sprintf("已卸载运行中模型: %s", modelID))
	if m.uiActive.Load() > 0 {
		m.SampleGPUAndPublish()
	}
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: providerID})
	return nil
}

// SetDecisionDevice toggles whether the System One decision engine enforces CPU-only execution
// (forceCPU=true -> 0 VRAM & bypasses GPU semaphore; forceCPU=false -> Ollama GPU & respects GPU lock).
func (m *Manager) SetDecisionDevice(forceCPU bool) error {
	if err := m.UpdateConfig(func(c *config.Config) {
		c.Providers.Decision.ForceCPU = forceCPU
	}); err != nil {
		return err
	}
	modeLabel := "纯 CPU (0 显存)"
	if !forceCPU {
		modeLabel = "GPU 自动调度"
	}
	m.Log(LogInfo, "decision", "已切换 System One 决策执行设备 -> "+modeLabel)
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: "decision"})
	return nil
}

// AddDecisionModel adds an Ollama model to System One's decision model pool.
// If setDefault is true or no default model exists yet, it also becomes the default decision model.
func (m *Manager) AddDecisionModel(modelID string, setDefault bool) error {
	name := strings.TrimSpace(modelID)
	if name == "" {
		return fmt.Errorf("模型名称不能为空")
	}
	if err := m.UpdateConfig(func(c *config.Config) {
		existing := c.Providers.Decision.EffectiveModels()
		found := false
		for i, cur := range existing {
			if modelIDMatches(cur, name) {
				existing[i] = name
				found = true
				break
			}
		}
		if !found {
			existing = append(existing, name)
		}
		c.Providers.Decision.Models = existing
		c.Providers.Decision.Mode = "ollama"
		if setDefault || strings.TrimSpace(c.Providers.Decision.Model) == "" {
			c.Providers.Decision.Model = name
		}
	}); err != nil {
		return err
	}
	m.Log(LogInfo, "decision", fmt.Sprintf("已加入 System One 决策模型: %s", name))
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: "decision"})
	return nil
}

// SetDefaultDecisionModel designates an Ollama model as the default System One model
// (used when /v1/systemone requests omit the "model" field) and ensures it is in the pool.
func (m *Manager) SetDefaultDecisionModel(modelID string) error {
	return m.AddDecisionModel(modelID, true)
}

// RemoveDecisionModel removes a single model from System One's decision pool.
// If it was the default, the next remaining decision model is promoted; if none remain,
// System One cleanly falls back to built-in CPU rules.
func (m *Manager) RemoveDecisionModel(modelID string) error {
	name := strings.TrimSpace(modelID)
	if name == "" {
		return nil
	}
	if err := m.UpdateConfig(func(c *config.Config) {
		existing := c.Providers.Decision.EffectiveModels()
		next := make([]string, 0, len(existing))
		for _, cur := range existing {
			if !modelIDMatches(cur, name) {
				next = append(next, cur)
			}
		}
		c.Providers.Decision.Models = next
		if len(next) == 0 {
			c.Providers.Decision.Model = ""
			c.Providers.Decision.Mode = "auto"
		} else if modelIDMatches(c.Providers.Decision.Model, name) || strings.TrimSpace(c.Providers.Decision.Model) == "" {
			c.Providers.Decision.Model = next[0]
		}
	}); err != nil {
		return err
	}
	m.Log(LogInfo, "decision", fmt.Sprintf("已移出 System One 决策模型: %s", name))
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: "decision"})
	return nil
}

// ClearDecisionModel unbinds all Ollama models from System One and returns to built-in CPU heuristics.
func (m *Manager) ClearDecisionModel() error {
	if err := m.UpdateConfig(func(c *config.Config) {
		c.Providers.Decision.Model = ""
		c.Providers.Decision.Models = nil
		c.Providers.Decision.Mode = "auto"
	}); err != nil {
		return err
	}
	m.Log(LogInfo, "decision", "已清空 System One 决策模型绑定，切回内置 CPU 规则引擎")
	m.bus.Publish(Event{Type: EventProviderUpdated, Provider: "decision"})
	return nil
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
	if m.downloads != nil {
		m.downloads.Stop()
	}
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

// ReinstallProvider repairs missing dependencies or cleanly reinstalls an engine without deleting
// downloaded user models or model caches. If the engine was running beforehand, it is restarted.
func (m *Manager) ReinstallProvider(ctx context.Context, id string) error {
	p, ok := m.registry.Get(id)
	if !ok {
		return fmt.Errorf("未找到引擎插件: %s", id)
	}
	opCtx, done := m.registerOp("install:"+id, ctx)
	defer done()

	wasRunning := p.Health(ctx).Online
	_ = p.Stop(ctx)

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

	var err error
	if rp, ok := p.(providers.Reinstaller); ok {
		err = rp.Reinstall(opCtx, ch)
	} else {
		err = p.Install(opCtx, ch)
	}
	close(ch)
	progWG.Wait()
	m.bus.Publish(Event{Type: EventProgress, Provider: id, Progress: &providers.Progress{ProviderID: id, Kind: "engine", Stage: "done"}})

	if err != nil {
		if opCtx.Err() == context.Canceled {
			m.Log(LogWarn, id, "重装/修复已由用户取消")
			return context.Canceled
		}
		m.Log(LogError, id, fmt.Sprintf("重装/修复失败: %v", err))
		return err
	}
	m.Log(LogInfo, id, "引擎重装/修复完成并通过完整性校验")
	if wasRunning && m.IsProviderEnabled(id) {
		if startErr := p.Start(ctx); startErr != nil {
			m.Log(LogWarn, id, fmt.Sprintf("重装后自动启动警告: %v", startErr))
		}
	}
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
		_ = m.UpdateConfig(func(c *config.Config) {
			filterOut := func(cur []string) []string {
				out := make([]string, 0, len(cur))
				for _, item := range cur {
					if !modelIDMatches(item, modelID) {
						out = append(out, item)
					}
				}
				return out
			}
			switch providerID {
			case "ollama":
				c.Providers.Ollama.ExposedModels = filterOut(c.Providers.Ollama.ExposedModels)
				remDec := filterOut(c.Providers.Decision.EffectiveModels())
				c.Providers.Decision.Models = remDec
				if len(remDec) == 0 {
					c.Providers.Decision.Model = ""
					c.Providers.Decision.Mode = "auto"
				} else if modelIDMatches(c.Providers.Decision.Model, modelID) {
					c.Providers.Decision.Model = remDec[0]
				}
			case "lamq":
				c.Providers.LAMQ.ExposedModels = filterOut(c.Providers.LAMQ.ExposedModels)
			}
		})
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

func publicPathForProvider(id string) string {
	switch id {
	case "ollama", "lamq":
		return "/v1/*"
	case "decision":
		return "/v1/systemone"
	case "immich_ml":
		return "/immich/{key}/*"
	case "vision":
		return "/v1/vision/analyze"
	case "whisper":
		return "/v1/audio/transcriptions"
	default:
		return "/"
	}
}

// ProviderCards builds status snapshots for the UI Engines page concurrently.
func (m *Manager) ProviderCards(ctx context.Context) []ProviderStatusCard {
	all := m.registry.All()
	cards := make([]ProviderStatusCard, len(all))
	var wg sync.WaitGroup
	for i, p := range all {
		wg.Add(1)
		go func(idx int, prov providers.Provider) {
			defer wg.Done()
			meta := prov.Meta()
			eCtx, cancelE := context.WithTimeout(ctx, 2*time.Second)
			env := prov.CheckEnv(eCtx)
			cancelE()

			hCtx, cancelH := context.WithTimeout(ctx, 1500*time.Millisecond)
			health := prov.Health(hCtx)
			cancelH()

			mm, hasModels := prov.(providers.ModelManager)
			modelCount := 0
			if hasModels && (health.Online || meta.ID != "ollama") {
				mCtx, cancelM := context.WithTimeout(ctx, 1500*time.Millisecond)
				if list, err := mm.ListModels(mCtx); err == nil {
					modelCount = len(list)
				}
				cancelM()
			}

			vp, canUpgrade := prov.(providers.VersionedProvider)
			_, canReinstall := prov.(providers.Reinstaller)
			ver := health.Version
			if ver == "" && canUpgrade {
				vCtx, cancelV := context.WithTimeout(ctx, 1200*time.Millisecond)
				ver = vp.CurrentVersion(vCtx)
				cancelV()
			}
			cards[idx] = ProviderStatusCard{
				Meta:         meta,
				Enabled:      m.IsProviderEnabled(meta.ID),
				Env:          env,
				Health:       health,
				Version:      ver,
				HasModels:    hasModels,
				CanUpgrade:   canUpgrade,
				CanReinstall: canReinstall,
				PublicPath:   publicPathForProvider(meta.ID),
				ModelCount:   modelCount,
			}
		}(i, p)
	}
	wg.Wait()
	return cards
}

// OverviewSnapshot collects live engine health, active resident models, and real-time endpoint topology
// in a single concurrent pass for the Overview dashboard.
func (m *Manager) OverviewSnapshot(ctx context.Context) OverviewSnapshot {
	cards := m.ProviderCards(ctx)
	cardByID := make(map[string]ProviderStatusCard, len(cards))
	onlineCount := 0
	for _, c := range cards {
		cardByID[c.Meta.ID] = c
		if c.Health.Online {
			onlineCount++
		}
	}

	var ollamaModels, lamqModels []providers.ModelInfo
	var wg sync.WaitGroup
	if p, ok := m.registry.Get("ollama"); ok {
		if mm, ok := p.(providers.ModelManager); ok && cardByID["ollama"].Health.Online {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				defer cancel()
				ollamaModels, _ = mm.ListModels(lCtx)
			}()
		}
	}
	if p, ok := m.registry.Get("lamq"); ok {
		if mm, ok := p.(providers.ModelManager); ok {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				defer cancel()
				lamqModels, _ = mm.ListModels(lCtx)
			}()
		}
	}
	wg.Wait()

	cfg := m.Config()

	// Collect all currently loaded (active resident) models across engines.
	var activeModels []ActiveModelEntry
	for _, om := range ollamaModels {
		if !om.LoadedVRAM {
			continue
		}
		dev := "GPU"
		if om.VRAMUsedMB == 0 {
			dev = "CPU"
		}
		activeModels = append(activeModels, ActiveModelEntry{
			ProviderID:   "ollama",
			ProviderName: "Ollama",
			ModelName:    om.Name,
			Device:       dev,
			VRAMUsedMB:   om.VRAMUsedMB,
			Unloadable:   true,
		})
	}
	lamqDev := "GPU"
	if strings.EqualFold(cfg.Providers.LAMQ.Device, "cpu") {
		lamqDev = "CPU"
	}
	for _, lm := range lamqModels {
		if !lm.LoadedVRAM {
			continue
		}
		activeModels = append(activeModels, ActiveModelEntry{
			ProviderID:   "lamq",
			ProviderName: "LookAtMyQuant",
			ModelName:    lm.Name,
			Device:       lamqDev,
			VRAMUsedMB:   lm.VRAMUsedMB,
			Unloadable:   true,
		})
	}

	endpoints := m.buildEndpoints(cfg, cardByID, ollamaModels, lamqModels, true)

	return OverviewSnapshot{
		Cards:        cards,
		Endpoints:    endpoints,
		ActiveModels: activeModels,
		Metrics:      m.Metrics(),
		OnlineCount:  onlineCount,
		TotalCount:   len(cards),
	}
}

// Endpoints returns ready-to-copy consumer integration cards (fast synchronous fallback from config).
func (m *Manager) Endpoints() []EndpointCard {
	return m.buildEndpoints(m.Config(), nil, nil, nil, false)
}

func (m *Manager) buildEndpoints(
	cfg *config.Config,
	cards map[string]ProviderStatusCard,
	ollamaModels []providers.ModelInfo,
	lamqModels []providers.ModelInfo,
	live bool,
) []EndpointCard {
	ip := PrimaryLANIP()
	port := cfg.ListenPort()
	base := fmt.Sprintf("http://%s:%s", ip, port)

	cardOnline := func(id string) bool {
		if !live || cards == nil {
			return false
		}
		return cards[id].Health.Online
	}

	// 1. Unified OpenAI /v1 endpoint (only exposes models explicitly enabled by the user)
	ollamaEn := cfg.Providers.Ollama.Enabled
	lamqEn := cfg.Providers.LAMQ.Enabled
	llmEnabled := ollamaEn || lamqEn
	var llmBackends []string
	var llmPills []ExposedModelPill
	totalDownloadedLLM := 0
	if ollamaEn {
		exposedOllama := 0
		for _, om := range ollamaModels {
			totalDownloadedLLM++
			if !m.IsModelExposed("ollama", om.Name) {
				continue
			}
			exposedOllama++
			dev := ""
			if om.LoadedVRAM {
				if om.VRAMUsedMB > 0 {
					dev = "GPU"
				} else {
					dev = "CPU"
				}
			}
			llmPills = append(llmPills, ExposedModelPill{
				ID:           om.Name,
				ProviderID:   "ollama",
				ProviderName: "Ollama",
				Running:      om.LoadedVRAM,
				Device:       dev,
				VRAMUsedMB:   om.VRAMUsedMB,
				RoleHint:     "已开启 · 按需加载",
			})
		}
		if live {
			if cardOnline("ollama") {
				llmBackends = append(llmBackends, fmt.Sprintf("Ollama · 在线（已开启 %d/%d 模型）", exposedOllama, len(ollamaModels)))
			} else {
				llmBackends = append(llmBackends, "Ollama · 未启动")
			}
		} else {
			llmBackends = append(llmBackends, fmt.Sprintf("Ollama（已开启 %d 模型）", len(cfg.Providers.Ollama.ExposedModels)))
		}
	}
	if lamqEn {
		lamqDev := "GPU"
		if strings.EqualFold(cfg.Providers.LAMQ.Device, "cpu") {
			lamqDev = "CPU"
		}
		exposedLAMQ := 0
		for _, lm := range lamqModels {
			totalDownloadedLLM++
			if !m.IsModelExposed("lamq", lm.Name) {
				continue
			}
			exposedLAMQ++
			dev := ""
			if lm.LoadedVRAM {
				dev = lamqDev
			}
			llmPills = append(llmPills, ExposedModelPill{
				ID:           lm.Name,
				ProviderID:   "lamq",
				ProviderName: "LookAtMyQuant",
				Running:      lm.LoadedVRAM,
				Device:       dev,
				RoleHint:     "已开启 · 按需切换",
			})
		}
		if live {
			if cardOnline("lamq") {
				llmBackends = append(llmBackends, fmt.Sprintf("LookAtMyQuant · 在线（已开启 %d/%d 模型）", exposedLAMQ, len(lamqModels)))
			} else if exposedLAMQ > 0 {
				llmBackends = append(llmBackends, fmt.Sprintf("LookAtMyQuant · 按需待命（已开启 %d/%d 模型）", exposedLAMQ, len(lamqModels)))
			} else if len(lamqModels) > 0 {
				llmBackends = append(llmBackends, fmt.Sprintf("LookAtMyQuant · 未开启模型（本地 %d 个）", len(lamqModels)))
			} else {
				llmBackends = append(llmBackends, "LookAtMyQuant · 待下载模型")
			}
		} else {
			llmBackends = append(llmBackends, fmt.Sprintf("LookAtMyQuant（已开启 %d 模型）", len(cfg.Providers.LAMQ.ExposedModels)))
		}
	}

	llmStatus, llmStatusText := "disabled", "已停用"
	if llmEnabled {
		if !live {
			llmStatus, llmStatusText = "ready", "已启用"
		} else if cardOnline("ollama") || cardOnline("lamq") || (lamqEn && len(lamqModels) > 0) {
			if len(llmPills) == 0 {
				if totalDownloadedLLM > 0 {
					llmStatus, llmStatusText = "warning", "在线 · 未开启模型"
				} else {
					llmStatus, llmStatusText = "warning", "在线 · 待下载模型"
				}
			} else {
				llmStatus, llmStatusText = "ready", fmt.Sprintf("在线 · %d 个模型已开启", len(llmPills))
			}
		} else {
			llmStatus, llmStatusText = "warning", "引擎未启动"
		}
	}

	llmSubtitle := "统一 OpenAI 兼容入口，按请求 model 字段自动路由"
	if len(llmBackends) > 0 {
		llmSubtitle = strings.Join(llmBackends, "  +  ")
	}

	// 2. System One Decision endpoint
	decCfg := cfg.Providers.Decision
	decMode := strings.ToLower(strings.TrimSpace(decCfg.Mode))
	decModels := decCfg.EffectiveModels()
	decDefault := decCfg.DefaultModel()
	decUsesOllama := decMode == "ollama" || (decMode == "auto" && len(decModels) > 0)
	decGPU := decUsesOllama && !decCfg.ForceCPU
	decDevLabel := "CPU · 0 显存"
	if decGPU {
		decDevLabel = "GPU"
	}
	var decBackends []string
	var decPills []ExposedModelPill
	if decUsesOllama && len(decModels) > 0 {
		if len(decModels) > 1 {
			decBackends = append(decBackends, fmt.Sprintf("Ollama 决策模型 (%d 个) · %s", len(decModels), decDevLabel))
		} else {
			decBackends = append(decBackends, fmt.Sprintf("Ollama 决策模型 · %s", decDevLabel))
		}
		dev := "CPU"
		if decGPU {
			dev = "GPU"
		}
		for _, dm := range decModels {
			running := false
			var vram uint64
			for _, om := range ollamaModels {
				if modelIDMatches(om.Name, dm) && om.LoadedVRAM {
					running = true
					vram = om.VRAMUsedMB
					break
				}
			}
			roleHint := "备选决策"
			if modelIDMatches(dm, decDefault) {
				roleHint = "默认决策"
			}
			decPills = append(decPills, ExposedModelPill{
				ID:           dm,
				ProviderID:   "decision",
				ProviderName: "System One",
				Running:      running,
				Device:       dev,
				VRAMUsedMB:   vram,
				RoleHint:     roleHint,
			})
		}
	} else if decMode == "external" {
		decBackends = append(decBackends, "外部二进制引擎 · CPU")
	} else {
		decBackends = append(decBackends, "内置 Go 规则引擎 · CPU")
		decPills = append(decPills, ExposedModelPill{
			ID:           "builtin-systemone-cpu",
			ProviderID:   "decision",
			ProviderName: "System One",
			Running:      !live || cardOnline("decision"),
			Device:       "CPU",
			RoleHint:     "内置规则",
		})
	}
	decStatus, decStatusText := "disabled", "已停用"
	if decCfg.Enabled {
		if !live {
			decStatus, decStatusText = "ready", "已启用"
		} else if cardOnline("decision") {
			if decUsesOllama && len(decModels) > 0 && !cardOnline("ollama") {
				decStatus, decStatusText = "warning", "依赖的 Ollama 未启动"
			} else if decGPU {
				decStatus, decStatusText = "ready", "在线 · GPU 模式"
			} else {
				decStatus, decStatusText = "ready", "在线 · CPU 模式"
			}
		} else {
			decStatus, decStatusText = "warning", "引擎未启动"
		}
	}

	// Helper for specialized single-purpose GPU providers (Immich / Vision / Whisper)
	specStatus := func(id string, enabled bool) (string, string) {
		if !enabled {
			return "disabled", "已停用"
		}
		if !live {
			return "ready", "已启用"
		}
		if cardOnline(id) {
			return "ready", "在线可用"
		}
		return "warning", "引擎未启动"
	}

	immStatus, immStatusText := specStatus("immich_ml", cfg.Providers.ImmichML.Enabled)
	visStatus, visStatusText := specStatus("vision", cfg.Providers.Vision.Enabled)
	whiStatus, whiStatusText := specStatus("whisper", cfg.Providers.Whisper.Enabled)

	return []EndpointCard{
		{
			ID:          "openai",
			Title:       "OpenAI 兼容统一大模型接口 (LLM)",
			Subtitle:    llmSubtitle,
			URL:         base + "/v1",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl %s/v1/models -H "Authorization: Bearer %s"`, base, cfg.Gateway.BearerToken),
			Enabled:     llmEnabled,
			Status:      llmStatus,
			StatusText:  llmStatusText,
			Backends:    llmBackends,
			Models:      llmPills,
		},
		{
			ID:                   "decision",
			Title:                "System One 结构化决策接口",
			Subtitle:             strings.Join(decBackends, " · "),
			URL:                  base + "/v1/systemone",
			AuthHeader:           "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl:          fmt.Sprintf(`curl -X POST %s/v1/systemone -H "Authorization: Bearer %s" -H "Content-Type: application/json" -d "{\"state\":{\"filename\":\"shot.png\"},\"questions\":{\"is_shot\":{\"type\":\"bool\"}}}"`, base, cfg.Gateway.BearerToken),
			Enabled:              decCfg.Enabled,
			Status:               decStatus,
			StatusText:           decStatusText,
			Backends:             decBackends,
			Models:               decPills,
			DecisionGPU:          decGPU,
			DecisionCanToggleGPU: decUsesOllama && len(decModels) > 0,
		},
		{
			ID:          "immich",
			Title:       "群晖 Immich 远程机器学习 (Remote ML)",
			Subtitle:    "填入 Immich 管理后台 -> 机器学习 -> URL（按需加载人脸与 CLIP 模型）",
			URL:         fmt.Sprintf("%s/immich/%s", base, cfg.Gateway.ImmichPathKey),
			AuthHeader:  "路径密钥鉴权（已内嵌于 URL）",
			ExampleCurl: fmt.Sprintf(`curl %s/immich/%s/ping`, base, cfg.Gateway.ImmichPathKey),
			Enabled:     cfg.Providers.ImmichML.Enabled,
			Status:      immStatus,
			StatusText:  immStatusText,
			Backends:    []string{"Immich ML · " + strings.ToUpper(cfg.Providers.ImmichML.Extra)},
		},
		{
			ID:          "vision",
			Title:       "视觉分析接口 (Vision ONNX)",
			Subtitle:    "动漫角色标签、动漫人脸聚类与照片物体分类（按需加载）",
			URL:         base + "/v1/vision/analyze",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl -X POST %s/v1/vision/analyze -H "Authorization: Bearer %s" -F "tasks=tags,anime_faces,objects" -F "images=@test.jpg"`, base, cfg.Gateway.BearerToken),
			Enabled:     cfg.Providers.Vision.Enabled,
			Status:      visStatus,
			StatusText:  visStatusText,
			Backends:    []string{"Vision · " + strings.ToUpper(cfg.Providers.Vision.Extra)},
			Models: []ExposedModelPill{
				{ID: cfg.Providers.Vision.TaggerModel, ProviderID: "vision", ProviderName: "Vision", RoleHint: "默认标签模型"},
			},
		},
		{
			ID:          "whisper",
			Title:       "语音转字幕接口 (Whisper)",
			Subtitle:    "兼容 OpenAI /v1/audio/transcriptions，支持 JSON / SRT / VTT",
			URL:         base + "/v1/audio/transcriptions",
			AuthHeader:  "Authorization: Bearer " + cfg.Gateway.BearerToken,
			ExampleCurl: fmt.Sprintf(`curl -X POST %s/v1/audio/transcriptions -H "Authorization: Bearer %s" -F "file=@audio.mp3" -F "response_format=srt"`, base, cfg.Gateway.BearerToken),
			Enabled:     cfg.Providers.Whisper.Enabled,
			Status:      whiStatus,
			StatusText:  whiStatusText,
			Backends:    []string{"Whisper · " + strings.ToUpper(cfg.Providers.Whisper.Extra)},
			Models: []ExposedModelPill{
				{ID: cfg.Providers.Whisper.Model, ProviderID: "whisper", ProviderName: "Whisper", RoleHint: "默认语音模型"},
			},
		},
		{
			ID:          "health",
			Title:       "节点健康探针 (Health Probe)",
			Subtitle:    "返回节点状态、显存余量与在线引擎清单（仅受局域网白名单保护）",
			URL:         base + "/health",
			AuthHeader:  "无需密钥（局域网 IP 白名单）",
			ExampleCurl: fmt.Sprintf(`curl %s/health`, base),
			Enabled:     true,
			Status:      "ready",
			StatusText:  "常驻在线",
			Backends:    []string{"内置网关"},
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

// ProbeAll runs an end-to-end 6-route self-check against the local gateway port.
func (m *Manager) ProbeAll(ctx context.Context) []ProbeResult {
	cfg := m.Config()
	base := fmt.Sprintf("http://127.0.0.1:%s", cfg.ListenPort())
	client := &http.Client{Timeout: 5 * time.Second}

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
			detail := "连接失败"
			if strings.Contains(strings.ToLower(err.Error()), "timeout") || strings.Contains(strings.ToLower(err.Error()), "deadline") {
				detail = "请求超时"
			}
			return ProbeResult{ID: id, Name: name, OK: false, Latency: elapsed, Detail: detail}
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

	return []ProbeResult{
		run("health", "网关 /health", http.MethodGet, "/health", "", nil),
		run("openai", "统一 LLM /v1", http.MethodGet, "/v1/models", cfg.Gateway.BearerToken, nil),
		run("immich", "Immich ML", http.MethodGet, "/immich/"+cfg.Gateway.ImmichPathKey+"/ping", "", nil),
		run("vision", "Vision", http.MethodGet, "/v1/vision/health", cfg.Gateway.BearerToken, nil),
		run("whisper", "Whisper", http.MethodGet, "/v1/audio/health", cfg.Gateway.BearerToken, nil),
		run("decision", "System One", http.MethodGet, "/v1/systemone/health", cfg.Gateway.BearerToken, nil),
	}
}
