package immich

import (
	"context"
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

// Provider manages Immich Machine Learning natively on Windows using portable `uv` + Python + ONNX Runtime GPU,
// with zero Docker Desktop and zero WSL2 dependency.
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
	port := 3003
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.ImmichML.InternalPort > 0 {
		port = cfg.Providers.ImmichML.InternalPort
	}
	return providers.ProviderMeta{
		ID:          "immich_ml",
		Name:        "Immich ML",
		Description: "相册人脸识别与 CLIP 图像检索加速",
		Resource:    providers.ResourceGPU,
		DefaultPort: port,
	}
}

func (p *Provider) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", p.Meta().DefaultPort)
}

func (p *Provider) sourceDir() string {
	cfg := p.getCfg()
	if cfg.Providers.ImmichML.SourceDir != "" {
		return cfg.Providers.ImmichML.SourceDir
	}
	return filepath.Join(cfg.Node.DataDir, "engines", "immich-ml")
}

func (p *Provider) venvPythonPath() string {
	return filepath.Join(p.sourceDir(), ".venv", "Scripts", "python.exe")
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
	cfg := p.getCfg()
	if cfg != nil && strings.TrimSpace(cfg.Providers.ImmichML.Extra) != "" {
		return strings.TrimSpace(cfg.Providers.ImmichML.Extra)
	}
	if p.catalog != nil && p.catalog.ImmichML.DefaultExtra != "" {
		return p.catalog.ImmichML.DefaultExtra
	}
	return "cuda"
}

func (p *Provider) targetVersion() string {
	if cfg := p.getCfg(); cfg != nil && strings.TrimSpace(cfg.Providers.ImmichML.Version) != "" {
		return strings.TrimSpace(cfg.Providers.ImmichML.Version)
	}
	return "main"
}

func (p *Provider) versionFilePath() string {
	return filepath.Join(p.sourceDir(), ".tide_version")
}

// CurrentVersion satisfies providers.VersionedProvider.
func (p *Provider) CurrentVersion(_ context.Context) string {
	if data, err := os.ReadFile(p.versionFilePath()); err == nil {
		if v := strings.TrimSpace(string(data)); v != "" {
			return v
		}
	}
	if _, err := os.Stat(filepath.Join(p.sourceDir(), "pyproject.toml")); err == nil {
		return p.targetVersion()
	}
	return ""
}

// LatestVersion queries GitHub Releases API for the newest official Immich release tag.
func (p *Provider) LatestVersion(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.github.com/repos/immich-app/immich/releases/latest", nil)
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
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return "", err
	}
	if rel.TagName == "" {
		return "", fmt.Errorf("empty release tag")
	}
	return rel.TagName, nil
}

func (p *Provider) ensureWindowsShims() error {
	sp := filepath.Join(p.sourceDir(), ".venv", "Lib", "site-packages")
	if _, err := os.Stat(sp); err != nil {
		return fmt.Errorf("虚拟环境 site-packages 不存在: %w", err)
	}
	if err := os.WriteFile(filepath.Join(sp, "fcntl.py"), []byte(winFcntlShimPy), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sp, "sitecustomize.py"), []byte(winSiteCustomizePy), 0o644)
}

func (p *Provider) ensureCUDARuntimeWheels(ctx context.Context, uvBin string, uvEnv []string, report func(string, float64, string)) error {
	if !strings.EqualFold(p.extraName(), "cuda") {
		return nil
	}
	venvPy := p.venvPythonPath()
	report("pulling", 86, "正在安装 NVIDIA CUDA 12 / cuDNN 9 运行时组件（免手动装 CUDA Toolkit）...")
	args := []string{
		"pip", "install", "--python", venvPy,
		"nvidia-cublas-cu12",
		"nvidia-cudnn-cu12",
		"nvidia-cuda-runtime-cu12",
		"nvidia-cufft-cu12",
		"nvidia-curand-cu12",
		"nvidia-cusolver-cu12",
		"nvidia-cusparse-cu12",
	}
	return process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   args,
		Dir:    p.sourceDir(),
		Env:    uvEnv,
	}, func(line string) {
		report("pulling", 92, line)
	})
}

