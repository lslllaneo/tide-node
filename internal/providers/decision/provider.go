package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
	"tide-node/internal/runtime/process"
)

// Provider manages the System One structured decision engine (/v1/systemone).
// Supported modes:
//   - "ollama": Routes structured bool/choice/score queries to any user-selected open-source
//     Ollama model with strict JSON Schema output and optional ForceCPU (num_gpu=0, 0 VRAM).
//   - "external": Supervises an external CPU binary (e.g. ollaya.exe).
//   - "builtin": Embedded zero-dependency Go rule engine on 127.0.0.1.
//   - "auto": Uses configured Ollama model when set & reachable, else external binary, else builtin.
type Provider struct {
	getCfg       func() *config.Config
	catalog      *config.Catalog
	runner       *process.Runner
	client       *http.Client
	ollamaClient *http.Client
	onLog        func(string)

	mu        sync.Mutex
	srv       *http.Server
	ln        net.Listener
	usingExt  bool
	activeVer string
}

func New(getCfg func() *config.Config, catalog *config.Catalog, onLog func(string)) *Provider {
	return &Provider{
		getCfg:       getCfg,
		catalog:      catalog,
		runner:       process.NewRunner(onLog),
		client:       &http.Client{Timeout: 3 * time.Second},
		ollamaClient: &http.Client{Timeout: 60 * time.Second},
		onLog:        onLog,
	}
}

func (p *Provider) Meta() providers.ProviderMeta {
	port := 3004
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.Decision.InternalPort > 0 {
		port = cfg.Providers.Decision.InternalPort
	}
	return providers.ProviderMeta{
		ID:          "decision",
		Name:        "System One",
		Description: "轻量结构化路由决策，默认纯 CPU 运行",
		Resource:    providers.ResourceCPU,
		DefaultPort: port,
	}
}

func (p *Provider) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", p.Meta().DefaultPort)
}

func (p *Provider) ollamaBaseURL() string {
	port := 11434
	if cfg := p.getCfg(); cfg != nil && cfg.Providers.Ollama.InternalPort > 0 {
		port = cfg.Providers.Ollama.InternalPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func (p *Provider) resolveExternalBinary() string {
	cfg := p.getCfg()
	if cfg.Providers.Decision.BinaryPath != "" {
		if _, err := os.Stat(cfg.Providers.Decision.BinaryPath); err == nil {
			return cfg.Providers.Decision.BinaryPath
		}
	}
	portable := filepath.Join(cfg.Node.DataDir, "bin", "decision", "ollaya.exe")
	if _, err := os.Stat(portable); err == nil {
		return portable
	}
	return ""
}

func (p *Provider) activeDescription() string {
	cfg := p.getCfg()
	if cfg == nil {
		return "builtin-systemone (CPU)"
	}
	dc := cfg.Providers.Decision
	mode := strings.ToLower(strings.TrimSpace(dc.Mode))
	devTag := "CPU · 0 VRAM"
	if !dc.ForceCPU {
		devTag = "Auto GPU/CPU"
	}
	switch mode {
	case "ollama":
		if strings.TrimSpace(dc.Model) != "" {
			return fmt.Sprintf("Ollama %s (%s)", dc.Model, devTag)
		}
		return "Ollama 开源模型（请在模型库或设置中选择模型）"
	case "external":
		if ext := p.resolveExternalBinary(); ext != "" {
			return filepath.Base(ext) + " (CPU)"
		}
		return "外部引擎未安装"
	case "builtin":
		return "builtin-systemone (CPU 规则)"
	default: // auto
		if strings.TrimSpace(dc.Model) != "" {
			return fmt.Sprintf("Ollama %s (%s)", dc.Model, devTag)
		}
		if ext := p.resolveExternalBinary(); ext != "" {
			return filepath.Base(ext) + " (CPU)"
		}
		return "builtin-systemone (CPU 规则，可在模型库绑定开源小模型)"
	}
}

func (p *Provider) CheckEnv(ctx context.Context) providers.EnvReport {
	cfg := p.getCfg()
	dc := cfg.Providers.Decision
	mode := strings.ToLower(strings.TrimSpace(dc.Mode))

	if mode == "external" {
		if ext := p.resolveExternalBinary(); ext != "" {
			return providers.EnvReport{Ready: true, Installed: true, Detail: fmt.Sprintf("使用外部 CPU 引擎 (%s)", ext)}
		}
		return providers.EnvReport{
			Ready:       false,
			Installed:   false,
			MissingHint: "未找到外部 ollaya.exe，请指定路径或切换为 ollama/auto 模式",
		}
	}

	if mode == "ollama" && strings.TrimSpace(dc.Model) == "" {
		return providers.EnvReport{
			Ready:       true,
			Installed:   true,
			Detail:      "已选择 Ollama 模式，请在“模型库 → 已安装管理”点击“设为决策模型”指定开源小模型",
		}
	}

	return providers.EnvReport{
		Ready:     true,
		Installed: true,
		Detail:    p.activeDescription(),
	}
}

func (p *Provider) Install(ctx context.Context, progress chan<- providers.Progress) error {
	if progress != nil {
		progress <- providers.Progress{Stage: "done", Percent: 100, Message: "System One 决策服务已内置就绪"}
	}
	return nil
}

func (p *Provider) Start(ctx context.Context) error {
	cfg := p.getCfg()
	mode := strings.ToLower(strings.TrimSpace(cfg.Providers.Decision.Mode))
	ext := p.resolveExternalBinary()

	if mode == "external" || (mode == "auto" && ext != "" && strings.TrimSpace(cfg.Providers.Decision.Model) == "") {
		if ext == "" {
			return fmt.Errorf("未检测到外部决策引擎 ollaya.exe")
		}
		env := []string{
			"CUDA_VISIBLE_DEVICES=",
			fmt.Sprintf("PORT=%d", cfg.Providers.Decision.InternalPort),
			"HOST=127.0.0.1",
		}
		if err := p.runner.Start(ctx, process.StartOptions{
			Binary: ext,
			Dir:    filepath.Dir(ext),
			Env:    env,
		}); err != nil {
			return err
		}
		p.mu.Lock()
		p.usingExt = true
		p.activeVer = filepath.Base(ext) + " (CPU)"
		p.mu.Unlock()
		return nil
	}
	return p.startEmbeddedServer()
}

func (p *Provider) startEmbeddedServer() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.srv != nil {
		return nil
	}
	addr := fmt.Sprintf("127.0.0.1:%d", p.Meta().DefaultPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("启动 System One 服务失败 (%s): %w", addr, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"device": "cpu",
			"engine": p.activeDescription(),
		})
	})
	mux.HandleFunc("/v1/systemone", p.handleSystemOne)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	p.ln = ln
	p.srv = srv
	p.usingExt = false
	p.activeVer = p.activeDescription()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

