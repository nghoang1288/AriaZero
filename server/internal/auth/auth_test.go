package auth

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nghoang1288/AriaZero/server/internal/config"
	"github.com/nghoang1288/AriaZero/server/internal/store"
)

func newTestAuthManager(t *testing.T, mutateCfg func(*config.Config)) (*Manager, *store.Store) {
	t.Helper()
	tmp := t.TempDir()
	cfg := &config.Config{
		Port:         8080,
		Username:     "admin",
		Password:     "test-password-123",
		SessionTTL:   time.Hour,
		CookieSecure: "auto",
		ConfigDir:    tmp,
		DownloadDir:  tmp,
	}
	if mutateCfg != nil {
		mutateCfg(cfg)
	}
	st, err := store.Open(filepath.Join(tmp, "ariazero", "ariazero.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	mgr, err := NewManager(cfg, st, logger)
	if err != nil {
		t.Fatalf("new auth manager: %v", err)
	}
	return mgr, st
}

func TestLoginRateLimitAndCookieFlags(t *testing.T) {
	mgr, _ := newTestAuthManager(t, func(c *config.Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	})

	handler := mgr.RequireOriginMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
			mgr.HandleLogin(w, r)
		case "/api/auth/me":
			mgr.HandleMe(w, r)
		case "/api/protected":
			mgr.RequireAuthMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(w, r)
		}
	}))

	// 1-4 wrong passwords -> 401; 5th -> 429 with Retry-After
	for i := 1; i <= 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "http://example.local/api/auth/login", strings.NewReader(`{"username":"admin","password":"wrong"}`))
		req.RemoteAddr = "203.0.113.10:12345"
		req.Host = "example.local"
		req.Header.Set("Origin", "http://example.local")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if i < 5 && rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, rec.Code)
		}
		if i == 5 {
			if rec.Code != http.StatusTooManyRequests {
				t.Fatalf("attempt 5: expected 429, got %d", rec.Code)
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429")
			}
		}
	}

	// Subsequent attempt even with right password from same IP -> still 429
	reqBlocked := httptest.NewRequest(http.MethodPost, "http://example.local/api/auth/login", strings.NewReader(`{"username":"admin","password":"test-password-123"}`))
	reqBlocked.RemoteAddr = "203.0.113.10:12346"
	reqBlocked.Host = "example.local"
	reqBlocked.Header.Set("Origin", "http://example.local")
	recBlocked := httptest.NewRecorder()
	handler.ServeHTTP(recBlocked, reqBlocked)
	if recBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 while locked out, got %d", recBlocked.Code)
	}

	// Valid login from another IP behind trusted proxy over HTTPS -> Secure cookie flag set
	reqOK := httptest.NewRequest(http.MethodPost, "https://example.local/api/auth/login", strings.NewReader(`{"username":"admin","password":"test-password-123"}`))
	reqOK.RemoteAddr = "10.0.0.5:4444"
	reqOK.Host = "example.local"
	reqOK.Header.Set("Origin", "https://example.local")
	reqOK.Header.Set("X-Forwarded-For", "198.51.100.7")
	reqOK.Header.Set("X-Forwarded-Proto", "https")
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid login, got %d: %s", recOK.Code, recOK.Body.String())
	}

	cookies := recOK.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected 1 session cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != SessionCookieName || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || !c.Secure || c.Path != "/" {
		t.Fatalf("unexpected cookie attributes: %+v", c)
	}

	// Direct TLS without proxy also sets Secure; plain HTTP without TLS sets Secure=false
	reqPlain := httptest.NewRequest(http.MethodPost, "http://example.local/api/auth/login", strings.NewReader(`{"username":"admin","password":"test-password-123"}`))
	reqPlain.RemoteAddr = "198.51.100.8:5555"
	reqPlain.Host = "example.local"
	reqPlain.Header.Set("Origin", "http://example.local")
	recPlain := httptest.NewRecorder()
	handler.ServeHTTP(recPlain, reqPlain)
	if recPlain.Result().Cookies()[0].Secure {
		t.Fatalf("expected Secure=false on plain HTTP")
	}

	reqTLS := httptest.NewRequest(http.MethodPost, "https://example.local/api/auth/login", nil)
	reqTLS.TLS = &tls.ConnectionState{}
	if !mgr.shouldUseSecureCookie(reqTLS) {
		t.Fatalf("expected Secure=true when r.TLS is non-nil")
	}
}

