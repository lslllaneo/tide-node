package gateway

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"tide-node/internal/providers"
)

func newRouteProxy(spec providers.RouteSpec, customTransport http.RoundTripper) *httputil.ReverseProxy {
	target := spec.Upstream
	transport := customTransport
	if transport == nil {
		transport = &http.Transport{
			MaxIdleConns:          64,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 0, // Allow long LLM first-token generation & SSE streams.
		}
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host

			// If middleware already computed a stripped path (e.g. AuthPathKey), apply it.
			if rewritten, ok := rewrittenPathFromContext(pr.In.Context()); ok {
				pr.Out.URL.Path = joinTargetPath(target.Path, rewritten)
				pr.Out.URL.RawPath = ""
				return
			}

			if spec.StripPrefix != "" && strings.HasPrefix(pr.In.URL.Path, spec.StripPrefix) {
				trimmed := strings.TrimPrefix(pr.In.URL.Path, spec.StripPrefix)
				if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
					trimmed = "/" + trimmed
				}
				pr.Out.URL.Path = joinTargetPath(target.Path, trimmed)
				pr.Out.URL.RawPath = ""
			}
		},
		Transport: transport,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSONError(w, http.StatusBadGateway, "upstream_unavailable", "", fmt.Sprintf("底层引擎 %s 不可用: %v", spec.ProviderID, err))
		},
	}
	if spec.SupportSSE {
		// Flush immediately for OpenAI SSE chunk streaming.
		proxy.FlushInterval = -1
	}
	return proxy
}

func joinTargetPath(basePath, reqPath string) string {
	if basePath == "" || basePath == "/" {
		if reqPath == "" {
			return "/"
		}
		if !strings.HasPrefix(reqPath, "/") {
			return "/" + reqPath
		}
		return reqPath
	}
	return strings.TrimRight(basePath, "/") + "/" + strings.TrimLeft(reqPath, "/")
}

func writeJSONError(w http.ResponseWriter, status int, code, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	errObj := map[string]any{
		"code":    code,
		"message": message,
	}
	if reason != "" {
		errObj["reason"] = reason
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": errObj,
	})
}

func cloneURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	cp := *u
	return &cp
}
