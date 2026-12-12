package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tide-node/internal/config"
	"tide-node/internal/providers"
)

// NodeBridge supplies global state, health snapshot, and audit logging to the gateway
// without creating circular dependencies back to internal/core.
type NodeBridge interface {
	NodeStateString() string
	HealthJSON(ctx context.Context) (status string, payload any)
	AuditLog(remoteIP, method, redactedPath string, status int, latency time.Duration)
}

// LLMModelBridge is an optional extension of NodeBridge that enforces explicit user-enabled
// model whitelisting on /v1/models and POST /v1/*, exposes on-disk repositories (e.g. LookAtMyQuant),
// and triggers transparent on-demand model switching.
type LLMModelBridge interface {
	IsLLMModelExposed(providerID, modelID string) bool
	LocalLLMModels(ctx context.Context, providerID string) []string
	EnsureLLMModelReady(ctx context.Context, providerID, modelID string) error
}

type mountedRoute struct {
	spec  providers.RouteSpec
	proxy *httputil.ReverseProxy
}

type runtimeConfig struct {
	listenAddr        string
	allowedPrefixes   []netip.Prefix
	bearerToken       string
	immichPathKey     string
	gpuMaxConcurrency int
	gpuQueueTimeout   time.Duration
	gpuSem            chan struct{}
}

// Server is the single-port LAN API gateway with dynamic longest-prefix routing and 6-layer middleware.
type Server struct {
	bridge   NodeBridge
	llmCache *llmModelCache

	cfgPtr    atomic.Pointer[runtimeConfig]
	routesPtr atomic.Pointer[[]mountedRoute]

	mu        sync.Mutex
	srv       *http.Server
	ln        net.Listener
	addr      string
	transport http.RoundTripper
}

func (s *Server) getTransport() http.RoundTripper {
	s.mu.Lock()
	rt := s.transport
	s.mu.Unlock()
	if rt != nil {
		return rt
	}
	return http.DefaultTransport
}

// SetTransport sets an optional custom RoundTripper (primarily for in-memory unit tests).
func (s *Server) SetTransport(rt http.RoundTripper) {
	s.mu.Lock()
	s.transport = rt
	s.mu.Unlock()
}

func NewServer(cfg config.GatewayConfig, bridge NodeBridge) *Server {
	s := &Server{
		bridge:   bridge,
		llmCache: newLLMModelCache(),
	}
	s.UpdateConfig(cfg)
	empty := make([]mountedRoute, 0)
	s.routesPtr.Store(&empty)
	return s
}

func (s *Server) UpdateConfig(cfg config.GatewayConfig) {
	maxConc := cfg.GPUMaxConcurrency
	if maxConc <= 0 {
		maxConc = 1
	}
	timeoutMs := cfg.GPUQueueTimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}
	rc := &runtimeConfig{
		listenAddr:        cfg.ListenAddr,
		allowedPrefixes:   parseCIDRs(cfg.AllowedCIDRs),
		bearerToken:       cfg.BearerToken,
		immichPathKey:     cfg.ImmichPathKey,
		gpuMaxConcurrency: maxConc,
		gpuQueueTimeout:   time.Duration(timeoutMs) * time.Millisecond,
		gpuSem:            make(chan struct{}, maxConc),
	}
	s.cfgPtr.Store(rc)
}

// ReloadRoutes atomically replaces the routing table, sorted longest-prefix-first.
func (s *Server) ReloadRoutes(specs []providers.RouteSpec) {
	s.mu.Lock()
	customRT := s.transport
	s.mu.Unlock()

	mounted := make([]mountedRoute, 0, len(specs))
	for _, sp := range specs {
		if sp.Upstream == nil || sp.Prefix == "" {
			continue
		}
		cp := sp
		cp.Upstream = cloneURL(sp.Upstream)
		mounted = append(mounted, mountedRoute{
			spec:  cp,
			proxy: newRouteProxy(cp, customRT),
		})
	}
	// Deterministic longest-prefix-first so /v1/systemone and /v1/audio/transcriptions beat /v1/.
	sort.Slice(mounted, func(i, j int) bool {
		if len(mounted[i].spec.Prefix) != len(mounted[j].spec.Prefix) {
			return len(mounted[i].spec.Prefix) > len(mounted[j].spec.Prefix)
		}
		if mounted[i].spec.Prefix != mounted[j].spec.Prefix {
			return mounted[i].spec.Prefix < mounted[j].spec.Prefix
		}
		return mounted[i].spec.ProviderID < mounted[j].spec.ProviderID
	})
	s.routesPtr.Store(&mounted)
	s.llmCache.replace(make(map[string]string))
}

func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil {
		return nil
	}
	rc := s.cfgPtr.Load()
	ln, err := net.Listen("tcp", rc.listenAddr)
	if err != nil {
		return fmt.Errorf("gateway listen %s: %w", rc.listenAddr, err)
	}
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.ln = ln
	s.srv = srv
	s.addr = ln.Addr().String()
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

func (s *Server) ListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addr != "" {
		return s.addr
	}
	if rc := s.cfgPtr.Load(); rc != nil {
		return rc.listenAddr
	}
	return ""
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	srv := s.srv
	s.srv = nil
	s.ln = nil
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Shutdown(ctx)
}

