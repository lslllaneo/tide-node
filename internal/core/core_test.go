package core

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"tide-node/internal/config"
	"tide-node/internal/providers"
)

type stubProvider struct {
	meta        providers.ProviderMeta
	unloadCount atomic.Int32
	startCount  atomic.Int32
	stopCount   atomic.Int32
}

func (s *stubProvider) Meta() providers.ProviderMeta { return s.meta }
func (s *stubProvider) CheckEnv(context.Context) providers.EnvReport {
	return providers.EnvReport{Ready: true, Installed: true}
}
func (s *stubProvider) Install(context.Context, chan<- providers.Progress) error { return nil }
func (s *stubProvider) Start(context.Context) error {
	s.startCount.Add(1)
	return nil
}
func (s *stubProvider) Stop(context.Context) error {
	s.stopCount.Add(1)
	return nil
}
func (s *stubProvider) Health(context.Context) providers.HealthStatus {
	return providers.HealthStatus{Online: true}
}
func (s *stubProvider) UnloadVRAM(context.Context) error {
	s.unloadCount.Add(1)
	return nil
}
func (s *stubProvider) Routes() []providers.RouteSpec {
	u, _ := url.Parse("http://127.0.0.1:11434")
	return []providers.RouteSpec{{Prefix: "/v1/", Upstream: u, Resource: s.meta.Resource}}
}

func TestRingLogFixedCapacity(t *testing.T) {
	rl := NewRingLog(3)
	for i := 1; i <= 5; i++ {
		rl.Add(LogInfo, "test", "msg")
	}
	if rl.Len() != 3 {
		t.Fatalf("expected len 3, got %d", rl.Len())
	}
	newest := rl.SnapshotNewestFirst()
	if len(newest) != 3 || newest[0].Seq != 5 || newest[2].Seq != 3 {
		t.Fatalf("unexpected ring order: %+v", newest)
	}
}

func TestRingLogFileSinkAndRotation(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "logs", "tide-node.log")
	rl := NewRingLog(10)
	if err := rl.EnableFileSink(logPath, 80); err != nil {
		t.Fatalf("EnableFileSink failed: %v", err)
	}
	rl.Add(LogInfo, "core", "first line that triggers rotation soon")
	rl.Add(LogError, "immich_ml", "second line that exceeds 80 bytes and rotates file")
	rl.Add(LogInfo, "core", "third line in fresh active log")
	_ = rl.Close()

	activeBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("expected active log file: %v", err)
	}
	prevBytes, err := os.ReadFile(filepath.Join(dir, "logs", "tide-node.prev.log"))
	if err != nil {
		t.Fatalf("expected rotated prev log file: %v", err)
	}
	if !strings.Contains(string(activeBytes), "third line") {
		t.Fatalf("active log missing latest entry: %q", string(activeBytes))
	}
	if !strings.Contains(string(prevBytes), "first line") {
		t.Fatalf("prev log missing rotated entry: %q", string(prevBytes))
	}
}

func TestEventBusSubscribeAndUnsubscribe(t *testing.T) {
	bus := NewEventBus()
	var count atomic.Int32
	unsub := bus.Subscribe(func(e Event) { count.Add(1) })
	bus.Publish(Event{Type: EventStateChanged})
	if count.Load() != 1 || bus.SubscriberCount() != 1 {
		t.Fatalf("expected 1 delivery, got %d", count.Load())
	}
	unsub()
	bus.Publish(Event{Type: EventStateChanged})
	if count.Load() != 1 || bus.SubscriberCount() != 0 {
		t.Fatalf("expected no delivery after unsub, got count=%d subs=%d", count.Load(), bus.SubscriberCount())
	}
}

