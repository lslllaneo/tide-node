package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func textResp(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

type fakeBridge struct {
	state atomic.Value
	mu    sync.Mutex
	logs  []string
}

func newFakeBridge(st string) *fakeBridge {
	b := &fakeBridge{}
	b.state.Store(st)
	return b
}

func (b *fakeBridge) NodeStateString() string {
	return b.state.Load().(string)
}

func (b *fakeBridge) HealthJSON(ctx context.Context) (string, any) {
	st := b.NodeStateString()
	return st, map[string]any{
		"status":             st,
		"accepting_gpu_jobs": st == "ready",
	}
}

func (b *fakeBridge) AuditLog(remoteIP, method, redactedPath string, status int, latency time.Duration) {
	b.mu.Lock()
	b.logs = append(b.logs, method+" "+redactedPath)
	b.mu.Unlock()
}

func TestGatewayPipeline_AuthRoutingDNDAndRedaction(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var bodyBytes []byte
		if r.Body != nil {
			bodyBytes, _ = io.ReadAll(r.Body)
		}
		switch r.URL.Host {
		case "127.0.0.1:11434":
			if r.URL.Path == "/v1/models" {
				return textResp(http.StatusOK, `{"object":"list","data":[{"id":"qwen3.5:9b","object":"model"}]}`), nil
			}
			resp := textResp(http.StatusOK, "data: ollama:"+r.URL.Path+":"+string(bodyBytes)+"\n\n")
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		case "127.0.0.1:3003":
			return textResp(http.StatusOK, "immich:"+r.URL.Path), nil
		case "127.0.0.1:3004":
			return textResp(http.StatusOK, "decision:"+r.URL.Path), nil
		case "127.0.0.1:3005":
			return textResp(http.StatusOK, "vision:"+r.URL.Path), nil
		case "127.0.0.1:3006":
			return textResp(http.StatusOK, "whisper:"+r.URL.Path), nil
		case "127.0.0.1:3007":
			if r.URL.Path == "/v1/models" {
				return textResp(http.StatusOK, `{"object":"list","data":[{"id":"shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB","object":"model"}]}`), nil
			}
			resp := textResp(http.StatusOK, "data: lamq:"+r.URL.Path+":"+string(bodyBytes)+"\n\n")
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		default:
			return textResp(http.StatusBadGateway, "unknown host"), nil
		}
	})

	uOllama, _ := url.Parse("http://127.0.0.1:11434")
	uImmich, _ := url.Parse("http://127.0.0.1:3003")
	uDecision, _ := url.Parse("http://127.0.0.1:3004")
	uVision, _ := url.Parse("http://127.0.0.1:3005")
	uWhisper, _ := url.Parse("http://127.0.0.1:3006")
	uLAMQ, _ := url.Parse("http://127.0.0.1:3007")

	bridge := newFakeBridge("ready")
	gw := NewServer(config.GatewayConfig{
		ListenAddr:        "127.0.0.1:0",
		AllowedCIDRs:      []string{"127.0.0.1/32", "::1/128", "192.168.0.0/16"},
		BearerToken:       "secret-token",
		ImmichPathKey:     "imk_secret123",
		GPUMaxConcurrency: 1,
		GPUQueueTimeoutMs: 200,
	}, bridge)
	gw.SetTransport(rt)

	gw.ReloadRoutes([]providers.RouteSpec{
		{ProviderID: "ollama", Prefix: "/v1/", Upstream: uOllama, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU, SupportSSE: true},
		{ProviderID: "immich_ml", Prefix: "/immich/", StripPrefix: "/immich", Upstream: uImmich, Auth: providers.AuthPathKey, Resource: providers.ResourceGPU},
		{ProviderID: "decision", Prefix: "/v1/systemone", Upstream: uDecision, Auth: providers.AuthBearerToken, Resource: providers.ResourceCPU},
		{ProviderID: "vision", Prefix: "/v1/vision/", Upstream: uVision, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU},
		{ProviderID: "whisper", Prefix: "/v1/audio/", Upstream: uWhisper, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU},
		{ProviderID: "lamq", Prefix: "/v1/", Upstream: uLAMQ, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU, SupportSSE: true},
	})

	h := gw.Handler()

	// 1. Disallowed public IP -> 403
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "8.8.8.8:12345"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for public IP, got %d", rec.Code)
	}

	// 2. IPv6 loopback & IPv6-mapped LAN IPv4 -> 200 on /health
	for _, remote := range []string{"[::1]:5555", "[::ffff:192.168.1.50]:5555", "192.168.1.50:5555"} {
		req = httptest.NewRequest(http.MethodGet, "/health", nil)
		req.RemoteAddr = remote
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for /health from %s, got %d", remote, rec.Code)
		}
	}

	// 3. Longest-prefix routing: /v1/systemone hits decision, NOT ollama
	req = httptest.NewRequest(http.MethodPost, "/v1/systemone", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "decision:/v1/systemone") {
		t.Fatalf("expected decision upstream, got %d %q", rec.Code, rec.Body.String())
	}

	// 3b. Longest-prefix routing: /v1/vision/analyze hits vision, NOT ollama
	req = httptest.NewRequest(http.MethodPost, "/v1/vision/analyze", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "vision:/v1/vision/analyze") {
		t.Fatalf("expected vision upstream, got %d %q", rec.Code, rec.Body.String())
	}

	// 3c. Longest-prefix routing: /v1/audio/transcriptions hits whisper, NOT ollama
	req = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", strings.NewReader(`{}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "whisper:/v1/audio/transcriptions") {
		t.Fatalf("expected whisper upstream, got %d %q", rec.Code, rec.Body.String())
	}

	// 3d. Unified GET /v1/models aggregates models from BOTH Ollama and LookAtMyQuant
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), "qwen3.5:9b") ||
		!strings.Contains(rec.Body.String(), "Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB") {
		t.Fatalf("expected merged /v1/models containing both backends, got %d %q", rec.Code, rec.Body.String())
	}

	// 4. Unified POST /v1/chat/completions routes by JSON "model" field (preserving intact body)
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"qwen3.5:9b","messages":[]}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ollama:/v1/chat/completions:") || !strings.Contains(rec.Body.String(), `"qwen3.5:9b"`) {
		t.Fatalf("expected ollama upstream with intact body, got %d %q", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB","messages":[]}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "lamq:/v1/chat/completions:") || !strings.Contains(rec.Body.String(), "LookAtMyQuant") {
		t.Fatalf("expected lamq upstream with intact body, got %d %q", rec.Code, rec.Body.String())
	}

	// 5. Missing/bad bearer -> 401
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec.Code)
	}

	// 6. Immich path key auth + double strip + log redaction
	req = httptest.NewRequest(http.MethodPost, "/immich/imk_secret123/predict", nil)
	req.RemoteAddr = "192.168.1.20:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "immich:/predict" {
		t.Fatalf("expected stripped immich:/predict, got %d %q", rec.Code, rec.Body.String())
	}
	bridge.mu.Lock()
	for _, entry := range bridge.logs {
		if strings.Contains(entry, "imk_secret123") {
			t.Fatalf("audit log leaked immich path key: %s", entry)
		}
	}
	bridge.mu.Unlock()

	// 7. Wrong Immich path key -> 401
	req = httptest.NewRequest(http.MethodGet, "/immich/wrong_key/ping", nil)
	req.RemoteAddr = "192.168.1.20:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong path key, got %d", rec.Code)
	}

	// 8. DND mode -> business route fast-fails 503 with Retry-After, /health returns 503 JSON
	bridge.state.Store("dnd")
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.RemoteAddr = "192.168.1.20:4321"
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("X-Node-Status") != "dnd" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 503 dnd with Retry-After, got %d header=%q", rec.Code, rec.Header().Get("X-Node-Status"))
	}

	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "192.168.1.20:4321"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /health 503 in dnd, got %d", rec.Code)
	}
	var healthBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &healthBody); err != nil || healthBody["status"] != "dnd" {
		t.Fatalf("unexpected /health body: %s", rec.Body.String())
	}
}

