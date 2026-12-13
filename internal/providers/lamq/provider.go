package lamq

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
	"tide-node/internal/runtime/process"
)

//go:embed runner.py
var embeddedRunnerPy []byte

const (
	defaultRepoZipURL   = "https://github.com/ShinMegamiBoson/lookatmyquant/archive/refs/heads/main.zip"
	defaultRepoZipCNURL = "https://gh-proxy.com/https://github.com/ShinMegamiBoson/lookatmyquant/archive/refs/heads/main.zip"
	completeMarkerName  = ".tide_complete.json"
)

// Provider manages the isolated Windows LookAtMyQuant (lamq) CUDA/CPU inference engine
// and pure-Go resumable HuggingFace model repository downloads.
type Provider struct {
	getCfg    func() *config.Config
	catalog   *config.Catalog
	runner    *process.Runner
	client    *http.Client
	onLog     func(string)
	hfBaseOvr []string // Optional test override for HuggingFace base URLs

	mu            sync.Mutex
	loadMu        sync.Mutex
	managedBySelf bool
	activeModel   string
}

func New(getCfg func() *config.Config, catalog *config.Catalog, onLog func(string)) *Provider {
	return &Provider{
		getCfg:  getCfg,
		catalog: catalog,
		runner:  process.NewRunner(onLog),
		client:  &http.Client{Timeout: 6 * time.Second},
		onLog:   onLog,
	}
}

func (p *Provider) Meta() providers.ProviderMeta {
	port := 3007
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.LAMQ.InternalPort > 0 {
		port = cfg.Providers.LAMQ.InternalPort
	}
	return providers.ProviderMeta{
		ID:          "lamq",
		Name:        "LookAtMyQuant",
		Description: "HuggingFace 极限量化大模型引擎 (CUDA)，接入统一 /v1/* OpenAI 接口并按模型名自动路由",
		Resource:    providers.ResourceGPU,
		DefaultPort: port,
	}
}

func (p *Provider) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", p.Meta().DefaultPort)
}

func (p *Provider) engineDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "engines", "lamq")
}

func (p *Provider) sourceDir() string {
	return filepath.Join(p.engineDir(), "src")
}

func (p *Provider) modelsRootDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "models", "lamq")
}

func (p *Provider) reposDir() string {
	return filepath.Join(p.modelsRootDir(), "repos")
}

func (p *Provider) repoDirName(repoID string) string {
	return strings.ReplaceAll(strings.TrimSpace(repoID), "/", "--")
}

func (p *Provider) repoLocalDir(repoID string) string {
	return filepath.Join(p.reposDir(), p.repoDirName(repoID))
}

func (p *Provider) venvPythonPath() string {
	return filepath.Join(p.engineDir(), ".venv", "Scripts", "python.exe")
}

func (p *Provider) venvLamqExePath() string {
	return filepath.Join(p.engineDir(), ".venv", "Scripts", "lamq.exe")
}

func (p *Provider) sitePackagesDir() string {
	return filepath.Join(p.engineDir(), ".venv", "Lib", "site-packages")
}

func (p *Provider) versionFilePath() string {
	return filepath.Join(p.engineDir(), "version.txt")
}

func (p *Provider) hasInstalledTorch(dev string) bool {
	sitePkgs := p.sitePackagesDir()
	if _, err := os.Stat(filepath.Join(sitePkgs, "torch")); err != nil {
		return false
	}
	if strings.ToLower(dev) != "cuda" {
		return true
	}
	entries, err := os.ReadDir(sitePkgs)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if strings.HasPrefix(name, "torch-") && strings.Contains(name, "+cu") && strings.HasSuffix(name, ".dist-info") {
			return true
		}
	}
	return false
}

// inspectRuntime verifies that LookAtMyQuant's source, venv, core Python deps,
// editable `lamq` CLI package, and final completion marker are all present.
func (p *Provider) inspectRuntime() (complete bool, partial bool, missing []string) {
	_, hasRunner := os.Stat(filepath.Join(p.engineDir(), "runner.py"))
	_, hasVenv := os.Stat(p.venvPythonPath())
	_, hasSrc := os.Stat(filepath.Join(p.sourceDir(), "pyproject.toml"))
	_, hasLamqExe := os.Stat(p.venvLamqExePath())
	_, hasVersion := os.Stat(p.versionFilePath())

	sitePkgs := p.sitePackagesDir()
	dev := strings.ToLower(p.deviceName())
	requiredPkgs := []struct {
		dir   string
		label string
	}{
		{"transformers", "transformers"},
		{"safetensors", "safetensors"},
		{"tokenizers", "tokenizers"},
		{"huggingface_hub", "huggingface_hub"},
		{"numpy", "numpy"},
		{"PIL", "pillow"},
	}
	var missingPkgs []string
	if !p.hasInstalledTorch(dev) {
		if dev == "cuda" {
			missingPkgs = append(missingPkgs, "PyTorch (CUDA)")
		} else {
			missingPkgs = append(missingPkgs, "PyTorch")
		}
	}
	if dev == "cuda" {
		if _, err := os.Stat(filepath.Join(sitePkgs, "triton")); err != nil {
			missingPkgs = append(missingPkgs, "triton-windows")
		}
	}
	for _, pkg := range requiredPkgs {
		if _, err := os.Stat(filepath.Join(sitePkgs, pkg.dir)); err != nil {
			missingPkgs = append(missingPkgs, pkg.label)
		}
	}

	if hasRunner == nil && hasVenv == nil && hasSrc == nil &&
		hasLamqExe == nil && hasVersion == nil && len(missingPkgs) == 0 {
		return true, false, nil
	}

	partial = hasRunner == nil || hasVenv == nil || hasSrc == nil
	if p.resolveUV() == "" {
		missing = append(missing, "uv")
	}
	if hasSrc != nil {
		missing = append(missing, "LookAtMyQuant 源码")
	}
	if hasVenv != nil {
		missing = append(missing, fmt.Sprintf("Python %s (%s)", p.pythonVersion(), strings.ToUpper(p.deviceName())))
	}
	if len(missingPkgs) > 0 {
		missing = append(missing, "核心依赖 ("+strings.Join(missingPkgs, "/")+")")
	}
	if hasLamqExe != nil || hasVersion != nil {
		missing = append(missing, "LookAtMyQuant 运行时包 (lamq)")
	}
	return false, partial, missing
}

