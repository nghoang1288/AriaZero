package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/nghoang1288/AriaZero/server/internal/config"
)

type fakeStatus bool

func (f fakeStatus) IsUp() bool { return bool(f) }

func newTestGateway(t *testing.T, upstream http.HandlerFunc) (*LegacyGateway, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(upstream)
	t.Cleanup(srv.Close)

	u, _ := url.Parse(srv.URL)
	_, portStr, _ := net.SplitHostPort(u.Host)
	port, _ := strconv.Atoi(portStr)

	cfg := &config.Config{
		LegacyAPIPort: port,
		DownloadDir:   "/downloads",
		JackettURL:    "http://jackett:9117",
	}
	gw, err := NewLegacyGateway(cfg, "internal-secret-xyz", slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	return gw, srv
}

func TestHandlersHealthAndConfig(t *testing.T) {
	h := NewHandlers("1.0.0", "http://jackett:9117", "https://jackett.example.com", fakeStatus(true), fakeStatus(false))

	recHealth := httptest.NewRecorder()
	h.HandleHealth(recHealth, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if recHealth.Code != http.StatusOK {
		t.Fatalf("health status: %d", recHealth.Code)
	}
	var health map[string]string
	if err := json.Unmarshal(recHealth.Body.Bytes(), &health); err != nil {
		t.Fatalf("unmarshal health: %v", err)
	}
	if health["status"] != "ok" || health["aria2"] != "up" || health["legacyApi"] != "down" {
		t.Fatalf("unexpected health body: %+v", health)
	}

	recCfg := httptest.NewRecorder()
	h.HandleConfig(recCfg, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var cfgResp struct {
		Version          string          `json:"version"`
		Features         map[string]bool `json:"features"`
		JackettPublicURL string          `json:"jackettPublicUrl"`
	}
	if err := json.Unmarshal(recCfg.Body.Bytes(), &cfgResp); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if cfgResp.Version != "1.0.0" || !cfgResp.Features["search"] || cfgResp.JackettPublicURL != "https://jackett.example.com" {
		t.Fatalf("unexpected config response: %+v", cfgResp)
	}
}

func TestGatewaySSRFAndPathGuards(t *testing.T) {
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	blocked := []string{
		"/api/resolve-torrent?url=" + url.QueryEscape("http://169.254.169.254/latest/meta-data"),
		"/api/resolve-torrent?url=" + url.QueryEscape("http://jackett:9118/dl/test"),
		"/api/resolve-torrent?url=" + url.QueryEscape("http://user@jackett:9117/dl/test"),
		"/api/resolve-torrent?url=" + url.QueryEscape("ftp://jackett:9117/dl/test"),
		"/api/resolve-gdrive?url=" + url.QueryEscape("http://127.0.0.1:8080/secret"),
		"/api/resolve-gdrive?url=" + url.QueryEscape("https://evil.com/file/d/123"),
		"/api/resolve-media-dir?base_dir=" + url.QueryEscape("/etc"),
		"/api/resolve-media-dir?base_dir=" + url.QueryEscape("/downloads/../etc"),
		"/api/resolve-media-dir?base_dir=" + url.QueryEscape("relative/path"),
	}
	for _, target := range blocked {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "198.51.100.1:1000"
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("expected 400 for %s, got %d (%s)", target, rec.Code, rec.Body.String())
		}
	}

	allowed := []string{
		"/api/resolve-torrent?url=" + url.QueryEscape("http://jackett:9117/dl/yts/abc.torrent"),
		"/api/resolve-gdrive?url=" + url.QueryEscape("https://drive.google.com/file/d/123/view"),
		"/api/resolve-gdrive?url=" + url.QueryEscape("https://drive.usercontent.google.com/download?id=123"),
		"/api/resolve-media-dir?base_dir=" + url.QueryEscape("/downloads/Movies"),
	}
	for _, target := range allowed {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "198.51.100.2:1000"
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("expected 200 for %s, got %d (%s)", target, rec.Code, rec.Body.String())
		}
	}
}

func TestGatewayHeaderRewritingBodyLimitAndRateLimit(t *testing.T) {
	var seenAuth string
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"total":100,"used":40,"free":60}`))
	})

	// Strips client Authorization, injects internal Bearer secret, strips Access-Control-* headers
	req := httptest.NewRequest(http.MethodGet, "/api/disk", nil)
	req.RemoteAddr = "198.51.100.9:1111"
	req.Header.Set("Authorization", "Bearer client-spoofed")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if seenAuth != "Bearer internal-secret-xyz" {
		t.Fatalf("expected internal bearer token, got %q", seenAuth)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Access-Control-Allow-Methods") != "" {
		t.Fatalf("expected Access-Control-* headers stripped, got %v", rec.Header())
	}

	// Body > 1 MiB -> 413
	bigBody := bytes.Repeat([]byte("a"), maxLegacyAPIBodyBytes+10)
	reqBig := httptest.NewRequest(http.MethodPost, "/api/settings", bytes.NewReader(bigBody))
	reqBig.RemoteAddr = "198.51.100.9:1112"
	recBig := httptest.NewRecorder()
	gw.ServeHTTP(recBig, reqBig)
	if recBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >1MiB body, got %d", recBig.Code)
	}

	// /api/search burst=5 -> 10 rapid requests must yield 429
	got429 := false
	for i := 0; i < 10; i++ {
		sReq := httptest.NewRequest(http.MethodGet, "/api/search?q=ubuntu", nil)
		sReq.RemoteAddr = "198.51.100.77:1234"
		sRec := httptest.NewRecorder()
		gw.ServeHTTP(sRec, sReq)
		if sRec.Code == http.StatusTooManyRequests {
			got429 = true
			break
		}
		if !strings.Contains(sRec.Body.String(), "total") {
			t.Fatalf("unexpected non-429 response: %d %s", sRec.Code, sRec.Body.String())
		}
	}
	if !got429 {
		t.Fatalf("expected at least one 429 from /api/search rate limiter")
	}
}
