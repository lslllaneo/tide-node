package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
	"tide-node/internal/runtime/process"
)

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
		client:  &http.Client{Timeout: 10 * time.Second},
		onLog:   onLog,
	}
}

func (p *Provider) Meta() providers.ProviderMeta {
	port := 11434
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.Ollama.InternalPort > 0 {
		port = cfg.Providers.Ollama.InternalPort
	}
	return providers.ProviderMeta{
		ID:          "ollama",
		Name:        "Ollama",
		Description: "本地大模型推理，提供 OpenAI 兼容 /v1/* 接口",
		Resource:    providers.ResourceGPU,
		DefaultPort: port,
	}
}

func (p *Provider) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", p.Meta().DefaultPort)
}

func (p *Provider) portableExePath() string {
	cfg := p.getCfg()
	return filepath.Join(cfg.Node.DataDir, "bin", "ollama", "ollama.exe")
}

func (p *Provider) resolveBinary() string {
	cfg := p.getCfg()
	if cfg.Providers.Ollama.BinaryPath != "" {
		if _, err := os.Stat(cfg.Providers.Ollama.BinaryPath); err == nil {
			return cfg.Providers.Ollama.BinaryPath
		}
	}
	portable := p.portableExePath()
	if _, err := os.Stat(portable); err == nil {
		return portable
	}
	if found, err := exec.LookPath("ollama.exe"); err == nil {
		return found
	}
	if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
		candidate := filepath.Join(localApp, "Programs", "Ollama", "ollama.exe")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func (p *Provider) hasMLXRuntime(binPath string) bool {
	if binPath == "" {
		return false
	}
	baseLib := filepath.Join(filepath.Dir(binPath), "lib", "ollama")
	entries, err := os.ReadDir(baseLib)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "mlx") {
			return true
		}
	}
	return false
}

func (p *Provider) mlxZipURL(preset string) string {
	if p.catalog != nil {
		if u := p.catalog.Ollama.MLXPortableURL[preset]; u != "" {
			return u
		}
		if u := p.catalog.Ollama.MLXPortableURL["default"]; u != "" {
			return u
		}
	}
	return "https://github.com/ollama/ollama/releases/latest/download/ollama-windows-amd64-mlx.zip"
}

func (p *Provider) installMLXOverlay(ctx context.Context, destDir string, report func(string, float64, string)) error {
	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
	mlxURL := p.mlxZipURL(preset)
	mlxZip := filepath.Join(cfg.Node.DataDir, "downloads", "ollama-windows-amd64-mlx.zip")

	report("downloading", 60, "正在下载 Ollama Windows MLX-CUDA 扩展包...")
	if err := process.DownloadFile(ctx, mlxURL, mlxZip, "", func(stage string, pct float64, msg string) {
		report(stage, 60+pct*0.28, "MLX-CUDA: "+msg)
	}); err != nil {
		return fmt.Errorf("下载 Ollama MLX-CUDA 扩展包失败: %w", err)
	}
	report("extracting", 89, "正在解压 MLX-CUDA 运行时组件...")
	if err := process.ExtractZip(ctx, mlxZip, destDir, func(stage string, pct float64, msg string) {
		report(stage, 89+pct*0.10, "MLX-CUDA: "+msg)
	}); err != nil {
		return fmt.Errorf("解压 Ollama MLX-CUDA 扩展包失败: %w", err)
	}
	_ = os.Remove(mlxZip)
	return nil
}

func (p *Provider) isPortableInstallComplete(bin string) bool {
	if bin == "" {
		return false
	}
	// External/system-installed Ollama manages its own runtime libraries.
	cfg := p.getCfg()
	if cfg == nil {
		return true
	}
	portable := filepath.Join(cfg.Node.DataDir, "bin", "ollama", "ollama.exe")
	if !strings.EqualFold(filepath.Clean(bin), filepath.Clean(portable)) {
		return true
	}
	libDir := filepath.Join(filepath.Dir(bin), "lib", "ollama")
	entries, err := os.ReadDir(libDir)
	return err == nil && len(entries) > 0
}

