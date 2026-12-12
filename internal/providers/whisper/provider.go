package whisper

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

//go:embed server.py
var embeddedServerPy []byte

// Provider manages the native Windows Faster-Whisper worker (CTranslate2 CUDA 12 / CPU)
// exposing OpenAI-compatible POST /v1/audio/transcriptions.
type Provider struct {
	getCfg  func() *config.Config
	catalog *config.Catalog
	runner  *process.Runner
	client  *http.Client
	onLog   func(string)

	mu            sync.Mutex
	managedBySelf bool
}

func New(getCfg func() *config.Config, catalog *config.Catalog, onLog func(string)) *Provider {
	return &Provider{
		getCfg:  getCfg,
		catalog: catalog,
		runner:  process.NewRunner(onLog),
		client:  &http.Client{Timeout: 3 * time.Second},
		onLog:   onLog,
	}
}

func (p *Provider) Meta() providers.ProviderMeta {
	port := 3006
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.Whisper.InternalPort > 0 {
		port = cfg.Providers.Whisper.InternalPort
	}
	return providers.ProviderMeta{
		ID:          "whisper",
		Name:        "Whisper",
		Description: "视频/音频语音转字幕，兼容 OpenAI /v1/audio/transcriptions",
		Resource:    providers.ResourceGPU,
		DefaultPort: port,
	}
}

func (p *Provider) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", p.Meta().DefaultPort)
}

func (p *Provider) engineDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "engines", "whisper")
}

func (p *Provider) cacheDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "models", "whisper")
}

func (p *Provider) venvPythonPath() string {
	return filepath.Join(p.engineDir(), ".venv", "Scripts", "python.exe")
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

func (p *Provider) extraName() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.Whisper.Extra) != "" {
		return strings.TrimSpace(cfg.Providers.Whisper.Extra)
	}
	if p.catalog != nil && p.catalog.Whisper.DefaultExtra != "" {
		return p.catalog.Whisper.DefaultExtra
	}
	return "cuda"
}

func (p *Provider) defaultModel() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.Whisper.Model) != "" {
		return strings.TrimSpace(cfg.Providers.Whisper.Model)
	}
	if p.catalog != nil && p.catalog.Whisper.DefaultModel != "" {
		return p.catalog.Whisper.DefaultModel
	}
	return "large-v3-turbo"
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

func (p *Provider) ensureServerScript() error {
	dir := p.engineDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, "server.py")
	if cur, err := os.ReadFile(dst); err == nil && string(cur) == string(embeddedServerPy) {
		return nil
	}
	return os.WriteFile(dst, embeddedServerPy, 0o644)
}

func (p *Provider) ensureWindowsShim() error {
	sitePkgs := filepath.Join(p.engineDir(), ".venv", "Lib", "site-packages")
	if _, err := os.Stat(sitePkgs); err != nil {
		return nil
	}
	return os.WriteFile(filepath.Join(sitePkgs, "sitecustomize.py"), []byte(winSiteCustomizePy), 0o644)
}

func (p *Provider) sitePackagesDir() string {
	return filepath.Join(p.engineDir(), ".venv", "Lib", "site-packages")
}

