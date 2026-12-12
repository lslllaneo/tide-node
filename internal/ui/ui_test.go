package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"tide-node/internal/config"
	"tide-node/internal/core"
	"tide-node/internal/providers"
	"tide-node/internal/providers/decision"
	"tide-node/internal/providers/immich"
	"tide-node/internal/providers/ollama"
	"tide-node/internal/ui/views"
)

func TestNativeViewsRenderHeadless(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Node.DataDir = filepath.Join(tmp, "data")
	cat, _ := config.LoadCatalog()
	reg := providers.NewRegistry()
	mgr := core.NewManager(filepath.Join(tmp, "config.yaml"), cfg, cat, reg)
	_ = reg.Register(ollama.New(mgr.Config, cat, nil))
	_ = reg.Register(immich.New(mgr.Config, cat, nil))
	_ = reg.Register(decision.New(mgr.Config, cat, nil))

	noopPost := func(fn func()) {}

	t.Run("Overview", func(t *testing.T) {
		st := views.NewOverviewState(mgr)
		tester := ui.NewTester(func() {
			views.RenderOverview(mgr, st, noopPost)
		}, 1040, 700)
		defer tester.Close()
	})

	t.Run("Engines", func(t *testing.T) {
		st := views.NewEnginesState()
		tester := ui.NewTester(func() {
			views.RenderEngines(mgr, st, noopPost)
		}, 1040, 700)
		defer tester.Close()
	})

	t.Run("ModelsHub", func(t *testing.T) {
		st := views.NewModelsState(mgr)
		st.Results.Set([]providers.ModelSearchResult{
			{Name: "qwen4", Description: "MoE", Sizes: []string{"35b-a3b"}, Capabilities: []string{"vision"}, Pulls: "1.2M", Source: "ollama.com"},
		})
		tester := ui.NewTester(func() {
			views.RenderModels(mgr, st, noopPost)
		}, 1040, 700)
		defer tester.Close()
	})

	t.Run("Settings", func(t *testing.T) {
		st := views.NewSettingsState(mgr)
		tester := ui.NewTester(func() {
			views.RenderSettings(mgr, st, noopPost, func() {})
		}, 1040, 700)
		defer tester.Close()
	})

	t.Run("Logs", func(t *testing.T) {
		mgr.Log(core.LogInfo, "test", "hello ring log")
		mgr.Log(core.LogAudit, "gateway", "192.168.1.50 GET /health -> 200 (1ms)")
		st := views.NewLogsState(mgr)
		tester := ui.NewTester(func() {
			views.RenderLogs(mgr, st, noopPost)
		}, 1040, 700)
		defer tester.Close()
	})

	if outDir := os.Getenv("TIDE_RENDER_PREVIEW"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		ctrl := NewAppController(mgr)
		var nilWin *mygo.Window
		savePNG := func(name string, view func()) {
			img := ui.Render(view, 1040, 700, 1.0)
			f, err := os.Create(filepath.Join(outDir, name))
			if err != nil {
				t.Fatalf("create preview %s: %v", name, err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
		savePNG("shell_overview.png", ctrl.buildMainView(&nilWin))
		savePNG("engines_page.png", func() {
			st := views.NewEnginesState()
			st.Loading.Set(false)
			st.Cards.Set([]core.ProviderStatusCard{
				{
					Meta:       providers.ProviderMeta{ID: "ollama", Name: "本地大模型 (Ollama)", Description: "便携托管 Ollama 推理引擎", Resource: providers.ResourceGPU, DefaultPort: 11434},
					Enabled:    true,
					Env:        providers.EnvReport{Ready: true, Installed: true, Detail: "已就绪"},
					Health:     providers.HealthStatus{Online: true, ActiveModel: "qwen3.5:9b", Version: "v0.12.1", ManagedMode: "external"},
					Version:    "v0.12.1",
					CanUpgrade: true,
				},
				{
					Meta:       providers.ProviderMeta{ID: "immich_ml", Name: "Immich ML", Description: "相册人脸识别与 CLIP 图像检索加速", Resource: providers.ResourceGPU, DefaultPort: 3003},
					Enabled:    true,
					Env:        providers.EnvReport{Ready: true, Installed: true, Detail: "Windows 原生环境已就绪"},
					Health:     providers.HealthStatus{Online: true, Version: "v2.2.3", ManagedMode: "managed"},
					Version:    "v2.2.3",
					CanUpgrade: true,
				},
			})
			views.RenderEngines(mgr, st, noopPost)
		})
		savePNG("models_hub.png", func() {
			st := views.NewModelsState(mgr)
			st.Results.Set([]providers.ModelSearchResult{
				{Name: "qwen4", Description: "阿里新一代旗舰稀疏 MoE 模型，35B 总参仅 3B 激活。", Sizes: []string{"35b-a3b"}, Capabilities: []string{"vision", "thinking", "tools"}, Pulls: "1.8M", Source: "ollama.com"},
				{Name: "qwen3.5", Description: "原生多模态统一架构，9B/4B 为 12GB 显存甜点主力。", Sizes: []string{"4b", "9b", "14b"}, Capabilities: []string{"vision", "tools"}, Pulls: "5.2M", Source: "ollama.com"},
			})
			views.RenderModels(mgr, st, noopPost)
		})
		savePNG("logs_page.png", func() {
			st := views.NewLogsState(mgr)
			views.RenderLogs(mgr, st, noopPost)
		})
	}
}