func TestGatewayGPUSemaphore_CPUBypassesGPULock(t *testing.T) {
	blockCh := make(chan struct{})
	inFlight := make(chan struct{}, 1)

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "127.0.0.1:11434" {
			if r.URL.Path == "/v1/models" {
				return textResp(http.StatusOK, `{"object":"list","data":[{"id":"qwen3.5:9b","object":"model"}]}`), nil
			}
			select {
			case inFlight <- struct{}{}:
			default:
			}
			<-blockCh
			return textResp(http.StatusOK, "gpu-done"), nil
		}
		return textResp(http.StatusOK, "cpu-ok"), nil
	})

	uGPU, _ := url.Parse("http://127.0.0.1:11434")
	uCPU, _ := url.Parse("http://127.0.0.1:3004")

	bridge := newFakeBridge("ready")
	gw := NewServer(config.GatewayConfig{
		AllowedCIDRs:      []string{"127.0.0.1/32"},
		BearerToken:       "tok",
		GPUMaxConcurrency: 1,
		GPUQueueTimeoutMs: 120,
	}, bridge)
	gw.SetTransport(rt)
	gw.ReloadRoutes([]providers.RouteSpec{
		{ProviderID: "ollama", Prefix: "/v1/", Upstream: uGPU, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU},
		{ProviderID: "decision", Prefix: "/v1/systemone", Upstream: uCPU, Auth: providers.AuthBearerToken, Resource: providers.ResourceCPU},
	})
	h := gw.Handler()

	// Start 1 slow GPU request holding the single GPU semaphore slot.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.RemoteAddr = "127.0.0.1:1001"
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}()

	select {
	case <-inFlight:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight GPU request")
	}

	// CPU request must bypass GPU lock immediately.
	cpuReq := httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)
	cpuReq.RemoteAddr = "127.0.0.1:1002"
	cpuReq.Header.Set("Authorization", "Bearer tok")
	cpuRec := httptest.NewRecorder()
	h.ServeHTTP(cpuRec, cpuReq)
	if cpuRec.Code != http.StatusOK || cpuRec.Body.String() != "cpu-ok" {
		t.Fatalf("expected CPU route to bypass GPU lock, got %d %q", cpuRec.Code, cpuRec.Body.String())
	}

	// Lightweight metadata GET /v1/models must ALSO bypass GPU lock while inference is running.
	modelsReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsReq.RemoteAddr = "127.0.0.1:1004"
	modelsReq.Header.Set("Authorization", "Bearer tok")
	modelsRec := httptest.NewRecorder()
	h.ServeHTTP(modelsRec, modelsReq)
	if modelsRec.Code == http.StatusTooManyRequests {
		t.Fatalf("expected GET /v1/models to bypass GPU lock, got 429")
	}

	// Second concurrent GPU request must return 429 after short timeout.
	gpuReq2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	gpuReq2.RemoteAddr = "127.0.0.1:1003"
	gpuReq2.Header.Set("Authorization", "Bearer tok")
	gpuRec2 := httptest.NewRecorder()
	h.ServeHTTP(gpuRec2, gpuReq2)
	if gpuRec2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for 2nd concurrent GPU request, got %d", gpuRec2.Code)
	}

	close(blockCh)
	wg.Wait()
}