func (p *Provider) inspectRuntime() (complete bool, partial bool, missing []string) {
	_, hasScript := os.Stat(filepath.Join(p.engineDir(), "server.py"))
	_, hasVenv := os.Stat(p.venvPythonPath())
	sp := p.sitePackagesDir()
	reqPkgs := []struct {
		dir   string
		label string
	}{
		{"fastapi", "fastapi"},
		{"uvicorn", "uvicorn"},
		{"faster_whisper", "faster-whisper"},
		{"ctranslate2", "ctranslate2"},
		{"av", "av"},
	}
	var missPkgs []string
	for _, pkg := range reqPkgs {
		if _, err := os.Stat(filepath.Join(sp, pkg.dir)); err != nil {
			missPkgs = append(missPkgs, pkg.label)
		}
	}
	_, hasShim := os.Stat(filepath.Join(sp, "sitecustomize.py"))

	if hasScript == nil && hasVenv == nil && len(missPkgs) == 0 && hasShim == nil {
		return true, false, nil
	}
	partial = hasScript == nil || hasVenv == nil
	if p.resolveUV() == "" {
		missing = append(missing, "uv")
	}
	if hasVenv != nil {
		missing = append(missing, fmt.Sprintf("Faster-Whisper 环境 (%s)", p.extraName()))
	}
	if len(missPkgs) > 0 {
		missing = append(missing, "核心依赖 ("+strings.Join(missPkgs, "/")+")")
	}
	if hasShim != nil {
		missing = append(missing, "Windows CUDA 兼容层")
	}
	return false, partial, missing
}