func (p *Provider) verifyRuntimeImports(ctx context.Context) error {
	checkExpr := "import torch, transformers, safetensors, tokenizers, huggingface_hub, numpy, PIL, runtime_mlx.cli, runtime_cuda"
	if strings.EqualFold(p.deviceName(), "cuda") {
		checkExpr = "import torch, triton, transformers, safetensors, tokenizers, huggingface_hub, numpy, PIL, runtime_mlx.cli, runtime_cuda; assert torch.cuda.is_available(), f'PyTorch CUDA 不可用: {torch.__version__}'"
	}
	var lastLine string
	err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: p.venvPythonPath(),
		Args:   []string{"-c", checkExpr},
		Dir:    p.engineDir(),
	}, func(line string) {
		if strings.TrimSpace(line) != "" {
			lastLine = strings.TrimSpace(line)
		}
	})
	if err != nil {
		if lastLine != "" {
			return fmt.Errorf("%s (%w)", lastLine, err)
		}
		return err
	}
	return nil
}

// Reinstall repairs or cleanly reinstalls LookAtMyQuant without touching downloaded models.
// If PyTorch in the existing venv is healthy, it is reused to avoid re-downloading 2.4 GiB.
func (p *Provider) Reinstall(ctx context.Context, progress chan<- providers.Progress) error {
	_ = p.Stop(ctx)
	_ = os.Remove(p.versionFilePath())

	// If existing venv python is broken or cannot import torch, wipe .venv for a clean rebuild.
	venvDir := filepath.Join(p.engineDir(), ".venv")
	if _, err := os.Stat(p.venvPythonPath()); err == nil {
		checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		checkErr := process.RunCommandHidden(checkCtx, process.StartOptions{
			Binary: p.venvPythonPath(),
			Args:   []string{"-c", "import torch"},
			Dir:    p.engineDir(),
		}, nil)
		cancel()
		if checkErr != nil {
			if p.onLog != nil {
				p.onLog("检测到虚拟环境或 PyTorch 损坏，正在重建独立虚拟环境...")
			}
			_ = os.RemoveAll(venvDir)
		}
	}
	return p.Install(ctx, progress)
}

func (p *Provider) portableUVPath() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "bin", "uv", "uv.exe")
}

func (p *Provider) resolveUV() string {
	portable := p.portableUVPath()
	if _, err := os.Stat(portable); err == nil {
		return portable
	}
	if found, err := exec.LookPath("uv.exe"); err == nil {
		return found
	}
	if found, err := exec.LookPath("uv"); err == nil {
		return found
	}
	return ""
}

func (p *Provider) deviceName() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.LAMQ.Device) != "" {
		return strings.TrimSpace(cfg.Providers.LAMQ.Device)
	}
	if p.catalog != nil && p.catalog.LAMQ.DefaultDevice != "" {
		return p.catalog.LAMQ.DefaultDevice
	}
	return "cuda"
}

func (p *Provider) routerMode() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.LAMQ.RouterMode) != "" {
		return strings.TrimSpace(cfg.Providers.LAMQ.RouterMode)
	}
	if p.catalog != nil && p.catalog.LAMQ.DefaultRouterMode != "" {
		return p.catalog.LAMQ.DefaultRouterMode
	}
	return "stock"
}

func (p *Provider) configuredModel() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.LAMQ.Model) != "" {
		return strings.TrimSpace(cfg.Providers.LAMQ.Model)
	}
	if p.catalog != nil && p.catalog.LAMQ.DefaultModel != "" {
		return p.catalog.LAMQ.DefaultModel
	}
	return "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB"
}

func (p *Provider) pythonVersion() string {
	if p.catalog != nil && strings.TrimSpace(p.catalog.LAMQ.PythonVersion) != "" {
		return strings.TrimSpace(p.catalog.LAMQ.PythonVersion)
	}
	return "3.12"
}

func (p *Provider) hfBaseURLs() []string {
	if len(p.hfBaseOvr) > 0 {
		return p.hfBaseOvr
	}
	cfg := p.getCfg()
	if cfg != nil && cfg.Node.MirrorPreset == "cn" {
		mirror := "https://hf-mirror.com"
		if p.catalog != nil && p.catalog.ImmichML.HFMirrorCN != "" {
			mirror = strings.TrimRight(p.catalog.ImmichML.HFMirrorCN, "/")
		}
		return []string{mirror, "https://huggingface.co"}
	}
	return []string{"https://huggingface.co"}
}

func (p *Provider) buildUVEnv(cfg *config.Config) []string {
	env := []string{
		"UV_CACHE_DIR=" + filepath.Join(cfg.Node.DataDir, "cache", "uv"),
		"UV_PYTHON_INSTALL_DIR=" + filepath.Join(cfg.Node.DataDir, "bin", "python"),
		"UV_LINK_MODE=copy",
	}
	if cfg.Node.MirrorPreset == "cn" && p.catalog != nil && p.catalog.ImmichML.PyPIMirrorCN != "" {
		env = append(env, "UV_DEFAULT_INDEX="+p.catalog.ImmichML.PyPIMirrorCN)
	}
	return env
}