func (p *Provider) verifyBinaryExecutable(ctx context.Context, bin string) error {
	if bin == "" {
		return fmt.Errorf("未找到 ollama.exe")
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return process.RunCommandHidden(checkCtx, process.StartOptions{
		Binary: bin,
		Args:   []string{"--version"},
		Dir:    filepath.Dir(bin),
	}, nil)
}

func (p *Provider) CheckEnv(ctx context.Context) providers.EnvReport {
	bin := p.resolveBinary()
	if bin != "" {
		if !p.isPortableInstallComplete(bin) {
			return providers.EnvReport{
				Ready:       true,
				Installed:   false,
				Detail:      "安装不完整，需要修复",
				MissingHint: "便携版 Ollama 缺少 lib\\ollama 运行库，请点击一键修复",
				CanAutoFix:  true,
			}
		}
		detail := fmt.Sprintf("已就绪 · 仅 GGUF，点更新可补装 MLX (%s)", bin)
		if p.hasMLXRuntime(bin) {
			detail = fmt.Sprintf("已就绪 · 含 MLX-CUDA (%s)", bin)
		}
		return providers.EnvReport{
			Ready:      true,
			Installed:  true,
			Detail:     detail,
			CanAutoFix: false,
		}
	}
	return providers.EnvReport{
		Ready:       true,
		Installed:   false,
		MissingHint: "尚未安装便携版 Ollama，可点击一键静默下载至数据盘",
		CanAutoFix:  true,
	}
}

func (p *Provider) Install(ctx context.Context, progress chan<- providers.Progress) error {
	if bin := p.resolveBinary(); bin != "" && p.isPortableInstallComplete(bin) {
		if progress != nil {
			progress <- providers.Progress{Stage: "done", Percent: 100, Message: "已检测到本地 Ollama，无需重复下载"}
		}
		return nil
	}
	return p.installPortable(ctx, progress)
}

// Reinstall downloads and extracts portable Ollama + MLX-CUDA cleanly while preserving models/ollama.
func (p *Provider) Reinstall(ctx context.Context, progress chan<- providers.Progress) error {
	_ = p.Stop(ctx)
	return p.installPortable(ctx, progress)
}

func (p *Provider) installPortable(ctx context.Context, progress chan<- providers.Progress) error {
	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
	rawURL := ""
	if p.catalog != nil {
		rawURL = p.catalog.Ollama.PortableURL[preset]
		if rawURL == "" {
			rawURL = p.catalog.Ollama.PortableURL["default"]
		}
	}
	if rawURL == "" {
		rawURL = "https://github.com/ollama/ollama/releases/latest/download/ollama-windows-amd64.zip"
	}

	destDir := filepath.Join(cfg.Node.DataDir, "bin", "ollama")
	zipPath := filepath.Join(cfg.Node.DataDir, "downloads", "ollama-windows-amd64.zip")

	report := func(stage string, pct float64, msg string) {
		if progress != nil {
			select {
			case progress <- providers.Progress{Stage: stage, Percent: pct, Message: msg}:
			default:
			}
		}
	}

	report("downloading", 1, "正在下载便携版 Ollama...")
	if err := process.DownloadFile(ctx, rawURL, zipPath, "", func(stage string, pct float64, msg string) {
		report(stage, 1+pct*0.45, msg)
	}); err != nil {
		return fmt.Errorf("下载便携版 Ollama 失败: %w", err)
	}

	report("extracting", 48, "正在解压便携版 Ollama...")
	if err := process.ExtractZip(ctx, zipPath, destDir, func(stage string, pct float64, msg string) {
		report(stage, 48+pct*0.10, msg)
	}); err != nil {
		return fmt.Errorf("解压便携版 Ollama 失败: %w", err)
	}
	_ = os.Remove(zipPath)

	// Also install official Windows MLX-CUDA overlay so MLX-packaged Ollama models work on NVIDIA GPUs.
	if err := p.installMLXOverlay(ctx, destDir, report); err != nil {
		if p.onLog != nil {
			p.onLog("警告：未能安装 MLX-CUDA 扩展包，仅 GGUF 模型可用: " + err.Error())
		}
	}

	portableExe := filepath.Join(destDir, "ollama.exe")
	report("pulling", 98, "正在校验 Ollama 可执行文件与运行库完整性...")
	if !p.isPortableInstallComplete(portableExe) {
		return fmt.Errorf("安装完整性校验失败：缺少 ollama.exe 或 lib\\ollama 运行库")
	}
	if err := p.verifyBinaryExecutable(ctx, portableExe); err != nil {
		return fmt.Errorf("安装完整性校验失败（ollama --version 执行异常）: %w", err)
	}

	report("done", 100, "便携版 Ollama 安装完成并校验通过")
	return nil
}

func (p *Provider) Start(ctx context.Context) error {
	// If already healthy on the target internal loopback port, adopt cleanly.
	if p.ping(ctx) {
		return nil
	}

	bin := p.resolveBinary()
	if bin == "" {
		return fmt.Errorf("未找到 ollama.exe，请先在向导或引擎页点击一键安装")
	}

	cfg := p.getCfg()
	modelsDir := filepath.Join(cfg.Node.DataDir, "models", "ollama")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return err
	}

	env := []string{
		fmt.Sprintf("OLLAMA_HOST=127.0.0.1:%d", cfg.Providers.Ollama.InternalPort),
		fmt.Sprintf("OLLAMA_MODELS=%s", modelsDir),
		fmt.Sprintf("OLLAMA_KEEP_ALIVE=%s", cfg.Providers.Ollama.KeepAlive),
	}

	if err := p.runner.Start(ctx, process.StartOptions{
		Binary: bin,
		Args:   []string{"serve"},
		Dir:    filepath.Dir(bin),
		Env:    env,
	}); err != nil {
		return err
	}

	p.mu.Lock()
	p.managedBySelf = true
	p.mu.Unlock()

	// Wait up to 8 seconds for loopback API readiness.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if p.ping(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("Ollama 启动超时（127.0.0.1:%d 无响应）", cfg.Providers.Ollama.InternalPort)
}

