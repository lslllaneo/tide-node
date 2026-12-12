package gateway

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type ctxKey int

const (
	ctxKeyRewrittenPath ctxKey = iota + 1
	ctxKeyRedactedPath
)

func withRewrittenPath(ctx context.Context, p string) context.Context {
	return context.WithValue(ctx, ctxKeyRewrittenPath, p)
}

func rewrittenPathFromContext(ctx context.Context) (string, bool) {
	v, ok := ctx.Value(ctxKeyRewrittenPath).(string)
	return v, ok
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// Flush preserves http.Flusher so SSE streaming works through the audit middleware.
func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController access the underlying ResponseWriter.
func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func parseCIDRs(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if p, err := netip.ParsePrefix(raw); err == nil {
			out = append(out, p)
			continue
		}
		if addr, err := netip.ParseAddr(raw); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out
}

func extractRemoteIP(remoteAddr string) (netip.Addr, bool) {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	// Strip IPv6 zone identifier if any.
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func ipAllowed(addr netip.Addr, prefixes []netip.Prefix) bool {
	if !addr.IsValid() {
		return false
	}
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func validateBearerToken(r *http.Request, expected string) bool {
	if expected == "" {
		return false
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return false
	}
	got := strings.TrimSpace(auth[7:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

// validateAndStripPathKey validates /{stripPrefix}/{path_key}[/rest...] in constant time
// and returns (upstreamPath, redactedAuditPath, ok).
func validateAndStripPathKey(reqPath, stripPrefix, expectedKey string) (string, string, bool) {
	if expectedKey == "" {
		return "", reqPath, false
	}
	prefix := strings.TrimRight(stripPrefix, "/")
	if !strings.HasPrefix(reqPath, prefix+"/") {
		return "", reqPath, false
	}
	remainder := strings.TrimPrefix(reqPath, prefix+"/")
	keySeg, rest, hasRest := strings.Cut(remainder, "/")

	redacted := prefix + "/***"
	if hasRest {
		redacted += "/" + rest
	}
	if subtle.ConstantTimeCompare([]byte(keySeg), []byte(expectedKey)) != 1 {
		return "", redacted, false
	}
	upstreamPath := "/"
	if hasRest && rest != "" {
		upstreamPath = "/" + rest
	}
	return upstreamPath, redacted, true
}