func (p *Provider) ensureRunnerScript() error {
	dir := p.engineDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, "runner.py")
	if cur, err := os.ReadFile(dst); err == nil && string(cur) == string(embeddedRunnerPy) {
		return nil
	}
	return os.WriteFile(dst, embeddedRunnerPy, 0o644)
}

func (p *Provider) ensureWindowsShim() error {
	sitePkgs := filepath.Join(p.engineDir(), ".venv", "Lib", "site-packages")
	if _, err := os.Stat(sitePkgs); err != nil {
		return nil
	}
	return os.WriteFile(filepath.Join(sitePkgs, "sitecustomize.py"), []byte(winSiteCustomizePy), 0o644)
}

func (p *Provider) CheckEnv(ctx context.Context) providers.EnvReport {
	complete, partial, missing := p.inspectRuntime()
	if complete {
		return providers.EnvReport{
			Ready:      true,
			Installed:  true,
			Detail:     fmt.Sprintf("已就绪 · %s · 路由 %s", strings.ToUpper(p.deviceName()), p.routerMode()),
			CanAutoFix: false,
		}
	}

	detail := "待安装"
	hint := "待安装：" + strings.Join(missing, "、")
	if partial {
		detail = "安装不完整，需要修复"
		hint = "上次安装可能中途退出，缺少：" + strings.Join(missing, "、")
	}
	return providers.EnvReport{
		Ready:       true,
		Installed:   false,
		Detail:      detail,
		MissingHint: hint,
		CanAutoFix:  true,
	}
}

func (p *Provider) sourceZipURL(preset string) string {
	if p.catalog != nil {
		if u := p.catalog.LAMQ.SourceZipURL[preset]; u != "" {
			return u
		}
		if u := p.catalog.LAMQ.SourceZipURL["default"]; u != "" {
			return u
		}
	}
	if preset == "cn" {
		return defaultRepoZipCNURL
	}
	return defaultRepoZipURL
}