func TestManagerDNDUnloadsGPUOnly(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = filepath.Join(tmp, "data")
	cfg.Providers.Ollama.Enabled = true
	cfg.Providers.Decision.Enabled = true
	cfg.Providers.ImmichML.Enabled = false

	reg := providers.NewRegistry()
	gpuProv := &stubProvider{meta: providers.ProviderMeta{ID: "ollama", Resource: providers.ResourceGPU}}
	cpuProv := &stubProvider{meta: providers.ProviderMeta{ID: "decision", Resource: providers.ResourceCPU}}
	_ = reg.Register(gpuProv)
	_ = reg.Register(cpuProv)

	cat, _ := config.LoadCatalog()
	mgr := NewManager(filepath.Join(tmp, "config.yaml"), cfg, cat, reg)
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	defer mgr.Shutdown(context.Background())

	if mgr.State() != StateReady {
		t.Fatalf("expected ready, got %s", mgr.State())
	}
	if err := mgr.SetDND(context.Background(), true, "gaming"); err != nil {
		t.Fatalf("SetDND failed: %v", err)
	}
	if mgr.State() != StateDND {
		t.Fatalf("expected dnd, got %s", mgr.State())
	}
	if gpuProv.unloadCount.Load() != 1 {
		t.Fatalf("expected GPU provider UnloadVRAM called once, got %d", gpuProv.unloadCount.Load())
	}
	if cpuProv.unloadCount.Load() != 0 {
		t.Fatalf("expected CPU provider UnloadVRAM NOT called, got %d", cpuProv.unloadCount.Load())
	}
}

func TestGPUMonitorAndSystemHelpers(t *testing.T) {
	mon := NewGPUMonitor()
	defer mon.Close()
	snap := mon.Sample()
	t.Logf("NVML sample: available=%v name=%q vram=%d/%dMB temp=%dC err=%q",
		snap.Available, snap.Name, snap.VRAMUsedMB, snap.VRAMTotalMB, snap.TempC, snap.Error)

	procs, err := ListRunningProcesses()
	if err != nil || len(procs) == 0 {
		t.Fatalf("ListRunningProcesses failed: len=%d err=%v", len(procs), err)
	}
	ips := DetectLANIPs()
	if len(ips) == 0 {
		t.Fatal("DetectLANIPs returned empty slice")
	}
}

type stubLLMProvider struct {
	stubProvider
	models        []providers.ModelInfo
	loadedModels  []string
	unloadedModel string
}

func (s *stubLLMProvider) ListModels(context.Context) ([]providers.ModelInfo, error) {
	return s.models, nil
}
func (s *stubLLMProvider) PullModel(context.Context, string, chan<- providers.Progress) error {
	return nil
}
func (s *stubLLMProvider) DeleteModel(context.Context, string) error { return nil }
func (s *stubLLMProvider) EnsureModelLoaded(_ context.Context, id string) error {
	s.loadedModels = append(s.loadedModels, id)
	return nil
}
func (s *stubLLMProvider) UnloadModel(_ context.Context, id string) error {
	s.unloadedModel = id
	return nil
}