func (p *Provider) verifyRuntimeImports(ctx context.Context) error {
	var lastLine string
	err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: p.venvPythonPath(),
		Args:   []string{"-c", "import fastapi, uvicorn, faster_whisper, ctranslate2, av"},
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

// Reinstall repairs or cleanly reinstalls Faster-Whisper without deleting downloaded Whisper models.
func (p *Provider) Reinstall(ctx context.Context, progress chan<- providers.Progress) error {
	_ = p.Stop(ctx)
	venvDir := filepath.Join(p.engineDir(), ".venv")
	if _, err := os.Stat(p.venvPythonPath()); err == nil {
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		checkErr := process.RunCommandHidden(checkCtx, process.StartOptions{
			Binary: p.venvPythonPath(),
			Args:   []string{"--version"},
			Dir:    p.engineDir(),
		}, nil)
		cancel()
		if checkErr != nil {
			_ = os.RemoveAll(venvDir)
		}
	}
	return p.Install(ctx, progress)
}

func (p *Provider) CheckEnv(ctx context.Context) providers.EnvReport {
	complete, partial, missing := p.inspectRuntime()
	if complete {
		return providers.EnvReport{
			Ready:      true,
			Installed:  true,
			Detail:     fmt.Sprintf("已就绪 · %s (%s)", strings.ToUpper(p.extraName()), p.defaultModel()),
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

// Install deploys the isolated Python 3.12 + faster-whisper + CUDA 12 runtime into <data_dir>/engines/whisper.
func (p *Provider) Install(ctx context.Context, progress chan<- providers.Progress) error {
	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
	engDir := p.engineDir()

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
		report("downloading", 5, "正在下载便携版 uv...")
		if err := process.DownloadFile(ctx, uvURL, uvZip, "", func(stage string, pct float64, msg string) {
			report(stage, 5+pct*0.12, "uv: "+msg)
		}); err != nil {
			return fmt.Errorf("下载 uv 失败: %w", err)
		}
		if err := process.ExtractZip(ctx, uvZip, uvDir, func(stage string, pct float64, msg string) {
			report(stage, 17+pct*0.03, msg)
		}); err != nil {
			return fmt.Errorf("解压 uv 失败: %w", err)
		}
		_ = os.Remove(uvZip)
		uvBin = p.resolveUV()
		if uvBin == "" {
			return fmt.Errorf("解压后未找到 uv.exe")
		}
	}

	report("extracting", 22, "正在写入 Whisper 语音转写服务脚本...")
	if err := p.ensureServerScript(); err != nil {
		return fmt.Errorf("写入 server.py 失败: %w", err)
	}

	uvEnv := p.buildUVEnv(cfg)
	venvDir := filepath.Join(engDir, ".venv")

	if _, err := os.Stat(p.venvPythonPath()); err != nil {
		report("pulling", 28, "正在创建独立 Python 虚拟环境...")
		if err := process.RunCommandHidden(ctx, process.StartOptions{
			Binary: uvBin,
			Args:   []string{"venv", venvDir, "--python", "3.12"},
			Dir:    engDir,
			Env:    uvEnv,
		}, func(line string) {
			report("pulling", 34, line)
		}); err != nil {
			return fmt.Errorf("创建 Python 虚拟环境失败: %w", err)
		}
	}

	extra := p.extraName()
	pkgs := []string{
		"fastapi",
		"uvicorn",
		"python-multipart",
		"faster-whisper",
		"av<17",
	}
	if extra == "cuda" {
		pkgs = append(pkgs,
			"nvidia-cublas-cu12",
			"nvidia-cudnn-cu12",
			"nvidia-cuda-runtime-cu12",
		)
	}

	report("pulling", 42, fmt.Sprintf("正在安装 Faster-Whisper (%s) 依赖包...", extra))
	installArgs := append([]string{"pip", "install", "--python", p.venvPythonPath()}, pkgs...)
	lines := 0
	if err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   installArgs,
		Dir:    engDir,
		Env:    uvEnv,
	}, func(line string) {
		lines++
		pct := min(94.0, 42.0+float64(lines)*0.9)
		report("pulling", pct, line)
	}); err != nil {
		return fmt.Errorf("安装 Whisper 依赖失败: %w", err)
	}

	if err := p.ensureWindowsShim(); err != nil {
		return fmt.Errorf("写入 Windows CUDA 兼容层失败: %w", err)
	}
	report("pulling", 98, "正在校验 Whisper 核心依赖完整性...")
	if err := p.verifyRuntimeImports(ctx); err != nil {
		return fmt.Errorf("安装完整性校验失败（依赖缺失或损坏）: %w", err)
	}

	report("done", 100, fmt.Sprintf("Whisper 引擎安装完成并校验通过 (%s)", strings.ToUpper(extra)))
	return nil
}

func (p *Provider) Start(ctx context.Context) error {
	if p.ping(ctx) {
		return nil
	}
	venvPy := p.venvPythonPath()
	complete, partial, missing := p.inspectRuntime()
	if !complete {
		if partial {
			return fmt.Errorf("Whisper 运行环境未安装完整（缺少：%s），请前往「引擎」页点击「一键修复」或「重装/修复」", strings.Join(missing, "、"))
		}
		return fmt.Errorf("Whisper 引擎尚未安装，请先点击安装")
	}
	if err := p.ensureServerScript(); err != nil {
		return err
	}
	if err := p.ensureWindowsShim(); err != nil {
		return err
	}

	cfg := p.getCfg()
	cacheDir := p.cacheDir()
	hfDir := filepath.Join(cacheDir, "hf")
	if err := os.MkdirAll(hfDir, 0o755); err != nil {
		return err
	}

	portStr := strconv.Itoa(p.Meta().DefaultPort)
	ttlStr := strconv.Itoa(cfg.Providers.Whisper.ModelTTLSeconds)
	env := []string{
		"WHISPER_CACHE_DIR=" + cacheDir,
		"WHISPER_EXTRA=" + p.extraName(),
		"WHISPER_MODEL=" + p.defaultModel(),
		"WHISPER_MODEL_TTL=" + ttlStr,
		"HF_HOME=" + hfDir,
		"PYTHONUNBUFFERED=1",
	}
	if cfg.Node.MirrorPreset == "cn" && p.catalog != nil && p.catalog.ImmichML.HFMirrorCN != "" {
		env = append(env, "HF_ENDPOINT="+p.catalog.ImmichML.HFMirrorCN)
	}

	if err := p.runner.Start(ctx, process.StartOptions{
		Binary: venvPy,
		Args:   []string{"-m", "uvicorn", "server:app", "--host", "127.0.0.1", "--port", portStr, "--log-level", "info"},
		Dir:    p.engineDir(),
		Env:    env,
	}); err != nil {
		return err
	}

	p.mu.Lock()
	p.managedBySelf = true
	p.mu.Unlock()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if p.ping(ctx) {
			return nil
		}
		if !p.runner.IsRunning() {
			detail := p.runner.LastOutput()
			if detail == "" {
				detail = "子进程意外退出，请查看日志"
			}
			return fmt.Errorf("Whisper 启动失败: %s", detail)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("Whisper 在 %s 启动超时", p.baseURL())
}

func (p *Provider) Stop(ctx context.Context) error {
	p.mu.Lock()
	managed := p.managedBySelf
	p.managedBySelf = false
	p.mu.Unlock()
	if !managed {
		return nil
	}
	return p.runner.Stop(ctx)
}

func (p *Provider) ping(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL()+"/ping", nil)
	if err != nil {
		return false
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (p *Provider) Health(ctx context.Context) providers.HealthStatus {
	if !p.ping(ctx) {
		return providers.HealthStatus{Online: false, Error: "Whisper 进程未运行"}
	}
	active := strings.ToUpper(p.extraName())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL()+"/v1/audio/health", nil)
	if err == nil {
		if resp, doErr := p.client.Do(req); doErr == nil {
			defer resp.Body.Close()
			var h struct {
				Device       string   `json:"device"`
				LoadedModels []string `json:"loaded_models"`
			}
			if json.NewDecoder(resp.Body).Decode(&h) == nil {
				if h.Device != "" {
					active = strings.ToUpper(h.Device)
				}
				if len(h.LoadedModels) > 0 {
					active = fmt.Sprintf("%s · %s", active, strings.Join(h.LoadedModels, ", "))
				}
			}
		}
	}
	return providers.HealthStatus{
		Online:      true,
		ActiveModel: active,
		ManagedMode: "managed",
	}
}

func (p *Provider) UnloadVRAM(ctx context.Context) error {
	return p.Stop(ctx)
}

func (p *Provider) Routes() []providers.RouteSpec {
	u, _ := url.Parse(p.baseURL())
	return []providers.RouteSpec{
		{
			ProviderID:  "whisper",
			Prefix:      "/v1/audio/",
			StripPrefix: "",
			Upstream:    u,
			Auth:        providers.AuthBearerToken,
			Resource:    providers.ResourceGPU,
			SupportSSE:  false,
		},
	}
}

// ListModels scans <data_dir>/models/whisper/<model> and returns cached CTranslate2 Whisper models.
func (p *Provider) ListModels(ctx context.Context) ([]providers.ModelInfo, error) {
	root := p.cacheDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []providers.ModelInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		full := filepath.Join(root, name)
		sz := dirSizeBytes(full)
		if name == "hf" {
			if sz > 0 {
				out = append(out, providers.ModelInfo{Name: "hf-cache", SizeBytes: sz})
			}
			continue
		}
		out = append(out, providers.ModelInfo{Name: name, SizeBytes: sz})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (p *Provider) PullModel(ctx context.Context, modelID string, progress chan<- providers.Progress) error {
	return fmt.Errorf("Whisper 模型会在首次调用 /v1/audio/transcriptions 时按需自动下载缓存")
}

func (p *Provider) DeleteModel(ctx context.Context, modelID string) error {
	root := filepath.Clean(p.cacheDir())
	id := strings.TrimSpace(modelID)
	if id == "" || strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("非法的模型缓存名: %q", modelID)
	}
	dirName := id
	if id == "hf-cache" {
		dirName = "hf"
	}
	cleanTarget := filepath.Clean(filepath.Join(root, dirName))
	if !strings.HasPrefix(strings.ToLower(cleanTarget), strings.ToLower(root+string(os.PathSeparator))) {
		return fmt.Errorf("拒绝删除缓存目录之外的路径")
	}
	return os.RemoveAll(cleanTarget)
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

const winSiteCustomizePy = `import os
import sys

if sys.platform == "win32":
    _site = os.path.dirname(__file__)
    _nvidia_root = os.path.join(_site, "nvidia")
    if os.path.isdir(_nvidia_root):
        _bin_dirs = []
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
`
