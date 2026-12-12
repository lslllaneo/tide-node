package vision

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

// Provider manages the native Windows ONNX Vision worker (WD-Tagger v3, AnimeFace + CCIP, SigLIP 2)
// via portable uv + isolated Python venv + ONNX Runtime CUDA 12 / DirectML / CPU.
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
	port := 3005
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.Vision.InternalPort > 0 {
		port = cfg.Providers.Vision.InternalPort
	}
	return providers.ProviderMeta{
		ID:          "vision",
		Name:        "Vision",
		Description: "动漫角色与人脸聚类、照片整图物体分类 (ONNX)",
		Resource:    providers.ResourceGPU,
		DefaultPort: port,
	}
}

func (p *Provider) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", p.Meta().DefaultPort)
}

func (p *Provider) engineDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "engines", "vision")
}

func (p *Provider) cacheDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "models", "vision")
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
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.Vision.Extra) != "" {
		return strings.TrimSpace(cfg.Providers.Vision.Extra)
	}
	if p.catalog != nil && p.catalog.Vision.DefaultExtra != "" {
		return p.catalog.Vision.DefaultExtra
	}
	return "cuda"
}

func (p *Provider) taggerModel() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.Vision.TaggerModel) != "" {
		return strings.TrimSpace(cfg.Providers.Vision.TaggerModel)
	}
	if p.catalog != nil && p.catalog.Vision.DefaultTaggerModel != "" {
		return p.catalog.Vision.DefaultTaggerModel
	}
	return "SmilingWolf/wd-swinv2-tagger-v3"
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
		{"onnxruntime", "onnxruntime"},
		{"PIL", "pillow"},
		{"numpy", "numpy"},
		{"huggingface_hub", "huggingface_hub"},
		{"tokenizers", "tokenizers"},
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
		missing = append(missing, fmt.Sprintf("ONNX Python 环境 (%s)", p.extraName()))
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
		Args:   []string{"-c", "import fastapi, uvicorn, onnxruntime, PIL, numpy, huggingface_hub, tokenizers"},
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

// Reinstall repairs or cleanly reinstalls Vision without deleting cached ONNX models.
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
			Detail:     fmt.Sprintf("已就绪 · %s", strings.ToUpper(p.extraName())),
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

// Install sets up the isolated native Python + ONNX Runtime (CUDA 12 / DirectML / CPU) environment in <data_dir>/engines/vision.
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

	// Step 1: Ensure portable uv.exe (shared with immich_ml)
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

	// Step 2: Materialize embedded server.py
	report("extracting", 22, "正在写入 Vision 推理服务脚本...")
	if err := p.ensureServerScript(); err != nil {
		return fmt.Errorf("写入 server.py 失败: %w", err)
	}

	uvEnv := p.buildUVEnv(cfg)
	venvDir := filepath.Join(engDir, ".venv")

	// Step 3: Create isolated Python venv (Python 3.12/3.13)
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

	// Step 4: Install lightweight pure-ONNX + FastAPI dependencies
	extra := p.extraName()
	pkgs := []string{
		"fastapi",
		"uvicorn",
		"python-multipart",
		"pillow",
		"numpy",
		"huggingface-hub",
		"tokenizers",
	}
	switch extra {
	case "cuda":
		pkgs = append(pkgs,
			"onnxruntime-gpu>=1.20.0,<1.24.0",
			"nvidia-cublas-cu12",
			"nvidia-cudnn-cu12",
			"nvidia-cuda-runtime-cu12",
			"nvidia-cufft-cu12",
			"nvidia-curand-cu12",
			"nvidia-cusolver-cu12",
			"nvidia-cusparse-cu12",
			"nvidia-nvjitlink-cu12",
		)
	case "directml":
		pkgs = append(pkgs, "onnxruntime-directml")
	default:
		pkgs = append(pkgs, "onnxruntime")
	}

	report("pulling", 42, fmt.Sprintf("正在安装 Vision ONNX (%s) 依赖包...", extra))
	installArgs := append([]string{"pip", "install", "--python", p.venvPythonPath()}, pkgs...)
	lines := 0
	if err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   installArgs,
		Dir:    engDir,
		Env:    uvEnv,
	}, func(line string) {
		lines++
		pct := min(94.0, 42.0+float64(lines)*0.8)
		report("pulling", pct, line)
	}); err != nil {
		return fmt.Errorf("安装 Vision 依赖失败: %w", err)
	}

	if err := p.ensureWindowsShim(); err != nil {
		return fmt.Errorf("写入 Windows CUDA 兼容层失败: %w", err)
	}
	report("pulling", 98, "正在校验 Vision 核心依赖完整性...")
	if err := p.verifyRuntimeImports(ctx); err != nil {
		return fmt.Errorf("安装完整性校验失败（依赖缺失或损坏）: %w", err)
	}

	report("done", 100, fmt.Sprintf("Vision 引擎安装完成并校验通过 (%s)", strings.ToUpper(extra)))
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
			return fmt.Errorf("Vision 运行环境未安装完整（缺少：%s），请前往「引擎」页点击「一键修复」或「重装/修复」", strings.Join(missing, "、"))
		}
		return fmt.Errorf("Vision 引擎尚未安装，请先点击安装")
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
	ttlStr := strconv.Itoa(cfg.Providers.Vision.ModelTTLSeconds)
	env := []string{
		"VISION_CACHE_DIR=" + cacheDir,
		"VISION_EXTRA=" + p.extraName(),
		"VISION_MODEL_TTL=" + ttlStr,
		"VISION_TAGGER_MODEL=" + p.taggerModel(),
		"HF_HOME=" + hfDir,
		"PYTHONUNBUFFERED=1",
	}
	if p.catalog != nil {
		if p.catalog.Vision.AnimeFaceRepo != "" {
			env = append(env, "VISION_ANIME_FACE_REPO="+p.catalog.Vision.AnimeFaceRepo)
		}
		if p.catalog.Vision.AnimeFaceFile != "" {
			env = append(env, "VISION_ANIME_FACE_FILE="+p.catalog.Vision.AnimeFaceFile)
		}
		if p.catalog.Vision.CCIPRepo != "" {
			env = append(env, "VISION_CCIP_REPO="+p.catalog.Vision.CCIPRepo)
		}
		if p.catalog.Vision.CCIPFile != "" {
			env = append(env, "VISION_CCIP_FILE="+p.catalog.Vision.CCIPFile)
		}
		if p.catalog.Vision.SigLIPRepo != "" {
			env = append(env, "VISION_SIGLIP_REPO="+p.catalog.Vision.SigLIPRepo)
		}
		if cfg.Node.MirrorPreset == "cn" && p.catalog.ImmichML.HFMirrorCN != "" {
			env = append(env, "HF_ENDPOINT="+p.catalog.ImmichML.HFMirrorCN)
		}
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
			return fmt.Errorf("Vision 启动失败: %s", detail)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("Vision 在 %s 启动超时", p.baseURL())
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
		return providers.HealthStatus{Online: false, Error: "Vision 进程未运行"}
	}
	active := strings.ToUpper(p.extraName())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL()+"/v1/vision/health", nil)
	if err == nil {
		if resp, doErr := p.client.Do(req); doErr == nil {
			defer resp.Body.Close()
			var h struct {
				LoadedModels []string `json:"loaded_models"`
			}
			if json.NewDecoder(resp.Body).Decode(&h) == nil && len(h.LoadedModels) > 0 {
				active = fmt.Sprintf("%s · %s", active, strings.Join(h.LoadedModels, ", "))
			}
		}
	}
	return providers.HealthStatus{
		Online:      true,
		ActiveModel: active,
		ManagedMode: "managed",
	}
}