// Install deploys LookAtMyQuant into an isolated Python 3.12 venv under <data_dir>/engines/lamq.
func (p *Provider) Install(ctx context.Context, progress chan<- providers.Progress) error {
	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
	engDir := p.engineDir()
	srcDir := p.sourceDir()

	report := func(stage string, pct float64, msg string) {
		if progress != nil {
			select {
			case progress <- providers.Progress{Stage: stage, Percent: pct, Message: msg}:
			default:
			}
		}
		if p.onLog != nil {
			p.onLog(msg)
		}
	}

	// Clear completion marker before starting so an interrupted install is never reported as ready.
	_ = os.Remove(p.versionFilePath())

	uvBin := p.resolveUV()
	if uvBin == "" {
		uvURL := ""
		if p.catalog != nil {
			uvURL = p.catalog.ImmichML.UVURL[preset]
			if uvURL == "" {
				uvURL = p.catalog.ImmichML.UVURL["default"]
			}
		}
		if uvURL == "" {
			uvURL = "https://github.com/astral-sh/uv/releases/latest/download/uv-x86_64-pc-windows-msvc.zip"
		}
		uvZip := filepath.Join(cfg.Node.DataDir, "downloads", "uv-windows.zip")
		uvDir := filepath.Join(cfg.Node.DataDir, "bin", "uv")
		report("downloading", 4, "正在下载便携版 uv...")
		if err := process.DownloadFile(ctx, uvURL, uvZip, "", func(stage string, pct float64, msg string) {
			report(stage, 4+pct*0.10, "uv: "+msg)
		}); err != nil {
			return fmt.Errorf("下载 uv 失败: %w", err)
		}
		if err := process.ExtractZip(ctx, uvZip, uvDir, func(stage string, pct float64, msg string) {
			report(stage, 14+pct*0.03, msg)
		}); err != nil {
			return fmt.Errorf("解压 uv 失败: %w", err)
		}
		_ = os.Remove(uvZip)
		uvBin = p.resolveUV()
		if uvBin == "" {
			return fmt.Errorf("解压后未找到 uv.exe")
		}
	}

	// Download & extract LookAtMyQuant source archive (no git CLI required on Windows).
	zipPath := filepath.Join(cfg.Node.DataDir, "downloads", "lookatmyquant-main.zip")
	rawURL := p.sourceZipURL(preset)
	report("downloading", 18, "正在下载 LookAtMyQuant 引擎源码...")
	if err := process.DownloadFile(ctx, rawURL, zipPath, "", func(stage string, pct float64, msg string) {
		report(stage, 18+pct*0.14, "LookAtMyQuant: "+msg)
	}); err != nil {
		// If CN proxy fails, try direct GitHub automatically.
		if preset == "cn" && rawURL != defaultRepoZipURL {
			report("downloading", 20, "镜像下载失败，切换 GitHub 官方源重试...")
			err = process.DownloadFile(ctx, defaultRepoZipURL, zipPath, "", func(stage string, pct float64, msg string) {
				report(stage, 20+pct*0.12, "LookAtMyQuant: "+msg)
			})
		}
		if err != nil {
			return fmt.Errorf("下载 LookAtMyQuant 源码失败: %w", err)
		}
	}

	tmpExtract := filepath.Join(engDir, "src_tmp")
	_ = os.RemoveAll(tmpExtract)
	report("extracting", 34, "正在解压 LookAtMyQuant 源码...")
	if err := process.ExtractZip(ctx, zipPath, tmpExtract, func(stage string, pct float64, msg string) {
		report(stage, 34+pct*0.06, msg)
	}); err != nil {
		return fmt.Errorf("解压 LookAtMyQuant 源码失败: %w", err)
	}
	_ = os.Remove(zipPath)

	// Flatten single top-level archive folder (e.g. lookatmyquant-main/) into srcDir.
	extractedRoot := tmpExtract
	if entries, err := os.ReadDir(tmpExtract); err == nil && len(entries) == 1 && entries[0].IsDir() {
		extractedRoot = filepath.Join(tmpExtract, entries[0].Name())
	}
	_ = os.RemoveAll(srcDir)
	if err := os.Rename(extractedRoot, srcDir); err != nil {
		return fmt.Errorf("部署源码目录失败: %w", err)
	}
	_ = os.RemoveAll(tmpExtract)

	if err := p.ensureRunnerScript(); err != nil {
		return fmt.Errorf("写入 runner.py 失败: %w", err)
	}

	uvEnv := p.buildUVEnv(cfg)
	venvDir := filepath.Join(engDir, ".venv")
	if _, err := os.Stat(p.venvPythonPath()); err != nil {
		report("pulling", 42, fmt.Sprintf("正在创建 Python %s 独立虚拟环境...", p.pythonVersion()))
		if err := process.RunCommandHidden(ctx, process.StartOptions{
			Binary: uvBin,
			Args:   []string{"venv", venvDir, "--python", p.pythonVersion()},
			Dir:    engDir,
			Env:    uvEnv,
		}, func(line string) {
			report("pulling", 46, line)
		}); err != nil {
			return fmt.Errorf("创建 Python 虚拟环境失败: %w", err)
		}
	}

	dev := strings.ToLower(p.deviceName())
	if p.hasInstalledTorch(dev) {
		report("pulling", 74, fmt.Sprintf("检测到已安装 PyTorch (%s)，跳过重复下载...", strings.ToUpper(dev)))
	} else if dev == "cuda" {
		report("pulling", 50, "正在安装 PyTorch 2.14.0 CUDA 12.6 运行时（体积较大，请耐心等待）...")
		torchArgs := []string{
			"pip", "install", "--python", p.venvPythonPath(),
			"--index-url", "https://download.pytorch.org/whl/cu126",
			"--reinstall-package", "torch",
			"torch==2.14.0",
		}
		lines := 0
		if err := process.RunCommandHidden(ctx, process.StartOptions{
			Binary: uvBin,
			Args:   torchArgs,
			Dir:    engDir,
			Env:    uvEnv,
		}, func(line string) {
			lines++
			pct := min(74.0, 50.0+float64(lines)*0.6)
			report("pulling", pct, line)
		}); err != nil {
			return fmt.Errorf("安装 PyTorch CUDA 失败: %w", err)
		}
	} else {
		report("pulling", 50, "正在安装 PyTorch CPU 运行时...")
		if err := process.RunCommandHidden(ctx, process.StartOptions{
			Binary: uvBin,
			Args:   []string{"pip", "install", "--python", p.venvPythonPath(), "torch"},
			Dir:    engDir,
			Env:    uvEnv,
		}, func(line string) {
			report("pulling", 65, line)
		}); err != nil {
			return fmt.Errorf("安装 PyTorch CPU 失败: %w", err)
		}
	}

	// Core runtime dependencies + Windows Triton (PyTorch on Windows does not bundle triton).
	corePkgs := []string{
		"huggingface_hub",
		"safetensors",
		"tokenizers",
		"transformers",
		"numpy",
		"pillow",
	}
	if dev == "cuda" {
		corePkgs = append(corePkgs, "triton-windows>=3.8,<3.9")
	}

	report("pulling", 76, "正在安装 HuggingFace、Triton 与核心推理依赖...")
	if err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   append([]string{"pip", "install", "--python", p.venvPythonPath()}, corePkgs...),
		Dir:    engDir,
		Env:    uvEnv,
	}, func(line string) {
		report("pulling", 84, line)
	}); err != nil {
		return fmt.Errorf("安装 LookAtMyQuant 核心依赖失败: %w", err)
	}

	// Always install LookAtMyQuant with --no-deps so upstream's [cuda] extra (which pins unindexed
	// torch==2.14.0) can never overwrite our CUDA PyTorch wheel with PyPI's CPU-only torch wheel.
	report("pulling", 88, "正在安装 LookAtMyQuant 运行时包...")
	if err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   []string{"pip", "install", "--python", p.venvPythonPath(), "--no-deps", "-e", srcDir},
		Dir:    engDir,
		Env:    uvEnv,
	}, func(line string) {
		report("pulling", 95, line)
	}); err != nil {
		return fmt.Errorf("安装 LookAtMyQuant 包失败: %w", err)
	}

	if err := p.ensureWindowsShim(); err != nil {
		return fmt.Errorf("写入 Windows CUDA/pread 兼容层失败: %w", err)
	}

	report("pulling", 98, "正在校验 LookAtMyQuant 核心依赖完整性...")
	if err := p.verifyRuntimeImports(ctx); err != nil {
		return fmt.Errorf("安装完整性校验失败（依赖缺失或损坏）: %w", err)
	}
	if _, err := os.Stat(p.venvLamqExePath()); err != nil {
		return fmt.Errorf("安装完整性校验失败：未生成 lamq.exe 入口程序")
	}

	_ = os.WriteFile(p.versionFilePath(), []byte("main"), 0o644)
	report("done", 100, fmt.Sprintf("LookAtMyQuant 引擎安装完成并校验通过 (%s)", strings.ToUpper(dev)))
	return nil
}