func (p *Provider) Stop(ctx context.Context) error {
	_ = p.UnloadVRAM(ctx)
	p.mu.Lock()
	managed := p.managedBySelf
	p.managedBySelf = false
	p.mu.Unlock()
	if managed {
		return p.runner.Stop(ctx)
	}
	return nil
}

func (p *Provider) ping(ctx context.Context) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/api/tags", nil)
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

type psResponse struct {
	Models []struct {
		Name     string `json:"name"`
		Model    string `json:"model"`
		SizeVRAM int64  `json:"size_vram"`
	} `json:"models"`
}

func (p *Provider) Health(ctx context.Context) providers.HealthStatus {
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/api/ps", nil)
	if err != nil {
		return providers.HealthStatus{Online: false, Error: err.Error()}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return providers.HealthStatus{Online: false, Error: "Ollama 未运行"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return providers.HealthStatus{Online: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	var ps psResponse
	_ = json.NewDecoder(resp.Body).Decode(&ps)

	var totalVRAM uint64
	var activeNames []string
	for _, m := range ps.Models {
		if m.SizeVRAM > 0 {
			totalVRAM += uint64(m.SizeVRAM) / (1024 * 1024)
		}
		name := m.Name
		if name == "" {
			name = m.Model
		}
		if name != "" {
			activeNames = append(activeNames, name)
		}
	}

	p.mu.Lock()
	managed := p.managedBySelf
	p.mu.Unlock()
	mode := "external"
	if managed {
		mode = "managed"
	}

	return providers.HealthStatus{
		Online:      true,
		VRAMUsedMB:  totalVRAM,
		ActiveModel: strings.Join(activeNames, ", "),
		Version:     p.fetchRunningVersion(reqCtx),
		ManagedMode: mode,
	}
}

func (p *Provider) fetchRunningVersion(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL()+"/api/version", nil)
	if err != nil {
		return ""
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var out struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err == nil && out.Version != "" {
		return "v" + strings.TrimPrefix(out.Version, "v")
	}
	return ""
}

// CurrentVersion satisfies providers.VersionedProvider.
func (p *Provider) CurrentVersion(ctx context.Context) string {
	if v := p.fetchRunningVersion(ctx); v != "" {
		return v
	}
	return ""
}

// LatestVersion queries GitHub Releases API for the newest official Ollama tag.
func (p *Provider) LatestVersion(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.github.com/repos/ollama/ollama/releases/latest", nil)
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

// Upgrade checks GitHub latest release first; if already latest but missing MLX-CUDA overlay, installs the overlay only.
func (p *Provider) Upgrade(ctx context.Context, targetVersion string, progress chan<- providers.Progress) error {
	cur := p.CurrentVersion(ctx)
	bin := p.resolveBinary()
	hasMLX := p.hasMLXRuntime(bin)
	alreadyLatest := false
	if cur != "" && (targetVersion == "" || strings.EqualFold(targetVersion, "latest")) {
		if latest, err := p.LatestVersion(ctx); err == nil && latest != "" {
			if strings.EqualFold(strings.TrimPrefix(cur, "v"), strings.TrimPrefix(latest, "v")) {
				alreadyLatest = true
				if hasMLX {
					return fmt.Errorf("ALREADY_UP_TO_DATE:%s", cur)
				}
			}
		}
	}

	wasRunning := p.ping(ctx)
	_ = p.Stop(ctx)

	cfg := p.getCfg()
	preset := cfg.Node.MirrorPreset
	rawURL := ""
	if p.catalog != nil {
		rawURL = p.catalog.Ollama.PortableURL[preset]
		if rawURL == "" {
			rawURL = p.catalog.Ollama.PortableURL["default"]
		}
	}
	if rawURL == "" {
		rawURL = "https://github.com/ollama/ollama/releases/latest/download/ollama-windows-amd64.zip"
	}

	destDir := filepath.Join(cfg.Node.DataDir, "bin", "ollama")
	zipPath := filepath.Join(cfg.Node.DataDir, "downloads", "ollama-windows-amd64.zip")

	report := func(stage string, pct float64, msg string) {
		if progress != nil {
			select {
			case progress <- providers.Progress{Stage: stage, Percent: pct, Message: msg}:
			default:
			}
		}
	}

	if !alreadyLatest {
		report("downloading", 5, "正在下载最新版便携 Ollama（模型目录不受影响）...")
		if err := process.DownloadFile(ctx, rawURL, zipPath, "", func(stage string, pct float64, msg string) {
			report(stage, 5+pct*0.42, msg)
		}); err != nil {
			return fmt.Errorf("下载便携版 Ollama 失败: %w", err)
		}
		report("extracting", 48, "正在更新便携版 Ollama 程序文件...")
		if err := process.ExtractZip(ctx, zipPath, destDir, func(stage string, pct float64, msg string) {
			report(stage, 48+pct*0.10, msg)
		}); err != nil {
			return fmt.Errorf("解压便携版 Ollama 失败: %w", err)
		}
		_ = os.Remove(zipPath)
	}

	if err := p.installMLXOverlay(ctx, destDir, report); err != nil {
		return err
	}
	report("done", 100, "便携版 Ollama 与 MLX-CUDA 组件更新完成")

	if wasRunning {
		return p.Start(ctx)
	}
	return nil
}

// UnloadModel immediately evicts a single loaded model from Ollama memory/VRAM via keep_alive=0.
func (p *Provider) UnloadModel(ctx context.Context, modelID string) error {
	name := strings.TrimSpace(modelID)
	if name == "" {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	payload, _ := json.Marshal(map[string]any{
		"model":      name,
		"keep_alive": 0,
	})
	// Try /api/generate first; if embedding-only model rejects it, fall back to /api/embed.
	r1, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.baseURL()+"/api/generate", bytes.NewReader(payload))
	if err == nil {
		r1.Header.Set("Content-Type", "application/json")
		if resp1, err1 := p.client.Do(r1); err1 == nil {
			_ = resp1.Body.Close()
			if resp1.StatusCode == http.StatusOK {
				return nil
			}
		}
	}
	r2, err := http.NewRequestWithContext(reqCtx, http.MethodPost, p.baseURL()+"/api/embed", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	r2.Header.Set("Content-Type", "application/json")
	resp2, err2 := p.client.Do(r2)
	if err2 != nil {
		return err2
	}
	_ = resp2.Body.Close()
	return nil
}

// UnloadVRAM queries /api/ps and evicts every loaded model immediately via keep_alive=0.
func (p *Provider) UnloadVRAM(ctx context.Context) error {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/api/ps", nil)
	if err != nil {
		return nil
	}
	resp, err := p.client.Do(req)
	if err != nil {
		// Not running => 0 VRAM occupied.
		return nil
	}
	var ps psResponse
	_ = json.NewDecoder(resp.Body).Decode(&ps)
	_ = resp.Body.Close()

	var wg sync.WaitGroup
	for _, m := range ps.Models {
		modelName := m.Name
		if modelName == "" {
			modelName = m.Model
		}
		if modelName == "" {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			_ = p.UnloadModel(reqCtx, name)
		}(modelName)
	}
	wg.Wait()
	return nil
}

func (p *Provider) Routes() []providers.RouteSpec {
	u, _ := url.Parse(p.baseURL())
	return []providers.RouteSpec{
		{
			ProviderID: "ollama",
			Prefix:     "/v1/",
			Upstream:   u,
			Auth:       providers.AuthBearerToken,
			Resource:   providers.ResourceGPU,
			SupportSSE: true,
		},
	}
}

func (p *Provider) ListModels(ctx context.Context) ([]providers.ModelInfo, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Gather currently loaded models & VRAM usage from /api/ps.
	loaded := make(map[string]bool)
	loadedVRAMMB := make(map[string]uint64)
	if psReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/api/ps", nil); err == nil {
		if psResp, err := p.client.Do(psReq); err == nil {
			var ps psResponse
			_ = json.NewDecoder(psResp.Body).Decode(&ps)
			_ = psResp.Body.Close()
			for _, m := range ps.Models {
				name := m.Name
				if name == "" {
					name = m.Model
				}
				if name == "" {
					continue
				}
				loaded[name] = true
				if m.SizeVRAM > 0 {
					loadedVRAMMB[name] = uint64(m.SizeVRAM) / (1024 * 1024)
				}
			}
		}
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/tags HTTP %d", resp.StatusCode)
	}
	var out struct {
		Models []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	res := make([]providers.ModelInfo, 0, len(out.Models))
	for _, m := range out.Models {
		res = append(res, providers.ModelInfo{
			Name:       m.Name,
			SizeBytes:  m.Size,
			LoadedVRAM: loaded[m.Name],
			VRAMUsedMB: loadedVRAMMB[m.Name],
		})
	}
	return res, nil
}

func (p *Provider) PullModel(ctx context.Context, modelID string, progress chan<- providers.Progress) error {
	payload, _ := json.Marshal(map[string]any{
		"name":   modelID,
		"stream": true,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL()+"/api/pull", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	longClient := &http.Client{}
	resp, err := longClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("拉取模型失败: HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)
	for scanner.Scan() {
		var chunk struct {
			Status    string `json:"status"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
			Error     string `json:"error"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &chunk); err != nil {
			continue
		}
		if chunk.Error != "" {
			return fmt.Errorf("ollama pull error: %s", chunk.Error)
		}
		pct := 0.0
		if chunk.Total > 0 {
			pct = float64(chunk.Completed) * 100.0 / float64(chunk.Total)
		} else if strings.EqualFold(chunk.Status, "success") {
			pct = 100
		}
		if progress != nil {
			select {
			case progress <- providers.Progress{
				Stage:   "pulling",
				Percent: pct,
				Message: fmt.Sprintf("%s: %s", modelID, chunk.Status),
			}:
			default:
			}
		}
	}
	return scanner.Err()
}

func (p *Provider) DeleteModel(ctx context.Context, modelID string) error {
	// Send both "model" (newer Ollama API) and "name" (legacy Ollama API) for full compatibility.
	payload, _ := json.Marshal(map[string]string{
		"model": modelID,
		"name":  modelID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.baseURL()+"/api/delete", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errBody bytes.Buffer
		_, _ = errBody.ReadFrom(resp.Body)
		msg := strings.TrimSpace(errBody.String())
		if msg != "" {
			return fmt.Errorf("删除模型失败 (HTTP %d): %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("删除模型失败: HTTP %d", resp.StatusCode)
	}
	return nil
}
