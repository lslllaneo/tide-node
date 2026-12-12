package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxModelPeekBytes = 32 << 20 // 32 MiB cap (supports multimodal base64 image payloads)
	modelCacheTTL     = 15 * time.Second
)

// llmModelCache remembers which /v1/ provider owns which model IDs so chat/completion requests
// route without probing backends on every call.
type llmModelCache struct {
	mu        sync.RWMutex
	updatedAt time.Time
	byModel   map[string]string // lowercased model alias -> providerID
}

func newLLMModelCache() *llmModelCache {
	return &llmModelCache{
		byModel: make(map[string]string),
	}
}

func (c *llmModelCache) lookup(model string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Since(c.updatedAt) > modelCacheTTL {
		return "", false
	}
	for _, key := range modelMatchKeys(model) {
		if provID, ok := c.byModel[key]; ok {
			return provID, true
		}
	}
	return "", false
}

func (c *llmModelCache) replace(entries map[string]string) {
	c.mu.Lock()
	c.byModel = entries
	c.updatedAt = time.Now()
	c.mu.Unlock()
}

// modelMatchKeys generates canonical lowercase lookup aliases for a model identifier
// (e.g. "shinmegamiboson/Qwen4-35B-A3B-LookAtMyQuant-3.5-10.6GB" also matches "--" dir names and short names).
func modelMatchKeys(id string) []string {
	low := strings.ToLower(strings.TrimSpace(id))
	if low == "" {
		return nil
	}
	keys := []string{low}
	if strings.Contains(low, "--") {
		slash := strings.Replace(low, "--", "/", 1)
		keys = append(keys, slash)
		if _, after, ok := strings.Cut(low, "--"); ok && after != "" {
			keys = append(keys, after)
		}
	}
	if _, after, ok := strings.Cut(low, "/"); ok && after != "" {
		keys = append(keys, after)
		keys = append(keys, strings.Replace(low, "/", "--", 1))
	}
	return keys
}

// serveUnifiedV1 multiplexes LLM providers sharing Prefix "/v1/" (e.g. Ollama + LookAtMyQuant)
// behind a single OpenAI-compatible base URL:
//   - GET /v1/models aggregates all live and on-disk models across enabled /v1/ backends.
//   - POST /v1/* inspects the JSON "model" field, routes to the owning backend, and triggers
//     transparent on-demand model switching (for single-active-model engines like LookAtMyQuant).
func (s *Server) serveUnifiedV1(w http.ResponseWriter, r *http.Request, routes []mountedRoute) {
	if len(routes) == 0 {
		writeJSONError(w, http.StatusNotFound, "route_not_found", "", "未找到可用的大模型引擎")
		return
	}

	// Unified OpenAI model listing across all enabled /v1/ LLM engines
	if r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || r.URL.Path == "/v1/models/") {
		s.handleAggregatedModels(w, r, routes)
		return
	}

	// Inspect JSON body for "model" field (restoring r.Body transparently for the upstream proxy)
	var requestedModel string
	if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut) {
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, maxModelPeekBytes))
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
		r.ContentLength = int64(len(bodyBytes))
		if err == nil && len(bodyBytes) > 0 {
			var probe struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(bodyBytes, &probe) == nil {
				requestedModel = strings.TrimSpace(probe.Model)
			}
		}
	}

	target := s.pickLLMRoute(r.Context(), requestedModel, routes)

	// Enforce explicit per-model exposure whitelist and transparent on-demand loading.
	if requestedModel != "" {
		if lb, ok := s.bridge.(LLMModelBridge); ok {
			if !lb.IsLLMModelExposed(target.spec.ProviderID, requestedModel) {
				// Check if another mounted /v1/ backend explicitly exposes this model.
				foundExposed := false
				for _, rt := range routes {
					if lb.IsLLMModelExposed(rt.spec.ProviderID, requestedModel) {
						target = rt
						foundExposed = true
						break
					}
				}
				if !foundExposed {
					writeJSONError(w, http.StatusForbidden, "model_not_enabled", target.spec.ProviderID,
						`模型 "`+requestedModel+`" 未开启对外服务，请在 Tide Node「模型 -> 已安装」开启该模型`)
					return
				}
			}
			if err := lb.EnsureLLMModelReady(r.Context(), target.spec.ProviderID, requestedModel); err != nil {
				writeJSONError(w, http.StatusBadGateway, "model_load_failed", target.spec.ProviderID, err.Error())
				return
			}
		}
	}

	target.proxy.ServeHTTP(w, r)
}

type openAIModelList struct {
	Object string           `json:"object"`
	Data   []map[string]any `json:"data"`
}