type fakeLLMBridge struct {
	*fakeBridge
	localModels map[string][]string
	exposed     map[string]map[string]bool
	mu          sync.Mutex
	loadedCalls []string
}

func (b *fakeLLMBridge) IsLLMModelExposed(providerID, modelID string) bool {
	return b.exposed[providerID][modelID]
}

func (b *fakeLLMBridge) LocalLLMModels(ctx context.Context, providerID string) []string {
	return b.localModels[providerID]
}

func (b *fakeLLMBridge) EnsureLLMModelReady(ctx context.Context, providerID, modelID string) error {
	b.mu.Lock()
	b.loadedCalls = append(b.loadedCalls, providerID+":"+modelID)
	b.mu.Unlock()
	return nil
}

func TestGatewayUnifiedV1_OnDemandLAMQDiscoveryAndSwitch(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "127.0.0.1:11434":
			if r.URL.Path == "/v1/models" {
				return textResp(http.StatusOK, `{"object":"list","data":[{"id":"qwen3.5:9b","object":"model"},{"id":"hidden-model:latest","object":"model"}]}`), nil
			}
			return textResp(http.StatusOK, "ollama-ok"), nil
		case "127.0.0.1:3007":
			if r.URL.Path == "/v1/models" {
				// Simulate LAMQ cold before first request
				return textResp(http.StatusBadGateway, "cold"), nil
			}
			return textResp(http.StatusOK, "lamq-switched-ok"), nil
		default:
			return textResp(http.StatusBadGateway, "unknown"), nil
		}
	})

	uOllama, _ := url.Parse("http://127.0.0.1:11434")
	uLAMQ, _ := url.Parse("http://127.0.0.1:3007")

	bridge := &fakeLLMBridge{
		fakeBridge: newFakeBridge("ready"),
		localModels: map[string][]string{
			"lamq": {
				"shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB",
				"shinmegamiboson/Inkling-2-Mini-LookAtMyQuant-5.4GB",
			},
		},
		exposed: map[string]map[string]bool{
			"ollama": {
				"qwen3.5:9b": true,
			},
			"lamq": {
				"shinmegamiboson/Inkling-2-Mini-LookAtMyQuant-5.4GB": true,
			},
		},
	}
	gw := NewServer(config.GatewayConfig{
		AllowedCIDRs:      []string{"127.0.0.1/32"},
		BearerToken:       "tok",
		GPUMaxConcurrency: 1,
		GPUQueueTimeoutMs: 500,
	}, bridge)
	gw.SetTransport(rt)
	gw.ReloadRoutes([]providers.RouteSpec{
		{ProviderID: "ollama", Prefix: "/v1/", Upstream: uOllama, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU, SupportSSE: true},
		{ProviderID: "lamq", Prefix: "/v1/", Upstream: uLAMQ, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU, SupportSSE: true},
	})
	h := gw.Handler()

	// 1. GET /v1/models must expose ONLY user-enabled models across Ollama & LAMQ, hiding disabled models.
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /v1/models, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"qwen3.5:9b", "Inkling-2-Mini-LookAtMyQuant-5.4GB"} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected /v1/models to contain enabled model %q, got %s", want, body)
		}
	}
	for _, hidden := range []string{"hidden-model:latest", "Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("expected /v1/models to hide disabled model %q, got %s", hidden, body)
		}
	}

	// 2. POST /v1/chat/completions targeting a disabled model must return 403 model_not_enabled.
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"hidden-model:latest","messages":[]}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "model_not_enabled") {
		t.Fatalf("expected 403 model_not_enabled for disabled model, got %d %q", rec.Code, rec.Body.String())
	}

	// 3. POST /v1/chat/completions targeting an enabled cold LAMQ model must route to lamq and invoke EnsureLLMModelReady.
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"shinmegamiboson/Inkling-2-Mini-LookAtMyQuant-5.4GB","messages":[]}`))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "lamq-switched-ok" {
		t.Fatalf("expected lamq-switched-ok, got %d %q", rec.Code, rec.Body.String())
	}
	bridge.mu.Lock()
	calls := append([]string(nil), bridge.loadedCalls...)
	bridge.mu.Unlock()
	if len(calls) != 1 || calls[0] != "lamq:shinmegamiboson/Inkling-2-Mini-LookAtMyQuant-5.4GB" {
		t.Fatalf("expected EnsureLLMModelReady called for lamq model, got %+v", calls)
	}

	// 4. Single-route LAMQ-only mode must STILL expose enabled local models and trigger on-demand switching.
	gw.ReloadRoutes([]providers.RouteSpec{
		{ProviderID: "lamq", Prefix: "/v1/", Upstream: uLAMQ, Auth: providers.AuthBearerToken, Resource: providers.ResourceGPU, SupportSSE: true},
	})
	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Inkling-2-Mini-LookAtMyQuant-5.4GB") {
		t.Fatalf("expected single-route lamq /v1/models to list enabled local model, got %d %q", rec.Code, rec.Body.String())
	}
}