func (p *Provider) Stop(ctx context.Context) error {
	p.mu.Lock()
	srv := p.srv
	ext := p.usingExt
	p.srv = nil
	p.ln = nil
	p.usingExt = false
	p.mu.Unlock()

	if ext {
		return p.runner.Stop(ctx)
	}
	if srv != nil {
		sCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return srv.Shutdown(sCtx)
	}
	return nil
}

func (p *Provider) Health(ctx context.Context) providers.HealthStatus {
	reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.baseURL()+"/health", nil)
	if err != nil {
		return providers.HealthStatus{Online: false, Error: err.Error()}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return providers.HealthStatus{Online: false, Error: "决策引擎未运行"}
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return providers.HealthStatus{Online: false, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	return providers.HealthStatus{
		Online:      true,
		VRAMUsedMB:  0,
		ActiveModel: p.activeDescription(),
	}
}

// UnloadVRAM is a no-op because System One runs strictly on CPU by default.
func (p *Provider) UnloadVRAM(ctx context.Context) error {
	return nil
}

func (p *Provider) Routes() []providers.RouteSpec {
	u, _ := url.Parse(p.baseURL())
	return []providers.RouteSpec{
		{
			ProviderID: "decision",
			Prefix:     "/v1/systemone",
			Upstream:   u,
			Auth:       providers.AuthBearerToken,
			Resource:   providers.ResourceCPU,
			SupportSSE: false,
		},
	}
}

// SystemOneRequest follows the TypeSafe System One schema in docs/SPEC.md Section 3.4.
type SystemOneRequest struct {
	Model     string                       `json:"model,omitempty"`
	State     map[string]any               `json:"state"`
	Questions map[string]SystemOneQuestion `json:"questions"`
}

type SystemOneQuestion struct {
	Type    string   `json:"type"` // "bool" | "choice" | "score"
	Prompt  string   `json:"prompt,omitempty"`
	Choices []string `json:"choices,omitempty"`
	Min     float64  `json:"min,omitempty"`
	Max     float64  `json:"max,omitempty"`
}

func (p *Provider) handleSystemOne(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":{"code":"method_not_allowed","message":"POST required"}}`, http.StatusMethodNotAllowed)
		return
	}
	var req SystemOneRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"code": "invalid_request", "message": err.Error()},
		})
		return
	}

	cfg := p.getCfg()
	dc := cfg.Providers.Decision
	mode := strings.ToLower(strings.TrimSpace(dc.Mode))

	// Resolve target open-source model: explicit request model > configured decision model.
	targetModel := strings.TrimSpace(req.Model)
	if targetModel == "" {
		targetModel = strings.TrimSpace(dc.Model)
	}

	useOllama := mode == "ollama" || (mode == "auto" && targetModel != "")
	if useOllama {
		if targetModel == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    "model_not_configured",
					"message": "请在“模型库 → 已安装管理”选择开源小模型设为决策模型，或在请求体传入 model 字段。",
				},
			})
			return
		}

		answers, err := p.evalViaOllama(r.Context(), targetModel, dc.ForceCPU, req)
		if err == nil {
			dev := "cpu"
			if !dc.ForceCPU {
				dev = "auto"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   targetModel,
				"backend": "ollama",
				"device":  dev,
				"answers": answers,
			})
			return
		}
		if p.onLog != nil {
			p.onLog(fmt.Sprintf("Ollama 决策调用失败 (%s): %v", targetModel, err))
		}
		if mode == "ollama" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    "ollama_decision_failed",
					"message": fmt.Sprintf("调用开源模型 %s 失败（请确认 Ollama 已启动且模型已下载）: %v", targetModel, err),
				},
			})
			return
		}
		// In "auto" mode, fall back cleanly to built-in heuristics.
	}

	answers := evalBuiltinHeuristics(req)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"model":   "builtin-systemone-cpu",
		"backend": "builtin",
		"device":  "cpu",
		"answers": answers,
	})
}

