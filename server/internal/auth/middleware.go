package auth

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
)

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap allows http.ResponseController / websocket hijacking to access the underlying ResponseWriter.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// RecoverMiddleware catches panics in HTTP handlers and returns 500 without crashing the server.
func RecoverMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				logger.Error("panic recovered in HTTP handler",
					"panic", rec,
					"path", r.URL.Path,
					"stack", string(debug.Stack()),
				)
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// AccessLogMiddleware logs structured request summaries via slog.
func AccessLogMiddleware(logger *slog.Logger, m *Manager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/api/health" && rec.status < 400 {
			return
		}
		logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"ip", ClientIP(r, m.cfg.TrustedProxies),
		)
	})
}

// SecurityHeadersMiddleware attaches defensive security headers and per-request CSP to all responses.
func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", BuildCSP(r.Host))
		next.ServeHTTP(w, r)
	})
}

// BuildCSP builds the per-request Content-Security-Policy header value per PLAN-v1 Bổ sung #1 C4.
func BuildCSP(host string) string {
	connectSrc := "'self'"
	if safeHost, ok := sanitizeHostForCSP(host); ok {
		connectSrc = fmt.Sprintf("'self' ws://%s wss://%s", safeHost, safeHost)
	}
	return fmt.Sprintf(
		"default-src 'self'; img-src 'self' data: blob: https:; style-src 'self' 'unsafe-inline'; font-src 'self'; connect-src %s; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
		connectSrc,
	)
}

func sanitizeHostForCSP(host string) (string, bool) {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" || len(trimmed) > 255 {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		switch {
		case isAlpha || isDigit || c == '.' || c == '-' || c == ':' || c == '[' || c == ']':
		default:
			return "", false
		}
	}
	return trimmed, true
}

// RequireOriginMiddleware enforces CSRF/CSWSH Origin verification on mutating methods and WebSocket upgrades.
func (m *Manager) RequireOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if needsOriginCheck(r) && !m.isAllowedOrigin(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origin not allowed"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAuthMiddleware protects routes that require an authenticated session.
func (m *Manager) RequireAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := m.AuthenticateAndRefresh(w, r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "Unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func needsOriginCheck(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

func (m *Manager) isAllowedOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}

	reqHost := strings.ToLower(strings.TrimSpace(r.Host))
	originHost := strings.ToLower(u.Host)
	if reqHost != "" && originHost == reqHost {
		return true
	}

	normalizedOrigin := strings.ToLower(u.Scheme) + "://" + originHost
	for _, allowed := range m.cfg.AllowedOrigins {
		if normalizedOrigin == allowed {
			return true
		}
	}
	return false
}
