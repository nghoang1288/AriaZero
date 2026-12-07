package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestWebHandlerCacheHeadersAndFallbacks(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":        {Data: []byte("<html><body>AriaZero</body></html>")},
		"assets/app-123.js": {Data: []byte("console.log('ok');")},
	}
	h := newHandlerFromFS(fsys)

	// /config.js must return 404
	recCfg := httptest.NewRecorder()
	h.ServeHTTP(recCfg, httptest.NewRequest(http.MethodGet, "/config.js", nil))
	if recCfg.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for /config.js, got %d", recCfg.Code)
	}

	// Missing asset under /assets/ must return 404 (not SPA fallback)
	recMissingAsset := httptest.NewRecorder()
	h.ServeHTTP(recMissingAsset, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if recMissingAsset.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing asset, got %d", recMissingAsset.Code)
	}

	// Existing asset gets immutable cache
	recAsset := httptest.NewRecorder()
	h.ServeHTTP(recAsset, httptest.NewRequest(http.MethodGet, "/assets/app-123.js", nil))
	if recAsset.Code != http.StatusOK || !strings.Contains(recAsset.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("unexpected asset response: code=%d cache=%q", recAsset.Code, recAsset.Header().Get("Cache-Control"))
	}

	// SPA route falls back to index.html with no-cache
	recSPA := httptest.NewRecorder()
	h.ServeHTTP(recSPA, httptest.NewRequest(http.MethodGet, "/downloads", nil))
	if recSPA.Code != http.StatusOK || recSPA.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(recSPA.Body.String(), "AriaZero") {
		t.Fatalf("unexpected SPA fallback response: code=%d cache=%q body=%q", recSPA.Code, recSPA.Header().Get("Cache-Control"), recSPA.Body.String())
	}
}
