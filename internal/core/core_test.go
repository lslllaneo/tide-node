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