func TestOverviewSnapshotDecisionDeviceAndOnDemandBridge(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = filepath.Join(tmp, "data")
	cfg.Providers.Ollama.Enabled = true
	cfg.Providers.LAMQ.Enabled = true
	cfg.Providers.Decision.Enabled = true
	cfg.Providers.Decision.Mode = "ollama"
	cfg.Providers.Decision.Model = "qwen3.5:0.8b"
	cfg.Providers.Decision.ForceCPU = true

	ollamaStub := &stubLLMProvider{
		stubProvider: stubProvider{meta: providers.ProviderMeta{ID: "ollama", Name: "Ollama", Resource: providers.ResourceGPU}},
		models: []providers.ModelInfo{
			{Name: "qwen3.5:9b", SizeBytes: 6 << 30, LoadedVRAM: true, VRAMUsedMB: 6144},
			{Name: "qwen3.5:0.8b", SizeBytes: 600 << 20, LoadedVRAM: false},
		},
	}
	lamqStub := &stubLLMProvider{
		stubProvider: stubProvider{meta: providers.ProviderMeta{ID: "lamq", Name: "LookAtMyQuant", Resource: providers.ResourceGPU}},
		models: []providers.ModelInfo{
			{Name: "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", SizeBytes: 14 << 30, LoadedVRAM: false},
		},
	}
	decStub := &stubProvider{meta: providers.ProviderMeta{ID: "decision", Name: "System One", Resource: providers.ResourceCPU}}

	reg := providers.NewRegistry()
	_ = reg.Register(ollamaStub)
	_ = reg.Register(lamqStub)
	_ = reg.Register(decStub)

	cat, _ := config.LoadCatalog()
	mgr := NewManager(filepath.Join(tmp, "config.yaml"), cfg, cat, reg)

	// 1. Before enabling any models, openai endpoint reports warning (0 exposed) and LocalLLMModels is empty
	snap0 := mgr.OverviewSnapshot(context.Background())
	for _, ep := range snap0.Endpoints {
		if ep.ID == "openai" && (ep.Status != "warning" || len(ep.Models) != 0) {
			t.Fatalf("expected openai warning with 0 exposed models initially, got %+v", ep)
		}
	}
	if len(mgr.LocalLLMModels(context.Background(), "lamq")) != 0 {
		t.Fatalf("expected 0 exposed lamq models before enabling")
	}

	// 2. Explicitly enable 1 Ollama model and 1 LAMQ model
	if err := mgr.SetModelExposed(context.Background(), "ollama", "qwen3.5:9b", true); err != nil {
		t.Fatalf("SetModelExposed ollama failed: %v", err)
	}
	if err := mgr.SetModelExposed(context.Background(), "lamq", "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", true); err != nil {
		t.Fatalf("SetModelExposed lamq failed: %v", err)
	}

	snap := mgr.OverviewSnapshot(context.Background())
	if len(snap.ActiveModels) != 1 || snap.ActiveModels[0].ModelName != "qwen3.5:9b" || snap.ActiveModels[0].Device != "GPU" {
		t.Fatalf("unexpected ActiveModels: %+v", snap.ActiveModels)
	}
	var openaiCard, decCard EndpointCard
	for _, ep := range snap.Endpoints {
		if ep.ID == "openai" {
			openaiCard = ep
		}
		if ep.ID == "decision" {
			decCard = ep
		}
	}
	if openaiCard.Status != "ready" || len(openaiCard.Models) != 2 {
		t.Fatalf("expected openai ready with 2 explicitly enabled models, got %+v", openaiCard)
	}
	if !decCard.DecisionCanToggleGPU || decCard.DecisionGPU {
		t.Fatalf("expected decision toggleable and currently CPU, got %+v", decCard)
	}

	// 3. SetDecisionDevice switches to GPU & ClearDecisionModel unbinds cleanly
	if err := mgr.SetDecisionDevice(false); err != nil {
		t.Fatalf("SetDecisionDevice(false) failed: %v", err)
	}
	if mgr.Config().Providers.Decision.ForceCPU {
		t.Fatalf("expected ForceCPU=false after SetDecisionDevice(false)")
	}
	snap2 := mgr.OverviewSnapshot(context.Background())
	for _, ep := range snap2.Endpoints {
		if ep.ID == "decision" && !ep.DecisionGPU {
			t.Fatalf("expected decision card DecisionGPU=true after toggle, got %+v", ep)
		}
	}
	if err := mgr.ClearDecisionModel(); err != nil {
		t.Fatalf("ClearDecisionModel failed: %v", err)
	}
	if mgr.Config().Providers.Decision.Model != "" || len(mgr.Config().Providers.Decision.Models) != 0 || mgr.Config().Providers.Decision.Mode != "auto" {
		t.Fatalf("expected decision models cleared, got %+v", mgr.Config().Providers.Decision)
	}

	// 3b. Multi-decision-model pool: add two models, switch default, verify Overview pills, remove default promotes next
	if err := mgr.AddDecisionModel("pplx-decider-flash:latest", false); err != nil {
		t.Fatalf("AddDecisionModel(1) failed: %v", err)
	}
	if err := mgr.AddDecisionModel("qwen3.5:0.8b", false); err != nil {
		t.Fatalf("AddDecisionModel(2) failed: %v", err)
	}
	dcMulti := mgr.Config().Providers.Decision
	if dcMulti.DefaultModel() != "pplx-decider-flash:latest" || len(dcMulti.EffectiveModels()) != 2 {
		t.Fatalf("expected 2 decision models with pplx default, got %+v", dcMulti)
	}
	if err := mgr.SetDefaultDecisionModel("qwen3.5:0.8b"); err != nil {
		t.Fatalf("SetDefaultDecisionModel failed: %v", err)
	}
	if mgr.Config().Providers.Decision.DefaultModel() != "qwen3.5:0.8b" {
		t.Fatalf("expected qwen3.5:0.8b promoted to default, got %q", mgr.Config().Providers.Decision.DefaultModel())
	}
	snapMulti := mgr.OverviewSnapshot(context.Background())
	for _, ep := range snapMulti.Endpoints {
		if ep.ID == "decision" && len(ep.Models) != 2 {
			t.Fatalf("expected 2 decision pills in OverviewSnapshot, got %+v", ep.Models)
		}
	}
	if err := mgr.RemoveDecisionModel("qwen3.5:0.8b"); err != nil {
		t.Fatalf("RemoveDecisionModel failed: %v", err)
	}
	if mgr.Config().Providers.Decision.DefaultModel() != "pplx-decider-flash:latest" || len(mgr.Config().Providers.Decision.EffectiveModels()) != 1 {
		t.Fatalf("expected pplx promoted after removing qwen3.5:0.8b, got %+v", mgr.Config().Providers.Decision)
	}

	// 4. LLMModelBridge local listing, on-demand load & disabling unloads VRAM
	localLAMQ := mgr.LocalLLMModels(context.Background(), "lamq")
	if len(localLAMQ) != 1 {
		t.Fatalf("expected 1 enabled local lamq model, got %+v", localLAMQ)
	}
	if err := mgr.EnsureLLMModelReady(context.Background(), "lamq", localLAMQ[0]); err != nil {
		t.Fatalf("EnsureLLMModelReady failed: %v", err)
	}
	if len(lamqStub.loadedModels) != 1 || lamqStub.loadedModels[0] != localLAMQ[0] {
		t.Fatalf("expected lamq EnsureModelLoaded invoked, got %+v", lamqStub.loadedModels)
	}
	if err := mgr.SetModelExposed(context.Background(), "ollama", "qwen3.5:9b", false); err != nil {
		t.Fatalf("SetModelExposed(false) failed: %v", err)
	}
	if ollamaStub.unloadedModel != "qwen3.5:9b" {
		t.Fatalf("expected disabling ollama model to auto-unload qwen3.5:9b, got %q", ollamaStub.unloadedModel)
	}
	if mgr.IsLLMModelExposed("ollama", "qwen3.5:9b") {
		t.Fatalf("expected qwen3.5:9b no longer exposed after disabling")
	}
}