func TestSessionExpiryAndSlidingRenewal(t *testing.T) {
	mgr, _ := newTestAuthManager(t, func(c *config.Config) {
		c.SessionTTL = 10 * time.Minute
	})
	current := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time { return current }

	req := httptest.NewRequest(http.MethodPost, "http://example.local/api/auth/login", strings.NewReader(`{"username":"admin","password":"test-password-123"}`))
	req.RemoteAddr = "198.51.100.1:1111"
	req.Host = "example.local"
	req.Header.Set("Origin", "http://example.local")
	rec := httptest.NewRecorder()
	mgr.HandleLogin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d", rec.Code)
	}
	sessCookie := rec.Result().Cookies()[0]

	// Advance 6 minutes (> half of 10m TTL) -> should renew cookie
	current = current.Add(6 * time.Minute)
	meReq := httptest.NewRequest(http.MethodGet, "http://example.local/api/auth/me", nil)
	meReq.AddCookie(sessCookie)
	meRec := httptest.NewRecorder()
	mgr.HandleMe(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("me failed: %d", meRec.Code)
	}
	if len(meRec.Result().Cookies()) == 0 {
		t.Fatalf("expected sliding renewal to set refreshed cookie")
	}

	// Advance 11 minutes past renewal -> session expired
	current = current.Add(11 * time.Minute)
	expReq := httptest.NewRequest(http.MethodGet, "http://example.local/api/auth/me", nil)
	expReq.AddCookie(sessCookie)
	expRec := httptest.NewRecorder()
	mgr.HandleMe(expRec, expReq)

	var meBody struct {
		Authenticated bool `json:"authenticated"`
	}
	if err := json.Unmarshal(expRec.Body.Bytes(), &meBody); err != nil {
		t.Fatalf("decode me response: %v", err)
	}
	if meBody.Authenticated {
		t.Fatalf("expected expired session to be rejected")
	}
}

func TestOriginCSRFAndCSWSH(t *testing.T) {
	mgr, _ := newTestAuthManager(t, func(c *config.Config) {
		c.AllowedOrigins = []string{"http://localhost:5173"}
	})

	h := mgr.RequireOriginMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// POST with evil Origin -> 403
	reqBad := httptest.NewRequest(http.MethodPost, "http://example.local/jsonrpc", nil)
	reqBad.Host = "example.local"
	reqBad.Header.Set("Origin", "http://evil.example")
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign POST origin, got %d", recBad.Code)
	}

	// WebSocket upgrade with evil Origin -> 403
	reqWSBad := httptest.NewRequest(http.MethodGet, "http://example.local/jsonrpc", nil)
	reqWSBad.Host = "example.local"
	reqWSBad.Header.Set("Connection", "Upgrade")
	reqWSBad.Header.Set("Upgrade", "websocket")
	reqWSBad.Header.Set("Origin", "http://evil.example")
	recWSBad := httptest.NewRecorder()
	h.ServeHTTP(recWSBad, reqWSBad)
	if recWSBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign WS origin, got %d", recWSBad.Code)
	}

	// WebSocket upgrade with allowed dev origin -> 200
	reqWSAllowed := httptest.NewRequest(http.MethodGet, "http://example.local:8080/jsonrpc", nil)
	reqWSAllowed.Host = "example.local:8080"
	reqWSAllowed.Header.Set("Connection", "Upgrade")
	reqWSAllowed.Header.Set("Upgrade", "websocket")
	reqWSAllowed.Header.Set("Origin", "http://localhost:5173")
	recWSAllowed := httptest.NewRecorder()
	h.ServeHTTP(recWSAllowed, reqWSAllowed)
	if recWSAllowed.Code != http.StatusOK {
		t.Fatalf("expected 200 for allowed WS origin, got %d", recWSAllowed.Code)
	}
}

func TestAutoGeneratedPasswordPersistsInAuthJSON(t *testing.T) {
	mgr, _ := newTestAuthManager(t, func(c *config.Config) {
		c.Password = ""
	})
	authPath := filepath.Join(mgr.cfg.ConfigDir, "ariazero", "auth.json")
	info, err := os.Stat(authPath)
	if err != nil {
		t.Fatalf("expected auth.json to be created: %v", err)
	}
	if len(mgr.passwordHash) == 0 {
		t.Fatalf("expected non-empty passwordHash")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected auth.json mode 0600, got %o", info.Mode().Perm())
	}
}

func TestCSPHeaderSanitization(t *testing.T) {
	csp := BuildCSP("ariazero.local:8080")
	if !strings.Contains(csp, "connect-src 'self' ws://ariazero.local:8080 wss://ariazero.local:8080;") {
		t.Fatalf("unexpected CSP: %s", csp)
	}
	injected := BuildCSP("evil.com; script-src 'unsafe-inline'")
	if strings.Contains(injected, "evil.com") {
		t.Fatalf("expected unsafe Host characters to be rejected in CSP, got %s", injected)
	}
}
