package decision

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tide-node/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBuiltinSystemOneHandler(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers.Decision.Mode = "builtin"
	cat, _ := config.LoadCatalog()
	p := New(func() *config.Config { return cfg }, cat, nil)

	body := `{
		"state": {
			"filename": "IMG_20261212_102201.png",
			"width": 1170,
			"height": 2532,
			"has_exif_camera": false
		},
		"questions": {
			"is_screenshot": { "type": "bool", "prompt": "Is this file likely a mobile screenshot?" },
			"category": { "type": "choice", "choices": ["photo", "screenshot", "document", "meme"] },
			"quality": { "type": "score", "min": 0, "max": 10 }
		}
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(body))
	rec := httptest.NewRecorder()
	p.handleSystemOne(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Backend string         `json:"backend"`
		Device  string         `json:"device"`
		Answers map[string]any `json:"answers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if resp.Backend != "builtin" || resp.Device != "cpu" {
		t.Fatalf("unexpected backend/device: %+v", resp)
	}
	if resp.Answers["is_screenshot"] != true || resp.Answers["category"] != "screenshot" || resp.Answers["quality"] != float64(5) {
		t.Fatalf("unexpected builtin answers: %+v", resp.Answers)
	}
}

func TestOllamaStructuredCPUEnforced(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers.Decision.Mode = "ollama"
	cfg.Providers.Decision.Model = "qwen3.5:0.8b"
	cfg.Providers.Decision.ForceCPU = true
	cat, _ := config.LoadCatalog()

	var capturedBody map[string]any
	p := New(func() *config.Config { return cfg }, cat, nil)
	p.ollamaClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/api/chat" {
				t.Fatalf("expected /api/chat, got %s", r.URL.Path)
			}
			_ = json.NewDecoder(r.Body).Decode(&capturedBody)
			respJSON := `{"message":{"content":"{\"is_anime\":true,\"category\":\"anime\",\"confidence\":0.95}"}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(respJSON)),
			}, nil
		}),
	}

	body := `{
		"state": { "filename": "miku_cosplay.png", "tags": ["2d", "illustration"] },
		"questions": {
			"is_anime": { "type": "bool", "prompt": "Is this anime art?" },
			"category": { "type": "choice", "choices": ["real", "anime", "object"] },
			"confidence": { "type": "score", "min": 0, "max": 1 }
		}
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(body))
	rec := httptest.NewRecorder()
	p.handleSystemOne(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify num_gpu=0 was sent to enforce 0 VRAM CPU execution.
	opts, ok := capturedBody["options"].(map[string]any)
	if !ok || opts["num_gpu"] != float64(0) {
		t.Fatalf("expected options.num_gpu=0, got %#v", capturedBody["options"])
	}
	if capturedBody["model"] != "qwen3.5:0.8b" {
		t.Fatalf("expected model qwen3.5:0.8b, got %v", capturedBody["model"])
	}
	if _, ok := capturedBody["format"].(map[string]any); !ok {
		t.Fatalf("expected JSON schema format object, got %#v", capturedBody["format"])
	}

	var resp struct {
		Model   string         `json:"model"`
		Backend string         `json:"backend"`
		Device  string         `json:"device"`
		Answers map[string]any `json:"answers"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Backend != "ollama" || resp.Device != "cpu" || resp.Answers["category"] != "anime" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if p.Meta().Resource != "cpu" || p.Routes()[0].Resource != "cpu" {
		t.Fatalf("expected cpu resource when ForceCPU=true, got meta=%s route=%s", p.Meta().Resource, p.Routes()[0].Resource)
	}
}

func TestOllamaStructuredGPUMode(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers.Decision.Mode = "ollama"
	cfg.Providers.Decision.Model = "qwen3.5:4b"
	cfg.Providers.Decision.ForceCPU = false
	cat, _ := config.LoadCatalog()

	var capturedBody map[string]any
	p := New(func() *config.Config { return cfg }, cat, nil)
	p.ollamaClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_ = json.NewDecoder(r.Body).Decode(&capturedBody)
			respJSON := `{"message":{"content":"{\"ok\":true}"}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(respJSON)),
			}, nil
		}),
	}

	if p.Meta().Resource != "gpu" || p.Routes()[0].Resource != "gpu" {
		t.Fatalf("expected gpu resource when ForceCPU=false, got meta=%s route=%s", p.Meta().Resource, p.Routes()[0].Resource)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{"state":{"a":1},"questions":{"ok":{"type":"bool"}}}`))
	rec := httptest.NewRecorder()
	p.handleSystemOne(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	opts, _ := capturedBody["options"].(map[string]any)
	if _, hasNumGPU := opts["num_gpu"]; hasNumGPU {
		t.Fatalf("expected num_gpu omitted in GPU mode, got %#v", opts)
	}
	var resp struct {
		Device string `json:"device"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Device != "gpu" {
		t.Fatalf("expected device=gpu, got %q", resp.Device)
	}
}