// buildQuestionsJSONSchema builds a strict JSON Schema matching req.Questions for Ollama Structured Outputs.
func buildQuestionsJSONSchema(questions map[string]SystemOneQuestion) map[string]any {
	props := make(map[string]any, len(questions))
	required := make([]string, 0, len(questions))
	for key, q := range questions {
		required = append(required, key)
		switch strings.ToLower(q.Type) {
		case "bool", "boolean":
			props[key] = map[string]any{"type": "boolean"}
		case "choice", "enum":
			prop := map[string]any{"type": "string"}
			if len(q.Choices) > 0 {
				prop["enum"] = q.Choices
			}
			props[key] = prop
		case "score", "number":
			prop := map[string]any{"type": "number"}
			if q.Max > q.Min {
				prop["minimum"] = q.Min
				prop["maximum"] = q.Max
			}
			props[key] = prop
		default:
			props[key] = map[string]any{"type": "string"}
		}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}

func (p *Provider) evalViaOllama(ctx context.Context, model string, forceCPU bool, req SystemOneRequest) (map[string]any, error) {
	schema := buildQuestionsJSONSchema(req.Questions)
	userPayload, _ := json.Marshal(map[string]any{
		"state":     req.State,
		"questions": req.Questions,
	})

	options := map[string]any{
		"temperature": 0,
	}
	if forceCPU {
		// Strictly run on CPU (0 MB VRAM), completely avoiding GPU contention on 4070 Ti.
		options["num_gpu"] = 0
	}

	chatBody, err := json.Marshal(map[string]any{
		"model":   model,
		"stream":  false,
		"format":  schema,
		"options": options,
		"messages": []map[string]string{
			{
				"role":    "system",
				"content": "You are System One, a fast deterministic structured classifier. Analyze the JSON state and answer every question strictly following the provided JSON schema.",
			},
			{
				"role":    "user",
				"content": string(userPayload),
			},
		},
	})
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.ollamaBaseURL()+"/api/chat", bytes.NewReader(chatBody))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.ollamaClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var errBuf bytes.Buffer
		_, _ = errBuf.ReadFrom(resp.Body)
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(errBuf.String()))
	}

	var chatResp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return nil, err
	}
	if chatResp.Error != "" {
		return nil, fmt.Errorf("%s", chatResp.Error)
	}

	var answers map[string]any
	if err := json.Unmarshal([]byte(chatResp.Message.Content), &answers); err != nil {
		return nil, fmt.Errorf("模型输出非有效 JSON: %w", err)
	}
	return answers, nil
}

func evalBuiltinHeuristics(req SystemOneRequest) map[string]any {
	stateJSON, _ := json.Marshal(req.State)
	stateText := strings.ToLower(string(stateJSON))

	answers := make(map[string]any, len(req.Questions))
	for key, q := range req.Questions {
		switch strings.ToLower(q.Type) {
		case "bool", "boolean":
			answers[key] = evalBoolHeuristic(key, q.Prompt, req.State, stateText)
		case "choice", "enum":
			answers[key] = evalChoiceHeuristic(q.Choices, req.State, stateText)
		case "score", "number":
			lo, hi := q.Min, q.Max
			if hi <= lo {
				lo, hi = 0, 1
			}
			answers[key] = (lo + hi) / 2.0
		default:
			answers[key] = nil
		}
	}
	return answers
}

func evalBoolHeuristic(key, prompt string, state map[string]any, stateText string) bool {
	combined := strings.ToLower(key + " " + prompt)
	if strings.Contains(combined, "screenshot") || strings.Contains(combined, "截屏") || strings.Contains(combined, "截图") {
		if strings.Contains(stateText, "screenshot") || strings.Contains(stateText, ".png") {
			if hasCam, ok := state["has_exif_camera"].(bool); ok && !hasCam {
				return true
			}
			if strings.Contains(stateText, "screenshot") {
				return true
			}
		}
		if hasCam, ok := state["has_exif_camera"].(bool); ok && !hasCam && strings.Contains(stateText, "png") {
			return true
		}
	}
	return false
}

func evalChoiceHeuristic(choices []string, state map[string]any, stateText string) string {
	if len(choices) == 0 {
		return ""
	}
	for _, c := range choices {
		if strings.Contains(stateText, strings.ToLower(c)) {
			return c
		}
	}
	if hasCam, ok := state["has_exif_camera"].(bool); ok {
		for _, c := range choices {
			low := strings.ToLower(c)
			if !hasCam && low == "screenshot" && strings.Contains(stateText, "png") {
				return c
			}
			if hasCam && low == "photo" {
				return c
			}
		}
	}
	return choices[0]
}