func (p *Provider) Start(ctx context.Context) error {
	p.loadMu.Lock()
	defer p.loadMu.Unlock()

	if p.ping(ctx) {
		return nil
	}

	modelID := p.configuredModel()
	repoID, localDir, ok := p.resolveLocalModel(modelID)
	if !ok {
		// Fall back cleanly to the first locally downloaded model if the default hasn't been pulled yet.
		if models, err := p.ListModels(ctx); err == nil && len(models) > 0 {
			if fbRepo, fbDir, fbOK := p.resolveLocalModel(models[0].Name); fbOK {
				repoID, localDir, ok = fbRepo, fbDir, true
			}
		}
	}
	if !ok {
		if norm, _ := NormalizeHFRepoID(modelID); norm != "" {
			modelID = norm
		}
		return fmt.Errorf("尚未下载模型 %s，请先前往「模型 -> 发现模型 -> HuggingFace」拉取该模型", modelID)
	}
	return p.startWithRepoLocked(ctx, repoID, localDir)
}

// EnsureModelLoaded implements providers.OnDemandModelLoader so the unified /v1/ gateway
// can transparently switch and start any locally downloaded LookAtMyQuant model on demand.
func (p *Provider) EnsureModelLoaded(ctx context.Context, modelID string) error {
	p.loadMu.Lock()
	defer p.loadMu.Unlock()

	repoID, localDir, ok := p.resolveLocalModel(modelID)
	if !ok {
		return fmt.Errorf("LookAtMyQuant 本地未找到已下载模型 %q", modelID)
	}

	p.mu.Lock()
	curActive := p.activeModel
	p.mu.Unlock()
	if strings.EqualFold(curActive, repoID) && p.runner.IsRunning() && p.ping(ctx) {
		return nil
	}

	if p.onLog != nil {
		if curActive != "" && !strings.EqualFold(curActive, repoID) {
			p.onLog(fmt.Sprintf("按需切换 LookAtMyQuant 模型: %s -> %s", curActive, repoID))
		} else {
			p.onLog(fmt.Sprintf("按需加载 LookAtMyQuant 模型: %s", repoID))
		}
	}
	_ = p.Stop(ctx)
	return p.startWithRepoLocked(ctx, repoID, localDir)
}

// UnloadModel implements providers.ModelUnloader by stopping the single-model process.
func (p *Provider) UnloadModel(ctx context.Context, modelID string) error {
	p.mu.Lock()
	active := p.activeModel
	p.mu.Unlock()
	if modelID == "" || active == "" || strings.EqualFold(active, modelID) {
		return p.Stop(ctx)
	}
	return nil
}

func (p *Provider) resolveLocalModel(modelID string) (string, string, bool) {
	want := strings.TrimSpace(modelID)
	if want == "" {
		return "", "", false
	}
	norm, _ := NormalizeHFRepoID(want)
	candidates := []string{strings.ToLower(want)}
	if norm != "" {
		candidates = append(candidates, strings.ToLower(norm))
		if dir := p.repoLocalDir(norm); p.isRepoDownloaded(dir) {
			return norm, dir, true
		}
	}
	// Scan downloaded repos to match short names (after '/') or '--' dir names.
	models, err := p.ListModels(context.Background())
	if err != nil {
		return "", "", false
	}
	for _, m := range models {
		repo := strings.TrimSpace(m.Name)
		lowRepo := strings.ToLower(repo)
		lowDir := strings.ToLower(p.repoDirName(repo))
		shortName := lowRepo
		if _, after, hasSlash := strings.Cut(lowRepo, "/"); hasSlash && after != "" {
			shortName = after
		}
		for _, c := range candidates {
			if c == lowRepo || c == lowDir || c == shortName {
				dir := p.repoLocalDir(repo)
				if p.isRepoDownloaded(dir) {
					return repo, dir, true
				}
			}
		}
	}
	return "", "", false
}

