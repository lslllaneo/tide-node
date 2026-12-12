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
}