func (p *Provider) sourceZipURLForVersion(preset, version string) string {
	ver := strings.TrimSpace(version)
	if ver == "" || strings.EqualFold(ver, "main") || strings.EqualFold(ver, "latest") {
		if p.catalog != nil {
			if u := p.catalog.ImmichML.SourceZipURL[preset]; u != "" {
				return u
			}
			if u := p.catalog.ImmichML.SourceZipURL["default"]; u != "" {
				return u
			}
		}
		return "https://github.com/immich-app/immich/archive/refs/heads/main.zip"
	}
	// Release tag e.g. v2.2.3 -> refs/tags/v2.2.3.zip (aligned with Synology Immich server version!)
	if !strings.HasPrefix(ver, "v") {
		ver = "v" + ver
	}
	base := fmt.Sprintf("https://github.com/immich-app/immich/archive/refs/tags/%s.zip", ver)
	if preset == "cn" {
		return "https://gh-proxy.com/" + base
	}
	return base
}

func (p *Provider) sitePackagesDir() string {
	return filepath.Join(p.sourceDir(), ".venv", "Lib", "site-packages")
}

// inspectRuntime verifies Immich ML's source, venv, core runtime packages, and Windows shims.
func (p *Provider) inspectRuntime() (complete bool, partial bool, missing []string) {
	srcDir := p.sourceDir()
	_, hasPyproject := os.Stat(filepath.Join(srcDir, "pyproject.toml"))
	_, hasPkgDir := os.Stat(filepath.Join(srcDir, "immich_ml"))
	_, hasVenv := os.Stat(p.venvPythonPath())

	sp := p.sitePackagesDir()
	_, hasUvicorn := os.Stat(filepath.Join(sp, "uvicorn"))
	_, hasORT := os.Stat(filepath.Join(sp, "onnxruntime"))
	_, hasShim := os.Stat(filepath.Join(sp, "sitecustomize.py"))
	_, hasFcntl := os.Stat(filepath.Join(sp, "fcntl.py"))

	if hasPyproject == nil && hasPkgDir == nil && hasVenv == nil &&
		hasUvicorn == nil && hasORT == nil && hasShim == nil && hasFcntl == nil {
		return true, false, nil
	}

	partial = hasPyproject == nil || hasVenv == nil || hasPkgDir == nil
	if p.resolveUV() == "" {
		missing = append(missing, "uv")
	}
	if hasPyproject != nil || hasPkgDir != nil {
		missing = append(missing, "Immich ML 源码")
	}
	if hasVenv != nil {
		missing = append(missing, fmt.Sprintf("Python (%s)", p.extraName()))
	}
	var missPkgs []string
	if hasUvicorn != nil {
		missPkgs = append(missPkgs, "uvicorn")
	}
	if hasORT != nil {
		missPkgs = append(missPkgs, "onnxruntime")
	}
	if len(missPkgs) > 0 {
		missing = append(missing, "核心依赖 ("+strings.Join(missPkgs, "/")+")")
	}
	if hasShim != nil || hasFcntl != nil {
		missing = append(missing, "Windows 兼容层")
	}
	return false, partial, missing
}