type blockingPullProvider struct {
	stubProvider
	startedCh chan string
	releaseCh chan struct{}
}

func (b *blockingPullProvider) ListModels(context.Context) ([]providers.ModelInfo, error) {
	return nil, nil
}
func (b *blockingPullProvider) DeleteModel(context.Context, string) error { return nil }
func (b *blockingPullProvider) PullModel(ctx context.Context, modelID string, progress chan<- providers.Progress) error {
	if progress != nil {
		progress <- providers.Progress{Stage: "pulling", Percent: 40, Message: "downloading " + modelID}
	}
	select {
	case b.startedCh <- modelID:
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.releaseCh:
		return nil
	}
}

func TestDownloadQueue_MultiModelQueuePauseAndResume(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = filepath.Join(tmp, "data")
	cat, _ := config.LoadCatalog()

	pullProv := &blockingPullProvider{
		stubProvider: stubProvider{meta: providers.ProviderMeta{ID: "ollama", Name: "Ollama", Resource: providers.ResourceGPU}},
		startedCh:    make(chan string, 4),
		releaseCh:    make(chan struct{}),
	}
	reg := providers.NewRegistry()
	_ = reg.Register(pullProv)

	mgr := NewManager(filepath.Join(tmp, "config.yaml"), cfg, cat, reg)
	defer mgr.Shutdown(context.Background())

	t1, _ := mgr.EnqueueModelDownload("ollama", "model-a")
	t2, _ := mgr.EnqueueModelDownload("ollama", "model-b")

	// Wait for model-a to begin downloading.
	if got := <-pullProv.startedCh; got != "model-a" {
		t.Fatalf("expected model-a first, got %s", got)
	}

	// Pause model-a -> queue must pause model-a and automatically start model-b.
	if !mgr.PauseModelDownload(t1.ID) {
		t.Fatalf("PauseModelDownload returned false")
	}
	if got := <-pullProv.startedCh; got != "model-b" {
		t.Fatalf("expected model-b to start after pausing model-a, got %s", got)
	}

	// Allow downloads to complete, then resume model-a.
	close(pullProv.releaseCh)
	if !mgr.ResumeModelDownload(t1.ID) {
		t.Fatalf("ResumeModelDownload returned false")
	}

	// Wait briefly for both tasks to complete.
	deadline := make(chan struct{})
	go func() {
		for {
			tasks := mgr.DownloadTasks()
			done := 0
			for _, tk := range tasks {
				if (tk.ID == t1.ID || tk.ID == t2.ID) && tk.Status == DownloadCompleted {
					done++
				}
			}
			if done == 2 {
				close(deadline)
				return
			}
		}
	}()
	<-deadline
}