func TestOllamaNativeSystemOne_PplxDeciderFlash(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers.Decision.Mode = "ollama"
	cfg.Providers.Decision.Model = "pplx-decider-flash:latest"
	cfg.Providers.Decision.ForceCPU = true
	cat, _ := config.LoadCatalog()

	var hitPath string
	var capturedBody map[string]any
	p := New(func() *config.Config { return cfg }, cat, nil)
	p.ollamaClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hitPath = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&capturedBody)
			respJSON := `{"model":"pplx-decider-flash:latest","answers":{"is_shot":{"type":"noul","noul":0.96}},"usage":{"input_tokens":42,"output_tokens":0}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(respJSON)),
			}, nil
		}),
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{"state":{"filename":"shot.png"},"questions":{"is_shot":{"type":"bool"}}}`))
	rec := httptest.NewRecorder()
	p.handleSystemOne(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for pplx-decider-flash, got %d: %s", rec.Code, rec.Body.String())
	}
	if hitPath != "/v1/systemone" {
		t.Fatalf("expected Ollama native /v1/systemone endpoint, got %q", hitPath)
	}
	qs, _ := capturedBody["questions"].(map[string]any)
	qShot, _ := qs["is_shot"].(map[string]any)
	if qShot["type"] != "noul" {
		t.Fatalf("expected bool translated to native noul question, got %#v", qShot)
	}

	var resp struct {
		Backend string         `json:"backend"`
		Answers map[string]any `json:"answers"`
		Details map[string]any `json:"details"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Backend != "ollama-systemone" || resp.Answers["is_shot"] != true || resp.Details["is_shot"] == nil {
		t.Fatalf("unexpected native systemone response: %+v", resp)
	}
}

func TestOllamaChatDoesNotSupportChatFallbackToSystemOne(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers.Decision.Mode = "ollama"
	cfg.Providers.Decision.Model = "my-custom-classifier:latest"
	cfg.Providers.Decision.ForceCPU = false
	cat, _ := config.LoadCatalog()

	var paths []string
	p := New(func() *config.Config { return cfg }, cat, nil)
	p.ollamaClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			if r.URL.Path == "/api/chat" {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":"\"my-custom-classifier:latest\" does not support chat"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"answers":{"is_shot":{"type":"noul","noul":0.12}}}`)),
			}, nil
		}),
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{"state":{"filename":"photo.jpg"},"questions":{"is_shot":{"type":"bool"}}}`))
	rec := httptest.NewRecorder()
	p.handleSystemOne(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected automatic fallback to succeed with 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(paths) != 2 || paths[0] != "/api/chat" || paths[1] != "/v1/systemone" {
		t.Fatalf("expected /api/chat -> /v1/systemone fallback, got %v", paths)
	}
	var resp struct {
		Answers map[string]any `json:"answers"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Answers["is_shot"] != false {
		t.Fatalf("expected is_shot=false for noul=0.12, got %+v", resp.Answers)
	}
}

func TestMultiDecisionModelsRoutingAndChoiceArrayCriteria(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Providers.Decision.Mode = "ollama"
	cfg.Providers.Decision.Model = "pplx-decider-flash:latest"
	cfg.Providers.Decision.Models = []string{"pplx-decider-flash:latest", "qwen3.5:0.8b"}
	cfg.Providers.Decision.ForceCPU = false
	cat, _ := config.LoadCatalog()

	var seenModel string
	var seenChoiceCrit any
	p := New(func() *config.Config { return cfg }, cat, nil)
	p.ollamaClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			seenModel, _ = body["model"].(string)
			if r.URL.Path == "/v1/systemone" {
				if qs, ok := body["questions"].(map[string]any); ok {
					if q, ok := qs["kind"].(map[string]any); ok {
						seenChoiceCrit = q["criteria"]
					}
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"answers":{"kind":{"type":"choice","choice":"photo"}}}`)),
				}, nil
			}
			// /api/chat path for qwen3.5:0.8b
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"message":{"content":"{\"kind\":\"photo\"}"}}`)),
			}, nil
		}),
	}

	// 1. Default model (omitting "model") uses pplx-decider-flash:latest AND normalizes array choice criteria to map.
	req1 := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{"state":{"filename":"a.jpg"},"questions":{"kind":{"type":"choice","criteria":["photo","screenshot"]}}}`))
	rec1 := httptest.NewRecorder()
	p.handleSystemOne(rec1, req1)
	if rec1.Code != http.StatusOK || seenModel != "pplx-decider-flash:latest" {
		t.Fatalf("expected default model pplx-decider-flash:latest, got code=%d model=%q body=%s", rec1.Code, seenModel, rec1.Body.String())
	}
	if critMap, ok := seenChoiceCrit.(map[string]any); !ok || len(critMap) != 2 {
		t.Fatalf("expected array choice criteria normalized to object map, got %#v", seenChoiceCrit)
	}

	// 2. Explicit second decision model routes to qwen3.5:0.8b.
	req2 := httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{"model":"qwen3.5:0.8b","state":{"filename":"a.jpg"},"questions":{"kind":{"type":"choice","choices":["photo","screenshot"]}}}`))
	rec2 := httptest.NewRecorder()
	p.handleSystemOne(rec2, req2)
	if rec2.Code != http.StatusOK || seenModel != "qwen3.5:0.8b" {
		t.Fatalf("expected secondary model qwen3.5:0.8b, got code=%d model=%q body=%s", rec2.Code, seenModel, rec2.Body.String())
	}
}