// UnloadVRAM stops the Vision worker via Job Object so ONNX CUDA VRAM drops to 0 MB immediately.
func (p *Provider) UnloadVRAM(ctx context.Context) error {
	return p.Stop(ctx)
}

func (p *Provider) Routes() []providers.RouteSpec {
	u, _ := url.Parse(p.baseURL())
	return []providers.RouteSpec{
		{
			ProviderID:  "vision",
			Prefix:      "/v1/vision/",
			StripPrefix: "",
			Upstream:    u,
			Auth:        providers.AuthBearerToken,
			Resource:    providers.ResourceGPU,
			SupportSSE:  false,
		},
	}
}

// ListModels scans <data_dir>/models/vision/<task>/<model> and returns cached ONNX model weights.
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
	for _, taskEntry := range entries {
		if !taskEntry.IsDir() {
			continue
		}
		taskName := taskEntry.Name()
		taskPath := filepath.Join(root, taskName)
		if taskName == "hf" {
			if sz := dirSizeBytes(taskPath); sz > 0 {
				out = append(out, providers.ModelInfo{Name: "hf-cache", SizeBytes: sz})
			}
			continue
		}
		subEntries, err := os.ReadDir(taskPath)
		if err != nil {
			continue
		}
		for _, sub := range subEntries {
			if !sub.IsDir() {
				continue
			}
			out = append(out, providers.ModelInfo{
				Name:      taskName + "/" + sub.Name(),
				SizeBytes: dirSizeBytes(filepath.Join(taskPath, sub.Name())),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (p *Provider) PullModel(ctx context.Context, modelID string, progress chan<- providers.Progress) error {
	return fmt.Errorf("Vision 模型会在首次调用 /v1/vision/analyze 时按需自动下载缓存")
}

// DeleteModel deletes a single cached Vision ONNX model directory safely.
func (p *Provider) DeleteModel(ctx context.Context, modelID string) error {
	root := filepath.Clean(p.cacheDir())
	id := strings.TrimSpace(modelID)
	if id == "" || strings.Contains(id, "..") || strings.Contains(id, `\`) {
		return fmt.Errorf("非法的缓存路径: %q", modelID)
	}
	var target string
	if id == "hf-cache" {
		target = filepath.Join(root, "hf")
	} else {
		parts := strings.Split(id, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("非法的缓存路径: %q", modelID)
		}
		target = filepath.Join(root, parts[0], parts[1])
	}
	cleanTarget := filepath.Clean(target)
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