func (p *Provider) startWithRepoLocked(ctx context.Context, repoID, localDir string) error {
	venvPy := p.venvPythonPath()
	complete, partial, missing := p.inspectRuntime()
	if !complete {
		if partial {
			return fmt.Errorf("LookAtMyQuant 运行环境未安装完整（缺少：%s），请前往「引擎」页点击「一键安装」补齐依赖", strings.Join(missing, "、"))
		}
		return fmt.Errorf("LookAtMyQuant 引擎尚未安装，请先在「引擎」页点击「一键安装」")
	}
	if err := p.ensureRunnerScript(); err != nil {
		return err
	}
	if err := p.ensureWindowsShim(); err != nil {
		return err
	}

	cfg := p.getCfg()
	hfCacheDir := filepath.Join(p.modelsRootDir(), "hf")
	_ = os.MkdirAll(hfCacheDir, 0o755)

	portStr := strconv.Itoa(p.Meta().DefaultPort)
	env := []string{
		"LAMQ_MODEL_DIR=" + localDir,
		"LAMQ_MODEL_ID=" + repoID,
		"LAMQ_HOST=127.0.0.1",
		"LAMQ_PORT=" + portStr,
		"LAMQ_DEVICE=" + p.deviceName(),
		"LAMQ_ROUTER_MODE=" + p.routerMode(),
		"HF_HOME=" + hfCacheDir,
		"HF_HUB_OFFLINE=1",
		"PYTHONUNBUFFERED=1",
	}
	if cfg.Node.MirrorPreset == "cn" && p.catalog != nil && p.catalog.ImmichML.HFMirrorCN != "" {
		env = append(env, "HF_ENDPOINT="+p.catalog.ImmichML.HFMirrorCN)
	}

	if err := p.runner.Start(ctx, process.StartOptions{
		Binary: venvPy,
		Args:   []string{"runner.py"},
		Dir:    p.engineDir(),
		Env:    env,
	}); err != nil {
		return err
	}

	p.mu.Lock()
	p.managedBySelf = true
	p.activeModel = repoID
	p.mu.Unlock()

	deadline := time.Now().Add(240 * time.Second)
	for time.Now().Before(deadline) {
		if p.ping(ctx) {
			return nil
		}
		if !p.runner.IsRunning() {
			detail := p.runner.LastOutput()
			if detail == "" {
				detail = "子进程意外退出，请查看日志"
			}
			return fmt.Errorf("LookAtMyQuant 启动失败: %s", detail)
		}
		select {
		case <-ctx.Done():
			_ = p.Stop(context.Background())
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	_ = p.Stop(context.Background())
	return fmt.Errorf("LookAtMyQuant 在 %s 启动超时（模型加载或首轮编译时间过长）", p.baseURL())
}

func (p *Provider) Stop(ctx context.Context) error {
	p.mu.Lock()
	managed := p.managedBySelf
	p.managedBySelf = false
	p.activeModel = ""
	p.mu.Unlock()
	if !managed {
		return nil
	}
	return p.runner.Stop(ctx)
}

func (p *Provider) ping(ctx context.Context) bool {
	for _, path := range []string{"/health", "/v1/models"} {
		reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+path, nil)
		if err != nil {
			cancel()
			continue
		}
		resp, err := p.client.Do(req)
		cancel()
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
	}
	return false
}

func (p *Provider) Health(ctx context.Context) providers.HealthStatus {
	if !p.ping(ctx) {
		return providers.HealthStatus{Online: false, Error: "LookAtMyQuant 进程未运行"}
	}
	p.mu.Lock()
	active := p.activeModel
	managed := p.managedBySelf
	p.mu.Unlock()
	if active == "" {
		active = p.configuredModel()
	}
	// Trim org prefix in compact pill display if very long
	shortActive := active
	if idx := strings.LastIndex(shortActive, "/"); idx >= 0 && idx+1 < len(shortActive) {
		shortActive = shortActive[idx+1:]
	}
	mode := "external"
	if managed {
		mode = "managed"
	}
	return providers.HealthStatus{
		Online:      true,
		ActiveModel: shortActive,
		Version:     p.CurrentVersion(ctx),
		ManagedMode: mode,
	}
}

func (p *Provider) UnloadVRAM(ctx context.Context) error {
	return p.Stop(ctx)
}

func (p *Provider) Routes() []providers.RouteSpec {
	u, _ := url.Parse(p.baseURL())
	return []providers.RouteSpec{
		{
			ProviderID: "lamq",
			Prefix:     "/v1/",
			Upstream:   u,
			Auth:       providers.AuthBearerToken,
			Resource:   providers.ResourceGPU,
			SupportSSE: true,
		},
	}
}

// CurrentVersion satisfies providers.VersionedProvider.
func (p *Provider) CurrentVersion(ctx context.Context) string {
	b, err := os.ReadFile(filepath.Join(p.engineDir(), "version.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// LatestVersion queries GitHub commits API for the latest commit short SHA on main.
func (p *Provider) LatestVersion(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.github.com/repos/ShinMegamiBoson/lookatmyquant/commits/main", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "TideNode/1.0")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API HTTP %d", resp.StatusCode)
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&c); err != nil {
		return "", err
	}
	if len(c.SHA) >= 7 {
		return c.SHA[:7], nil
	}
	return c.SHA, nil
}

// Upgrade refreshes LookAtMyQuant from the latest main branch while preserving downloaded models.
func (p *Provider) Upgrade(ctx context.Context, targetVersion string, progress chan<- providers.Progress) error {
	cur := p.CurrentVersion(ctx)
	latest, _ := p.LatestVersion(ctx)
	if cur != "" && latest != "" && strings.EqualFold(cur, latest) {
		return fmt.Errorf("ALREADY_UP_TO_DATE:%s", cur)
	}
	wasRunning := p.ping(ctx)
	_ = p.Stop(ctx)
	if err := p.Install(ctx, progress); err != nil {
		return err
	}
	if latest != "" {
		_ = os.WriteFile(filepath.Join(p.engineDir(), "version.txt"), []byte(latest), 0o644)
	}
	if wasRunning {
		return p.Start(ctx)
	}
	return nil
}

func hasIncompletePartFiles(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".part.meta.json") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func (p *Provider) isRepoDownloaded(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, completeMarkerName)); err == nil {
		return !hasIncompletePartFiles(dir)
	}
	if hasIncompletePartFiles(dir) {
		return false
	}
	// Accept manually copied complete directories only if config.json AND at least one weight file exist.
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		return false
	}
	hasWeights := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		low := strings.ToLower(d.Name())
		if strings.HasSuffix(low, ".safetensors") || strings.HasSuffix(low, ".bin") || strings.HasSuffix(low, ".gguf") {
			hasWeights = true
			return fs.SkipAll
		}
		return nil
	})
	return hasWeights
}