func (s *Server) fetchBackendModels(ctx context.Context, rt mountedRoute) ([]map[string]any, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	targetURL := cloneURL(rt.spec.Upstream)
	targetURL.Path = joinTargetPath(targetURL.Path, "/v1/models")

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL.String(), nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: s.getTransport(),
		Timeout:   2500 * time.Millisecond,
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, http.ErrHandlerTimeout
	}
	var list openAIModelList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list.Data, nil
}

func (s *Server) refreshModelCache(ctx context.Context, routes []mountedRoute) ([]map[string]any, int) {
	type res struct {
		providerID string
		models     []map[string]any
		err        error
	}
	ch := make(chan res, len(routes))
	var wg sync.WaitGroup
	for _, rt := range routes {
		wg.Add(1)
		go func(route mountedRoute) {
			defer wg.Done()
			models, err := s.fetchBackendModels(ctx, route)
			ch <- res{providerID: route.spec.ProviderID, models: models, err: err}
		}(rt)
	}
	wg.Wait()
	close(ch)

	cacheMap := make(map[string]string)
	seen := make(map[string]bool)
	merged := make([]map[string]any, 0)
	onlineBackends := 0

	// Preserve deterministic order matching routes slice
	byProv := make(map[string]res, len(routes))
	for r := range ch {
		byProv[r.providerID] = r
	}
	lb, hasLocalBridge := s.bridge.(LLMModelBridge)

	for _, rt := range routes {
		if r, ok := byProv[rt.spec.ProviderID]; ok && r.err == nil {
			onlineBackends++
			for _, m := range r.models {
				id, _ := m["id"].(string)
				id = strings.TrimSpace(id)
				if id == "" {
					continue
				}
				if hasLocalBridge && !lb.IsLLMModelExposed(rt.spec.ProviderID, id) {
					continue
				}
				for _, k := range modelMatchKeys(id) {
					if _, exists := cacheMap[k]; !exists {
						cacheMap[k] = r.providerID
					}
				}
				lowID := strings.ToLower(id)
				if seen[lowID] {
					continue
				}
				seen[lowID] = true
				if _, hasOwner := m["owned_by"]; !hasOwner {
					m["owned_by"] = r.providerID
				}
				merged = append(merged, m)
			}
		}

		// Merge locally downloaded exposed on-demand models (e.g. LookAtMyQuant repos)
		// so /v1/models lists every user-enabled model consistently across engines.
		if hasLocalBridge {
			for _, localID := range lb.LocalLLMModels(ctx, rt.spec.ProviderID) {
				id := strings.TrimSpace(localID)
				if id == "" || !lb.IsLLMModelExposed(rt.spec.ProviderID, id) {
					continue
				}
				for _, k := range modelMatchKeys(id) {
					if _, exists := cacheMap[k]; !exists {
						cacheMap[k] = rt.spec.ProviderID
					}
				}
				lowID := strings.ToLower(id)
				if seen[lowID] {
					continue
				}
				seen[lowID] = true
				merged = append(merged, map[string]any{
					"id":       id,
					"object":   "model",
					"owned_by": rt.spec.ProviderID,
				})
			}
		}
	}

	s.llmCache.replace(cacheMap)
	return merged, onlineBackends
}

func (s *Server) handleAggregatedModels(w http.ResponseWriter, r *http.Request, routes []mountedRoute) {
	merged, onlineBackends := s.refreshModelCache(r.Context(), routes)
	if onlineBackends == 0 && len(merged) == 0 {
		writeJSONError(w, http.StatusBadGateway, "upstream_unavailable", "", "所有底层大模型引擎当前均未就绪")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(openAIModelList{
		Object: "list",
		Data:   merged,
	})
}

func (s *Server) pickLLMRoute(ctx context.Context, model string, routes []mountedRoute) mountedRoute {
	findByID := func(id string) (mountedRoute, bool) {
		for _, rt := range routes {
			if rt.spec.ProviderID == id {
				return rt, true
			}
		}
		return mountedRoute{}, false
	}

	if model != "" {
		// 1. Fast path: check in-memory model->provider cache
		if provID, ok := s.llmCache.lookup(model); ok {
			if rt, found := findByID(provID); found {
				return rt
			}
		}

		// 2. Refresh live /v1/models from backends on cache miss
		s.refreshModelCache(ctx, routes)
		if provID, ok := s.llmCache.lookup(model); ok {
			if rt, found := findByID(provID); found {
				return rt
			}
		}

		// 3. Heuristic fallback for LookAtMyQuant model IDs even if engine is cold-starting
		low := strings.ToLower(model)
		if strings.Contains(low, "lookatmyquant") || strings.Contains(low, "-lamq") || strings.Contains(low, "_lamq") {
			if rt, found := findByID("lamq"); found {
				return rt
			}
		}
	}

	// Default fallback: prefer Ollama when enabled, otherwise first /v1/ backend
	if rt, found := findByID("ollama"); found {
		return rt
	}
	return routes[0]
}
