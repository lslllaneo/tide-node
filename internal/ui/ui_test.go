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
	"tide-node/internal/providers/lamq"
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
	_ = reg.Register(lamq.New(mgr.Config, cat, nil))
	_ = reg.Register(immich.New(mgr.Config, cat, nil))
	_ = reg.Register(decision.New(mgr.Config, cat, nil))

	noopPost := func(fn func()) {}
	var nav *views.NavActions

	wrapTheme := func(fn func()) func() {
		return func() {
			ui.Themed(views.BuildTheme(false)).Style(views.FillAll).Children(fn)
		}
	}

	t.Run("Overview", func(t *testing.T) {
		st := views.NewOverviewState(mgr)
		tester := ui.NewTester(wrapTheme(func() {
			views.RenderOverview(mgr, st, noopPost, nav)
		}), 1100, 720)
		defer tester.Close()
	})

	t.Run("Engines", func(t *testing.T) {
		st := views.NewEnginesState()
		tester := ui.NewTester(wrapTheme(func() {
			views.RenderEngines(mgr, st, noopPost, nav)
		}), 1100, 720)
		defer tester.Close()
	})

	t.Run("ModelsHub", func(t *testing.T) {
		st := views.NewModelsState(mgr)
		st.Results.Set([]providers.ModelSearchResult{
			{Name: "qwen4", Description: "MoE", Sizes: []string{"35b-a3b"}, Capabilities: []string{"vision"}, Pulls: "1.2M", Source: "ollama.com"},
		})
		tester := ui.NewTester(wrapTheme(func() {
			views.RenderModels(mgr, st, noopPost, nav)
		}), 1100, 720)
		defer tester.Close()
	})

	t.Run("ModelsHub_HuggingFace", func(t *testing.T) {
		st := views.NewModelsState(mgr)
		st.ExploreSource.Set(1)
		st.LAMQModels.Set([]providers.ModelInfo{
			{Name: "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", SizeBytes: 15 * 1024 * 1024 * 1024},
		})
		tester := ui.NewTester(wrapTheme(func() {
			views.RenderModels(mgr, st, noopPost, nav)
		}), 1100, 720)
		defer tester.Close()
	})

	t.Run("Settings", func(t *testing.T) {
		st := views.NewSettingsState(mgr)
		tester := ui.NewTester(wrapTheme(func() {
			views.RenderSettings(mgr, st, noopPost, nav)
		}), 1100, 720)
		defer tester.Close()
	})

	t.Run("Logs", func(t *testing.T) {
		mgr.Log(core.LogInfo, "test", "hello ring log")
		mgr.Log(core.LogAudit, "gateway", "192.168.1.50 GET /health -> 200 (1ms)")
		st := views.NewLogsState(mgr)
		tester := ui.NewTester(wrapTheme(func() {
			views.RenderLogs(mgr, st, noopPost, nav)
		}), 1100, 720)
		defer tester.Close()
	})

	if outDir := os.Getenv("TIDE_RENDER_PREVIEW"); outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		ctrl := NewAppController(mgr)
		var nilWin *mygo.Window
		savePNG := func(name string, view func()) {
			img := ui.Render(view, 1120, 740, 1.0)
			f, err := os.Create(filepath.Join(outDir, name))
			if err != nil {
				t.Fatalf("create preview %s: %v", name, err)
			}
			_ = png.Encode(f, img)
			_ = f.Close()
		}
		savePNG("shell_main.png", ctrl.buildMainView(&nilWin))
		savePNG("overview_page.png", wrapTheme(func() {
			cfg.Providers.Decision.Mode = "ollama"
			cfg.Providers.Decision.Model = "qwen3.5:0.8b"
			cfg.Providers.Decision.ForceCPU = true
			st := views.NewOverviewState(mgr)
			st.OnlineCount.Set(3)
			st.TotalCount.Set(6)
			st.ActiveModels.Set([]core.ActiveModelEntry{
				{ProviderID: "ollama", ProviderName: "Ollama", ModelName: "qwen3.5:9b", Device: "GPU", VRAMUsedMB: 6400, Unloadable: true},
				{ProviderID: "ollama", ProviderName: "Ollama", ModelName: "qwen3.5:0.8b", Device: "CPU", VRAMUsedMB: 0, Unloadable: true},
			})
			st.Endpoints.Set([]core.EndpointCard{
				{
					ID: "openai", Title: "OpenAI 兼容统一大模型接口 (LLM)", URL: "http://192.168.1.10:9000/v1",
					Enabled: true, Status: "ready", StatusText: "在线 · 3 个模型可调",
					Backends: []string{"Ollama · 在线 (2 模型)", "LookAtMyQuant · 按需待命 (1 模型)"},
					Models: []core.ExposedModelPill{
						{ID: "qwen3.5:9b", ProviderID: "ollama", ProviderName: "Ollama", Running: true, Device: "GPU", VRAMUsedMB: 6400, RoleHint: "按需加载"},
						{ID: "qwen3.5:0.8b", ProviderID: "ollama", ProviderName: "Ollama", Running: true, Device: "CPU", RoleHint: "按需加载"},
						{ID: "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", ProviderID: "lamq", ProviderName: "LookAtMyQuant", Running: false, RoleHint: "按需切换"},
					},
				},
				{
					ID: "decision", Title: "System One 结构化决策接口", URL: "http://192.168.1.10:9000/v1/systemone",
					Enabled: true, Status: "ready", StatusText: "在线 · CPU 模式",
					Backends: []string{"Ollama 决策模型 · CPU · 0 显存"},
					Models: []core.ExposedModelPill{
						{ID: "qwen3.5:0.8b", ProviderID: "decision", ProviderName: "System One", Running: true, Device: "CPU", RoleHint: "决策模型"},
					},
					DecisionGPU: false, DecisionCanToggleGPU: true,
				},
				{
					ID: "immich", Title: "Immich ML", URL: "http://192.168.1.10:9000/immich/imk_demo1234",
					Enabled: true, Status: "warning", StatusText: "引擎未启动",
					Backends: []string{"Immich ML · CUDA"},
				},
			})
			views.RenderOverview(mgr, st, noopPost, nav)
		}))
		savePNG("engines_page.png", wrapTheme(func() {
			cfg.Providers.Decision.Mode = "ollama"
			cfg.Providers.Decision.Model = "qwen3.5:0.8b"
			cfg.Providers.Decision.ForceCPU = true
			st := views.NewEnginesState()
			st.Loading.Set(false)
			st.Cards.Set([]core.ProviderStatusCard{
				{
					Meta:       providers.ProviderMeta{ID: "ollama", Name: "Ollama", Description: "便携托管 Ollama 推理引擎，兼容 OpenAI API", Resource: providers.ResourceGPU, DefaultPort: 11434},
					Enabled:    true,
					Env:        providers.EnvReport{Ready: true, Installed: true, Detail: "已就绪"},
					Health:     providers.HealthStatus{Online: true, ActiveModel: "qwen3.5:9b", Version: "v0.12.1", ManagedMode: "managed"},
					Version:    "v0.12.1",
					HasModels:  true,
					ModelCount: 3,
					PublicPath: "/v1/*",
					CanUpgrade: true,
				},
				{
					Meta:       providers.ProviderMeta{ID: "lamq", Name: "LookAtMyQuant", Description: "HuggingFace 极限量化大模型引擎 (CUDA)，接入统一 /v1/* 并按需切换", Resource: providers.ResourceGPU, DefaultPort: 3007},
					Enabled:    true,
					Env:        providers.EnvReport{Ready: true, Installed: true, Detail: "已就绪 · CUDA"},
					Health:     providers.HealthStatus{Online: true, ActiveModel: "Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", Version: "main", ManagedMode: "managed"},
					Version:    "main",
					HasModels:  true,
					ModelCount: 2,
					PublicPath: "/v1/*",
					CanUpgrade: true,
				},
				{
					Meta:       providers.ProviderMeta{ID: "decision", Name: "System One", Description: "轻量结构化路由决策，支持纯 CPU 或 Ollama GPU 切换", Resource: providers.ResourceCPU, DefaultPort: 3004},
					Enabled:    true,
					Env:        providers.EnvReport{Ready: true, Installed: true, Detail: "Ollama qwen3.5:0.8b (CPU · 0 VRAM)"},
					Health:     providers.HealthStatus{Online: true, ActiveModel: "Ollama qwen3.5:0.8b (CPU · 0 VRAM)"},
					PublicPath: "/v1/systemone",
					CanUpgrade: false,
				},
				{
					Meta:       providers.ProviderMeta{ID: "immich_ml", Name: "Immich ML", Description: "相册人脸识别与 CLIP 图像语义检索加速", Resource: providers.ResourceGPU, DefaultPort: 3003},
					Enabled:    true,
					Env:        providers.EnvReport{Ready: true, Installed: true, Detail: "Windows 原生环境已就绪"},
					Health:     providers.HealthStatus{Online: true, Version: "v2.2.3", ManagedMode: "managed"},
					Version:    "v2.2.3",
					HasModels:  true,
					ModelCount: 2,
					PublicPath: "/immich/{key}/*",
					CanUpgrade: true,
				},
			})
			views.RenderEngines(mgr, st, noopPost, nav)
		}))
		savePNG("models_hub.png", wrapTheme(func() {
			st := views.NewModelsState(mgr)
			st.DownloadTasks.Set([]core.DownloadTask{
				{ID: "lamq::qwen4", ProviderID: "lamq", ModelID: "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", Status: core.DownloadRunning, Percent: 62, Message: "[2/8] layer_01_cold.bin · 6 线程 192.4 / 310.0 MB (38.5 MB/s)"},
				{ID: "ollama::qwen3.5:4b", ProviderID: "ollama", ModelID: "qwen3.5:4b", Status: core.DownloadPaused, Percent: 35, Message: "已暂停（已保留断点分片，点击继续即可续传）"},
				{ID: "ollama::gemma3:4b", ProviderID: "ollama", ModelID: "gemma3:4b", Status: core.DownloadQueued, Percent: 0, Message: "排队等待下载..."},
			})
			st.LocalModels.Set([]providers.ModelInfo{
				{Name: "qwen3.5:9b", SizeBytes: 6200 * 1024 * 1024, LoadedVRAM: true},
			})
			st.Results.Set([]providers.ModelSearchResult{
				{Name: "qwen4", Description: "阿里新一代旗舰稀疏 MoE 模型，35B 总参仅 3B 激活。", Sizes: []string{"35b-a3b"}, Capabilities: []string{"vision", "thinking", "tools"}, Pulls: "1.8M", Source: "ollama.com"},
				{Name: "qwen3.5", Description: "原生多模态统一架构，9B/4B 为 12GB 显存甜点主力。", Sizes: []string{"4b", "9b", "14b"}, Capabilities: []string{"vision", "tools"}, Pulls: "5.2M", Source: "ollama.com"},
			})
			views.RenderModels(mgr, st, noopPost, nav)
		}))
		savePNG("models_installed.png", wrapTheme(func() {
			cfg.Providers.Ollama.ExposedModels = []string{"qwen3.5:9b"}
			cfg.Providers.LAMQ.ExposedModels = []string{"shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB"}
			cfg.Providers.Decision.Mode = "ollama"
			cfg.Providers.Decision.Model = "pplx-decider-flash:latest"
			cfg.Providers.Decision.ForceCPU = true
			cfg.Providers.LAMQ.Enabled = true
			st := views.NewModelsState(mgr)
			st.SubTab.Set(1)
			st.LoadingLocal.Set(false)
			st.LocalModels.Set([]providers.ModelInfo{
				{Name: "qwen3.5:9b", SizeBytes: 6200 * 1024 * 1024, LoadedVRAM: true, VRAMUsedMB: 6400},
				{Name: "pplx-decider-flash:latest", SizeBytes: 2500 * 1024 * 1024, LoadedVRAM: false},
				{Name: "qwen3-embedding:0.6b", SizeBytes: 420 * 1024 * 1024, LoadedVRAM: false},
			})
			st.LAMQModels.Set([]providers.ModelInfo{
				{Name: "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB", SizeBytes: 14500 * 1024 * 1024, LoadedVRAM: true},
				{Name: "shinmegamiboson/Inkling-2-Mini-LookAtMyQuant-5.4GB", SizeBytes: 5400 * 1024 * 1024, LoadedVRAM: false},
			})
			st.ImmichModels.Set([]providers.ModelInfo{
				{Name: "buffalo_l (人脸识别)", SizeBytes: 325 * 1024 * 1024},
				{Name: "ViT-B-32__openai (CLIP)", SizeBytes: 580 * 1024 * 1024},
			})
			st.OpenImmich.Set(false)
			st.VisionModels.Set([]providers.ModelInfo{
				{Name: "wd-swinv2-tagger-v3", SizeBytes: 446 * 1024 * 1024},
			})
			st.OpenVision.Set(false)
			views.RenderModels(mgr, st, noopPost, nav)
		}))
		savePNG("settings_page.png", wrapTheme(func() {
			st := views.NewSettingsState(mgr)
			views.RenderSettings(mgr, st, noopPost, nav)
		}))
		savePNG("logs_page.png", wrapTheme(func() {
			mgr.Log(core.LogWarn, "scheduler", "检测到高负载进程，准备进入勿扰避让")
			mgr.Log(core.LogError, "vision", "ONNX session init failed: CUDA DLL not found")
			st := views.NewLogsState(mgr)
			views.RenderLogs(mgr, st, noopPost, nav)
		}))
	}
}