// ListModels scans <data_dir>/models/lamq/repos/ and returns only completely downloaded & verified models.
func (p *Provider) ListModels(ctx context.Context) ([]providers.ModelInfo, error) {
	root := p.reposDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	p.mu.Lock()
	active := p.activeModel
	p.mu.Unlock()
	running := active != "" && p.runner.IsRunning()

	var out []providers.ModelInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dirName := entry.Name()
		full := filepath.Join(root, dirName)
		if !p.isRepoDownloaded(full) {
			continue
		}
		repoID := strings.Replace(dirName, "--", "/", 1)
		if markerBytes, err := os.ReadFile(filepath.Join(full, completeMarkerName)); err == nil {
			var meta struct {
				RepoID string `json:"repo_id"`
			}
			if json.Unmarshal(markerBytes, &meta) == nil && meta.RepoID != "" {
				repoID = meta.RepoID
			}
		}
		out = append(out, providers.ModelInfo{
			Name:       repoID,
			SizeBytes:  dirSizeBytes(full),
			LoadedVRAM: running && strings.EqualFold(active, repoID),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type hfTreeItem struct {
	Type string `json:"type"` // "file" | "directory"
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *struct {
		OID  string `json:"oid"`
		Size int64  `json:"size"`
	} `json:"lfs,omitempty"`
}

func (f hfTreeItem) effectiveSize() int64 {
	if f.LFS != nil && f.LFS.Size > 0 {
		return f.LFS.Size
	}
	return f.Size
}

func (f hfTreeItem) expectedSHA256() string {
	if f.LFS != nil {
		oid := strings.TrimSpace(f.LFS.OID)
		if len(oid) == 64 {
			return oid
		}
	}
	return ""
}

func shouldSkipRepoFile(relPath string) bool {
	base := strings.ToLower(filepath.Base(relPath))
	if base == ".gitattributes" || base == ".gitignore" || strings.HasPrefix(relPath, ".git/") {
		return true
	}
	return false
}

// PullModel downloads all files of a HuggingFace LookAtMyQuant repository directly in pure Go
// with mirror support, breakpoint resume, cancellation, and byte-accurate progress reporting.
func (p *Provider) PullModel(ctx context.Context, modelID string, progress chan<- providers.Progress) error {
	repoID, _ := NormalizeHFRepoID(modelID)
	if repoID == "" {
		return fmt.Errorf("无效的 HuggingFace 模型仓库地址: %q（格式示例：shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB）", modelID)
	}

	report := func(stage string, pct float64, msg string) {
		if progress != nil {
			select {
			case progress <- providers.Progress{Stage: stage, Percent: pct, Message: msg}:
			default:
			}
		}
	}

	report("pulling", 1, fmt.Sprintf("正在获取 %s 文件清单...", repoID))
	baseURL, files, err := p.fetchHFTree(ctx, repoID)
	if err != nil {
		return fmt.Errorf("读取 HuggingFace 仓库 %s 失败: %w", repoID, err)
	}
	if len(files) == 0 {
		return fmt.Errorf("HuggingFace 仓库 %s 中没有可下载的模型文件", repoID)
	}

	destRoot := p.repoLocalDir(repoID)
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return err
	}
	// Remove any previous completion marker until every file is downloaded & verified.
	_ = os.Remove(filepath.Join(destRoot, completeMarkerName))
	cleanDest := filepath.Clean(destRoot) + string(os.PathSeparator)

	var totalBytes int64
	for _, f := range files {
		totalBytes += f.effectiveSize()
	}

	var completedBefore int64
	for idx, f := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		targetPath := filepath.Clean(filepath.Join(destRoot, filepath.FromSlash(f.Path)))
		if !strings.HasPrefix(targetPath, cleanDest) {
			return fmt.Errorf("拒绝写入非法文件路径: %s", f.Path)
		}

		fileSize := f.effectiveSize()
		wantSHA := f.expectedSHA256()

		// Skip already-downloaded files only when BOTH size AND SHA256 (if LFS) verify cleanly.
		if st, err := os.Stat(targetPath); err == nil && !st.IsDir() && (fileSize == 0 || st.Size() == fileSize) {
			valid := true
			if wantSHA != "" {
				report("pulling", float64(completedBefore)*100.0/max(float64(totalBytes), 1), fmt.Sprintf("[%d/%d] 校验已缓存 %s (SHA256)...", idx+1, len(files), filepath.Base(f.Path)))
				if verifyErr := process.VerifySHA256(targetPath, wantSHA); verifyErr != nil {
					valid = false
					_ = os.Remove(targetPath)
				}
			}
			if valid {
				completedBefore += fileSize
				if totalBytes > 0 {
					report("pulling", float64(completedBefore)*100.0/float64(totalBytes), fmt.Sprintf("[%d/%d] 已校验 %s", idx+1, len(files), f.Path))
				}
				continue
			}
		}

		// URL-encode path segments cleanly while preserving slashes.
		segs := strings.Split(f.Path, "/")
		for i := range segs {
			segs[i] = url.PathEscape(segs[i])
		}
		fileURL := fmt.Sprintf("%s/%s/resolve/main/%s", baseURL, repoID, strings.Join(segs, "/"))
		err := process.DownloadFile(ctx, fileURL, targetPath, wantSHA, func(stage string, filePct float64, msg string) {
			overallPct := 0.0
			if totalBytes > 0 {
				curBytes := float64(completedBefore) + float64(fileSize)*(filePct/100.0)
				overallPct = min(99.5, curBytes*100.0/float64(totalBytes))
			} else {
				overallPct = (float64(idx) + filePct/100.0) * 100.0 / float64(len(files))
			}
			report("pulling", overallPct, fmt.Sprintf("[%d/%d] %s · %s", idx+1, len(files), filepath.Base(f.Path), msg))
		})
		if err != nil {
			// If CN mirror failed mid-file, retry that file directly on huggingface.co.
			if baseURL != "https://huggingface.co" && len(p.hfBaseOvr) == 0 && ctx.Err() == nil {
				directURL := fmt.Sprintf("https://huggingface.co/%s/resolve/main/%s", repoID, strings.Join(segs, "/"))
				err = process.DownloadFile(ctx, directURL, targetPath, wantSHA, func(stage string, filePct float64, msg string) {
					overallPct := 0.0
					if totalBytes > 0 {
						curBytes := float64(completedBefore) + float64(fileSize)*(filePct/100.0)
						overallPct = min(99.5, curBytes*100.0/float64(totalBytes))
					}
					report("pulling", overallPct, fmt.Sprintf("[%d/%d] %s (直连) · %s", idx+1, len(files), filepath.Base(f.Path), msg))
				})
			}
			if err != nil {
				return fmt.Errorf("下载文件 %s 失败: %w", f.Path, err)
			}
		}
		completedBefore += fileSize
	}

	marker, _ := json.MarshalIndent(map[string]any{
		"repo_id":      repoID,
		"files":        len(files),
		"total_bytes":  totalBytes,
		"verified":     true,
		"completed_at": time.Now().Format(time.RFC3339),
	}, "", "  ")
	_ = os.WriteFile(filepath.Join(destRoot, completeMarkerName), marker, 0o644)

	report("done", 100, fmt.Sprintf("%s 下载并校验完成", repoID))
	return nil
}

func (p *Provider) fetchHFTree(ctx context.Context, repoID string) (string, []hfTreeItem, error) {
	var lastErr error
	for _, base := range p.hfBaseURLs() {
		treeURL := fmt.Sprintf("%s/api/models/%s/tree/main?recursive=true", strings.TrimRight(base, "/"), repoID)
		reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, treeURL, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "TideNode/1.0")
		req.Header.Set("Accept", "application/json")
		resp, err := p.client.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			cancel()
			lastErr = fmt.Errorf("%s 返回 HTTP %d", base, resp.StatusCode)
			continue
		}
		var items []hfTreeItem
		decErr := json.NewDecoder(resp.Body).Decode(&items)
		_ = resp.Body.Close()
		cancel()
		if decErr != nil {
			lastErr = decErr
			continue
		}
		var files []hfTreeItem
		for _, it := range items {
			if it.Type != "file" || it.Path == "" || shouldSkipRepoFile(it.Path) {
				continue
			}
			files = append(files, it)
		}
		return strings.TrimRight(base, "/"), files, nil
	}
	return "", nil, lastErr
}