// Handler exposes the full 6-layer HTTP middleware pipeline (also used directly in httptest).
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serveHTTP)
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rc := s.cfgPtr.Load()

	sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	redactedPath := r.URL.Path

	remoteAddr, ok := extractRemoteIP(r.RemoteAddr)
	remoteStr := r.RemoteAddr
	if ok {
		remoteStr = remoteAddr.String()
	}

	defer func() {
		if s.bridge != nil {
			s.bridge.AuditLog(remoteStr, r.Method, redactedPath, sr.status, time.Since(start))
		}
	}()

	// Layer 1: LAN IP Whitelist (strictly based on RemoteAddr, never X-Forwarded-For).
	if !ok || !ipAllowed(remoteAddr, rc.allowedPrefixes) {
		writeJSONError(sr, http.StatusForbidden, "ip_not_allowed", "forbidden", "来源 IP 不在局域网白名单内")
		return
	}

	// Health endpoint bypasses auth and 503-error-body replacement, returning structured status JSON.
	if r.URL.Path == "/health" {
		s.handleHealth(sr, r)
		return
	}

	// Layer 2: Global node state gate (<1ms fast-fail 503 in DND / ShuttingDown / Initializing).
	if s.bridge != nil {
		st := s.bridge.NodeStateString()
		if st != "ready" {
			sr.Header().Set("Retry-After", "300")
			sr.Header().Set("X-Node-Status", st)
			msg := "Windows compute node is currently unavailable. Fallback or retry later."
			if st == "dnd" {
				msg = "Windows compute node is currently in Do Not Disturb mode. Fallback or retry later."
			} else if st == "shutting_down" {
				msg = "Windows compute node is shutting down. Fallback or retry later."
			}
			writeJSONError(sr, http.StatusServiceUnavailable, "node_unavailable", st, msg)
			return
		}
	}

	// Layer 3: Longest-prefix dynamic route lookup (supports multiple backends sharing /v1/).
	matchedRoutes := s.matchRoutes(r.URL.Path)
	if len(matchedRoutes) == 0 {
		writeJSONError(sr, http.StatusNotFound, "route_not_found", "", "未找到匹配的算力引擎路由或引擎未启用")
		return
	}
	route := matchedRoutes[0]

	// Layer 4: Constant-time dynamic authentication (Bearer Token or Path Key).
	switch route.spec.Auth {
	case providers.AuthBearerToken:
		if !validateBearerToken(r, rc.bearerToken) {
			sr.Header().Set("WWW-Authenticate", `Bearer realm="tide-node"`)
			writeJSONError(sr, http.StatusUnauthorized, "unauthorized", "", "Bearer Token 缺失或无效")
			return
		}
	case providers.AuthPathKey:
		strip := route.spec.StripPrefix
		if strip == "" {
			strip = strings.TrimRight(route.spec.Prefix, "/")
		}
		upstreamPath, redPath, valid := validateAndStripPathKey(r.URL.Path, strip, rc.immichPathKey)
		redactedPath = redPath
		if !valid {
			writeJSONError(sr, http.StatusUnauthorized, "unauthorized", "", "Immich 路径密钥无效")
			return
		}
		r = r.WithContext(withRewrittenPath(r.Context(), upstreamPath))
	case providers.AuthNone:
		// Allowed by LAN CIDR whitelist alone.
	}

	// Layer 5: GPU Concurrency Semaphore (CPU providers & lightweight metadata/health GET probes bypass).
	if route.spec.Resource == providers.ResourceGPU && !isMetadataReadRequest(r) {
		timer := time.NewTimer(rc.gpuQueueTimeout)
		select {
		case rc.gpuSem <- struct{}{}:
			timer.Stop()
			defer func() { <-rc.gpuSem }()
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-timer.C:
			retrySec := max(1, int(rc.gpuQueueTimeout.Seconds()))
			sr.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSONError(sr, http.StatusTooManyRequests, "gpu_busy", "concurrency_limit", "GPU 并发队列已满，请稍后重试")
			return
		}
	}

	// Layer 6: Reverse proxy (with unified model-aware /v1/ dispatch, on-demand loading & SSE zero-buffer flush).
	if route.spec.Prefix == "/v1/" {
		s.serveUnifiedV1(sr, r, matchedRoutes)
		return
	}
	route.proxy.ServeHTTP(sr, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if s.bridge == nil {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Node-Status", "ready")
		_, _ = w.Write([]byte(`{"status":"ready","accepting_gpu_jobs":false}`))
		return
	}
	st, payload := s.bridge.HealthJSON(r.Context())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Node-Status", st)
	if st != "ready" {
		w.Header().Set("Retry-After", "300")
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) matchRoutes(path string) []mountedRoute {
	routes := *s.routesPtr.Load()
	var matched []mountedRoute
	matchedPrefix := ""
	for _, rt := range routes {
		pref := rt.spec.Prefix
		if matchedPrefix != "" && pref != matchedPrefix {
			break
		}
		hit := false
		if strings.HasSuffix(pref, "/") {
			hit = strings.HasPrefix(path, pref) || path == strings.TrimSuffix(pref, "/")
		} else {
			hit = path == pref || strings.HasPrefix(path, pref+"/")
		}
		if hit {
			matchedPrefix = pref
			matched = append(matched, rt)
		}
	}
	return matched
}

// isMetadataReadRequest identifies lightweight read-only discovery/health endpoints
// that must never block behind long-running GPU inference jobs.
func isMetadataReadRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	p := strings.TrimRight(r.URL.Path, "/")
	return p == "/v1/models" ||
		p == "/v1/systemone/models" ||
		strings.HasSuffix(p, "/health") ||
		strings.HasSuffix(p, "/ping")
}