func (p *Provider) verifyRuntimeImports(ctx context.Context) error {
	var lastLine string
	err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: p.venvPythonPath(),
		Args:   []string{"-c", "import uvicorn, onnxruntime, immich_ml"},
		Dir:    p.sourceDir(),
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

// Reinstall repairs or cleanly reinstalls Immich ML while preserving cached models under models/immich-ml.
func (p *Provider) Reinstall(ctx context.Context, progress chan<- providers.Progress) error {
	_ = p.Stop(ctx)
	venvDir := filepath.Join(p.sourceDir(), ".venv")
	if _, err := os.Stat(p.venvPythonPath()); err == nil {
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		checkErr := process.RunCommandHidden(checkCtx, process.StartOptions{
			Binary: p.venvPythonPath(),
			Args:   []string{"--version"},
			Dir:    p.sourceDir(),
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

// Install performs a zero-CLI, fully isolated native Windows setup in <data_dir>:
// 1. Download portable uv.exe if absent
// 2. Download Immich archive & extract only machine-learning/
// 3. Create isolated Python venv & sync CUDA/DirectML dependencies via uv
func (p *Provider) Install(ctx context.Context, progress chan<- providers.Progress) error {
	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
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

	// Step 1: Ensure portable uv.exe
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
		report("downloading", 5, "正在下载便携版 uv 包管理器...")
		if err := process.DownloadFile(ctx, uvURL, uvZip, "", func(stage string, pct float64, msg string) {
			report(stage, 5+pct*0.12, "uv: "+msg)
		}); err != nil {
			return fmt.Errorf("下载便携版 uv 失败: %w", err)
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

	// Step 2: Ensure Immich machine-learning source code (supports Release Tag pinning e.g. v2.2.3)
	pyproject := filepath.Join(srcDir, "pyproject.toml")
	if _, err := os.Stat(pyproject); err != nil {
		ver := p.targetVersion()
		srcURL := p.sourceZipURLForVersion(preset, ver)
		srcZip := filepath.Join(cfg.Node.DataDir, "downloads", "immich-source.zip")
		report("downloading", 22, fmt.Sprintf("正在下载 Immich ML (%s) 源码...", ver))
		if err := process.DownloadFile(ctx, srcURL, srcZip, "", func(stage string, pct float64, msg string) {
			report(stage, 22+pct*0.25, "Immich ML 源码: "+msg)
		}); err != nil {
			return fmt.Errorf("下载 Immich ML (%s) 源码失败: %w", ver, err)
		}
		report("extracting", 48, "正在仅解压 machine-learning 子目录至数据盘...")
		if err := process.ExtractZipSubdir(ctx, srcZip, "machine-learning", srcDir, func(stage string, pct float64, msg string) {
			report(stage, 48+pct*0.10, msg)
		}); err != nil {
			return fmt.Errorf("解压 Immich ML 源码失败: %w", err)
		}
		_ = os.Remove(srcZip)
		_ = os.WriteFile(p.versionFilePath(), []byte(ver+"\n"), 0o644)
	}

	// Step 3: Sync isolated Python venv & GPU dependencies on data_dir (keep C:\ clean).
	// `uv sync` automatically respects Immich's .python-version and creates .venv in one step.
	uvEnv := p.buildUVEnv(cfg)
	extra := p.extraName()

	syncArgs := []string{"sync", "--no-dev"}
	if extra != "" && extra != "cpu" {
		syncArgs = append(syncArgs, "--extra", extra)
	}
	report("pulling", 62, fmt.Sprintf("正在同步 Immich ML (%s) 独立 Python 环境与依赖（首次约 1–3 分钟）...", extra))
	lines := 0
	if err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   syncArgs,
		Dir:    srcDir,
		Env:    uvEnv,
	}, func(line string) {
		lines++
		pct := min(98.0, 62.0+float64(lines)*0.5)
		report("pulling", pct, line)
	}); err != nil {
		return fmt.Errorf("uv sync --extra %s 失败: %w", extra, err)
	}

	if err := p.ensureCUDARuntimeWheels(ctx, uvBin, uvEnv, report); err != nil {
		return fmt.Errorf("安装 CUDA 运行时组件失败: %w", err)
	}
	if err := p.ensureWindowsShims(); err != nil {
		return fmt.Errorf("写入 Windows 兼容层失败: %w", err)
	}
	report("pulling", 98, "正在校验 Immich ML 核心依赖完整性...")
	if err := p.verifyRuntimeImports(ctx); err != nil {
		return fmt.Errorf("安装完整性校验失败（依赖缺失或损坏）: %w", err)
	}

	report("done", 100, "Immich ML 纯 Windows 原生环境安装完成并校验通过！")
	return nil
}

func (p *Provider) buildUVEnv(cfg *config.Config) []string {
	env := []string{
		"UV_PYTHON_INSTALL_DIR=" + filepath.Join(cfg.Node.DataDir, "bin", "python"),
		"UV_CACHE_DIR=" + filepath.Join(cfg.Node.DataDir, "cache", "uv"),
		"UV_LINK_MODE=copy",
	}
	if cfg.Node.MirrorPreset == "cn" && p.catalog != nil && p.catalog.ImmichML.PyPIMirrorCN != "" {
		env = append(env, "UV_DEFAULT_INDEX="+p.catalog.ImmichML.PyPIMirrorCN)
	}
	return env
}

func (p *Provider) Start(ctx context.Context) error {
	if p.ping(ctx) {
		return nil
	}
	venvPy := p.venvPythonPath()
	complete, partial, missing := p.inspectRuntime()
	if !complete {
		if partial {
			return fmt.Errorf("Immich ML 运行环境未安装完整（缺少：%s），请前往「引擎」页点击「一键修复」或「重装/修复」", strings.Join(missing, "、"))
		}
		return fmt.Errorf("Immich ML 原生虚拟环境尚未安装，请先点击“一键安装”")
	}

	cfg := p.getCfg()
	cacheDir := filepath.Join(cfg.Node.DataDir, "models", "immich-ml")
	hfDir := filepath.Join(cacheDir, "hf")
	if err := os.MkdirAll(hfDir, 0o755); err != nil {
		return err
	}

	portStr := strconv.Itoa(cfg.Providers.ImmichML.InternalPort)
	ttlStr := strconv.Itoa(cfg.Providers.ImmichML.ModelTTLSeconds)
	env := []string{
		"HOST=127.0.0.1",
		"MACHINE_LEARNING_HOST=127.0.0.1",
		"PORT=" + portStr,
		"MACHINE_LEARNING_PORT=" + portStr,
		"MACHINE_LEARNING_WORKERS=1",
		"MACHINE_LEARNING_MODEL_TTL=" + ttlStr,
		"MACHINE_LEARNING_CACHE_FOLDER=" + cacheDir,
		"TRANSFORMERS_CACHE=" + cacheDir,
		"HF_HOME=" + hfDir,
		"PYTHONUNBUFFERED=1",
	}
	if cfg.Node.MirrorPreset == "cn" && p.catalog != nil && p.catalog.ImmichML.HFMirrorCN != "" {
		env = append(env, "HF_ENDPOINT="+p.catalog.ImmichML.HFMirrorCN)
	}

	// Ensure Windows compatibility shims (fcntl.py + sitecustomize.py) exist inside .venv/Lib/site-packages
	// so BOTH the uvicorn server AND child subprocesses (like immich_ml.sessions.prepare) work natively on Windows.
	if err := p.ensureWindowsShims(); err != nil {
		return fmt.Errorf("写入 Windows 兼容层失败: %w", err)
	}

	if err := p.runner.Start(ctx, process.StartOptions{
		Binary: venvPy,
		Args:   []string{"-m", "uvicorn", "immich_ml.main:app", "--host", "127.0.0.1", "--port", portStr, "--log-level", "info"},
		Dir:    p.sourceDir(),
		Env:    env,
	}); err != nil {
		return err
	}

	p.mu.Lock()
	p.managedBySelf = true
	p.mu.Unlock()

	// Wait up to 25 seconds for FastAPI/ONNX startup; fail fast if child process exits early.
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if p.ping(ctx) {
			return nil
		}
		if !p.runner.IsRunning() {
			detail := p.runner.LastOutput()
			if detail == "" {
				detail = "子进程意外退出，请查看实时日志"
			}
			return fmt.Errorf("Immich ML 启动失败: %s", detail)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("Immich ML 启动超时（127.0.0.1:%s 无响应，最后输出：%s）", portStr, p.runner.LastOutput())
}

func (p *Provider) Stop(ctx context.Context) error {
	p.mu.Lock()
	managed := p.managedBySelf
	p.managedBySelf = false
	p.mu.Unlock()
	if managed || p.runner.IsRunning() {
		return p.runner.Stop(ctx)
	}
	return nil
}

func (p *Provider) ping(ctx context.Context) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/ping", nil)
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
		return providers.HealthStatus{Online: false, Error: "Immich ML 原生进程未运行"}
	}
	return providers.HealthStatus{
		Online:      true,
		ActiveModel: fmt.Sprintf("Native %s (CLIP / InsightFace, TTL 自动释放)", strings.ToUpper(p.extraName())),
		Version:     p.CurrentVersion(ctx),
		ManagedMode: "managed",
	}
}

// Upgrade switches/upgrades Immich ML to targetVersion (e.g. "v2.2.3" or "main") while preserving
// all downloaded CLIP/InsightFace model weights under <data_dir>\models\immich-ml.
// If the requested release tag matches the currently installed version, it skips re-downloading.
func (p *Provider) Upgrade(ctx context.Context, targetVersion string, progress chan<- providers.Progress) error {
	ver := strings.TrimSpace(targetVersion)
	if ver == "" {
		ver = p.targetVersion()
	}
	if strings.EqualFold(ver, "latest") {
		if latest, err := p.LatestVersion(ctx); err == nil && latest != "" {
			ver = latest
		}
	}
	cur := p.CurrentVersion(ctx)
	if cur != "" && strings.EqualFold(strings.TrimPrefix(cur, "v"), strings.TrimPrefix(ver, "v")) {
		return fmt.Errorf("ALREADY_UP_TO_DATE:%s", cur)
	}

	wasRunning := p.ping(ctx)
	_ = p.Stop(ctx)
	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
	srcDir := p.sourceDir()
	srcZip := filepath.Join(cfg.Node.DataDir, "downloads", "immich-upgrade.zip")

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

	srcURL := p.sourceZipURLForVersion(preset, ver)
	report("downloading", 10, fmt.Sprintf("正在下载 Immich ML %s（模型缓存目录保留不重下）...", ver))
	if err := process.DownloadFile(ctx, srcURL, srcZip, "", func(stage string, pct float64, msg string) {
		report(stage, 10+pct*0.35, "Immich ML: "+msg)
	}); err != nil {
		return fmt.Errorf("下载 Immich ML %s 失败: %w", ver, err)
	}

	// Replace source files cleanly while keeping .venv in place for fast incremental uv sync.
	_ = os.RemoveAll(filepath.Join(srcDir, "immich_ml"))
	_ = os.Remove(filepath.Join(srcDir, "pyproject.toml"))
	_ = os.Remove(filepath.Join(srcDir, "uv.lock"))

	report("extracting", 50, fmt.Sprintf("正在解压 Immich ML %s 源码...", ver))
	if err := process.ExtractZipSubdir(ctx, srcZip, "machine-learning", srcDir, func(stage string, pct float64, msg string) {
		report(stage, 50+pct*0.15, msg)
	}); err != nil {
		return fmt.Errorf("解压 Immich ML %s 失败: %w", ver, err)
	}
	_ = os.Remove(srcZip)
	_ = os.WriteFile(p.versionFilePath(), []byte(ver+"\n"), 0o644)

	uvBin := p.resolveUV()
	if uvBin == "" {
		return p.Install(ctx, progress)
	}
	extra := p.extraName()
	syncArgs := []string{"sync", "--no-dev"}
	if extra != "" && extra != "cpu" {
		syncArgs = append(syncArgs, "--extra", extra)
	}
	report("pulling", 68, fmt.Sprintf("正在增量同步 Immich ML %s (%s) 依赖...", ver, extra))
	lines := 0
	if err := process.RunCommandHidden(ctx, process.StartOptions{
		Binary: uvBin,
		Args:   syncArgs,
		Dir:    srcDir,
		Env:    p.buildUVEnv(cfg),
	}, func(line string) {
		lines++
		report("pulling", min(98.0, 68.0+float64(lines)*0.6), line)
	}); err != nil {
		return fmt.Errorf("增量同步依赖失败: %w", err)
	}

	if err := p.ensureCUDARuntimeWheels(ctx, uvBin, p.buildUVEnv(cfg), report); err != nil {
		return fmt.Errorf("更新 CUDA 运行时组件失败: %w", err)
	}
	if err := p.ensureWindowsShims(); err != nil {
		return fmt.Errorf("更新 Windows 兼容层失败: %w", err)
	}
	report("pulling", 98, "正在校验 Immich ML 核心依赖完整性...")
	if err := p.verifyRuntimeImports(ctx); err != nil {
		return fmt.Errorf("升级后依赖校验失败: %w", err)
	}

	report("done", 100, fmt.Sprintf("Immich ML 已切换至 %s", ver))
	if wasRunning {
		return p.Start(ctx)
	}
	return nil
}

// UnloadVRAM terminates the native Python process via Windows Job Object so GPU VRAM & RAM drop to 0 MB immediately.
func (p *Provider) UnloadVRAM(ctx context.Context) error {
	return p.Stop(ctx)
}

func (p *Provider) cacheDir() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "models", "immich-ml")
}

// ListModels scans <data_dir>/models/immich-ml and returns cached CLIP / InsightFace / OCR model weights.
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
				out = append(out, providers.ModelInfo{
					Name:      "hf-cache",
					SizeBytes: sz,
				})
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
			sz := dirSizeBytes(filepath.Join(taskPath, sub.Name()))
			out = append(out, providers.ModelInfo{
				Name:      taskName + "/" + sub.Name(),
				SizeBytes: sz,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PullModel explains that Immich ML downloads model weights automatically on first /predict request.
func (p *Provider) PullModel(ctx context.Context, modelID string, progress chan<- providers.Progress) error {
	return fmt.Errorf("Immich ML 模型会在首次调用 /predict 时按需自动下载缓存")
}

// DeleteModel deletes a single cached Immich ML model directory (e.g. "clip/ViT-B-32__openai" or "hf-cache").
func (p *Provider) DeleteModel(ctx context.Context, modelID string) error {
	root := filepath.Clean(p.cacheDir())
	id := strings.TrimSpace(modelID)
	if id == "" || strings.Contains(id, "..") || strings.Contains(id, `\`) {
		return fmt.Errorf("非法的模型缓存名: %q", modelID)
	}

	var target string
	if id == "hf-cache" {
		target = filepath.Join(root, "hf")
	} else {
		parts := strings.Split(id, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return fmt.Errorf("非法的模型缓存路径: %q", modelID)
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

func (p *Provider) Routes() []providers.RouteSpec {
	u, _ := url.Parse(p.baseURL())
	return []providers.RouteSpec{
		{
			ProviderID:  "immich_ml",
			Prefix:      "/immich/",
			StripPrefix: "/immich",
			Upstream:    u,
			Auth:        providers.AuthPathKey,
			Resource:    providers.ResourceGPU,
			SupportSSE:  false,
		},
	}
}

const winFcntlShimPy = `import msvcrt

LOCK_SH = 1
LOCK_EX = 2
LOCK_NB = 4
LOCK_UN = 8


def flock(fd, operation):
    fileno = fd.fileno() if hasattr(fd, "fileno") else int(fd)
    try:
        if operation & LOCK_UN:
            msvcrt.locking(fileno, msvcrt.LK_UNLCK, 1)
        elif operation & LOCK_NB:
            msvcrt.locking(fileno, msvcrt.LK_NBLCK, 1)
        else:
            msvcrt.locking(fileno, msvcrt.LK_LOCK, 1)
    except OSError:
        pass


def fcntl(fd, cmd, arg=0):
    return 0


def ioctl(fd, request, arg=0, mutate_flag=True):
    return 0
`

const winSiteCustomizePy = `import ctypes
import glob
import os
import sys
import types

if sys.platform == "win32":
    # 1. Patch Linux-only ctypes.CDLL(None) used by immich_ml/allocator.py on Windows.
    _orig_cdll = ctypes.CDLL

    class _WinNullCDLL:
        pass

    def _patched_cdll(name, *args, **kwargs):
        if name is None:
            return _WinNullCDLL()
        return _orig_cdll(name, *args, **kwargs)

    ctypes.CDLL = _patched_cdll

    # 2. Stub Linux-only gunicorn & uvicorn.workers imported by immich_ml/config.py.
    for _mod in ("gunicorn", "gunicorn.arbiter", "gunicorn.workers", "gunicorn.workers.base", "uvicorn.workers"):
        if _mod not in sys.modules:
            sys.modules[_mod] = types.ModuleType(_mod)

    class _DummyArbiter:
        WORKER_BOOT_ERROR = 3

    class _DummyWorker:
        pass

    sys.modules["gunicorn.arbiter"].Arbiter = _DummyArbiter
    sys.modules["gunicorn.workers.base"].Worker = _DummyWorker
    sys.modules["uvicorn.workers"].UvicornWorker = _DummyWorker

    # 3. Expose pip-installed NVIDIA CUDA / cuDNN DLLs inside .venv for onnxruntime-gpu.
    _venv_sp = os.path.join(sys.prefix, "Lib", "site-packages")
    for _dll_dir in glob.glob(os.path.join(_venv_sp, "nvidia", "*", "bin")):
        if os.path.isdir(_dll_dir):
            os.environ["PATH"] = _dll_dir + os.pathsep + os.environ.get("PATH", "")
            if hasattr(os, "add_dll_directory"):
                try:
                    os.add_dll_directory(_dll_dir)
                except OSError:
                    pass
`