// DeleteModel safely removes a downloaded LookAtMyQuant model repository from disk.
func (p *Provider) DeleteModel(ctx context.Context, modelID string) error {
	repoID, _ := NormalizeHFRepoID(modelID)
	if repoID == "" {
		return fmt.Errorf("非法的 HuggingFace 模型名称: %q", modelID)
	}
	dirName := p.repoDirName(repoID)
	if dirName == "" || strings.Contains(dirName, "..") || strings.ContainsAny(dirName, `/\`) {
		return fmt.Errorf("非法的模型目录名: %q", modelID)
	}

	p.mu.Lock()
	isActive := strings.EqualFold(p.activeModel, repoID) && p.runner.IsRunning()
	p.mu.Unlock()
	if isActive {
		_ = p.Stop(ctx)
	}

	root := filepath.Clean(p.reposDir())
	target := filepath.Clean(filepath.Join(root, dirName))
	if !strings.HasPrefix(strings.ToLower(target), strings.ToLower(root+string(os.PathSeparator))) {
		return fmt.Errorf("拒绝删除模型目录之外的路径")
	}
	return os.RemoveAll(target)
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// winSiteCustomizePy runs automatically on every Python invocation in this venv:
// 1. Adds NVIDIA pip wheel CUDA DLL directories to Windows DLL search path.
// 2. Polyfills POSIX os.pread using Win32 ReadFile + OVERLAPPED for thread-safe parallel streaming.
const winSiteCustomizePy = `import os
import sys

if sys.platform == "win32":
    _site = os.path.dirname(__file__)
    _bin_dirs = []
    _torch_lib = os.path.join(_site, "torch", "lib")
    if os.path.isdir(_torch_lib):
        _bin_dirs.append(_torch_lib)
        try:
            os.add_dll_directory(_torch_lib)
        except Exception:
            pass
    _nvidia_root = os.path.join(_site, "nvidia")
    if os.path.isdir(_nvidia_root):
        for _pkg in os.listdir(_nvidia_root):
            _b = os.path.join(_nvidia_root, _pkg, "bin")
            if os.path.isdir(_b):
                _bin_dirs.append(_b)
                try:
                    os.add_dll_directory(_b)
                except Exception:
                    pass
    if _bin_dirs:
        os.environ["PATH"] = os.pathsep.join(_bin_dirs) + os.pathsep + os.environ.get("PATH", "")

    if not hasattr(os, "pread"):
        import ctypes
        import msvcrt
        from ctypes import wintypes

        _k32 = ctypes.WinDLL("kernel32", use_last_error=True)

        class _OVERLAPPED(ctypes.Structure):
            _fields_ = [
                ("Internal", ctypes.c_void_p),
                ("InternalHigh", ctypes.c_void_p),
                ("Offset", wintypes.DWORD),
                ("OffsetHigh", wintypes.DWORD),
                ("hEvent", wintypes.HANDLE),
            ]

        _ReadFile = _k32.ReadFile
        _ReadFile.argtypes = [
            wintypes.HANDLE,
            wintypes.LPVOID,
            wintypes.DWORD,
            ctypes.POINTER(wintypes.DWORD),
            ctypes.POINTER(_OVERLAPPED),
        ]
        _ReadFile.restype = wintypes.BOOL

        def _win_pread(fd, n, offset):
            if n <= 0:
                return b""
            if offset < 0:
                raise OSError("Invalid negative offset")
            handle = msvcrt.get_osfhandle(fd)
            buf = ctypes.create_string_buffer(n)
            ov = _OVERLAPPED()
            ov.Offset = offset & 0xFFFFFFFF
            ov.OffsetHigh = (offset >> 32) & 0xFFFFFFFF
            read_bytes = wintypes.DWORD(0)
            ok = _ReadFile(handle, buf, n, ctypes.byref(read_bytes), ctypes.byref(ov))
            if not ok:
                err = ctypes.get_last_error()
                if err == 38:
                    return buf.raw[: read_bytes.value]
                raise ctypes.WinError(err)
            return buf.raw[: read_bytes.value]

        os.pread = _win_pread
`
