package rpcproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/nghoang1288/AriaZero/server/internal/auth"
	"github.com/nghoang1288/AriaZero/server/internal/config"
	"github.com/nghoang1288/AriaZero/server/internal/store"
)

func TestHTTPProxyRejectsGETAndForwardsPOST(t *testing.T) {
	var seenBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seenBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"version":"1.37.0"}}`))
	}))
	defer upstream.Close()

	u, _ := url.Parse(upstream.URL)
	_, portStr, _ := net.SplitHostPort(u.Host)
	port, _ := strconv.Atoi(portStr)

	proxy := NewProxy(port, "topsecret", "/downloads", nil, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	// GET without Upgrade -> 405
	reqGet := httptest.NewRequest(http.MethodGet, "http://example.local/jsonrpc?method=aria2.getVersion", nil)
	recGet := httptest.NewRecorder()
	proxy.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on GET /jsonrpc, got %d", recGet.Code)
	}

	// POST valid -> injects token and forwards
	reqPost := httptest.NewRequest(http.MethodPost, "http://example.local/jsonrpc", strings.NewReader(`{"jsonrpc":"2.0","id":"1","method":"aria2.getVersion","params":[]}`))
	recPost := httptest.NewRecorder()
	proxy.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /jsonrpc, got %d", recPost.Code)
	}
	if !strings.Contains(seenBody, "token:topsecret") {
		t.Fatalf("expected server token injected into upstream body, got %s", seenBody)
	}
}

func TestWebSocketProxyCloseCodesAndForwarding(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))

	// 1. Upstream aria2 down -> client closed with 1011
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	downProxy := NewProxy(deadPort, "topsecret", "/downloads", nil, logger)
	srvDown := httptest.NewServer(downProxy)
	defer srvDown.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(srvDown.URL, "http")
	c1, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial downProxy: %v", err)
	}
	_, _, err = c1.Read(ctx)
	if status := websocket.CloseStatus(err); status != websocket.StatusInternalError {
		t.Fatalf("expected WS close status 1011 when aria2 down, got %d (err=%v)", status, err)
	}
	_ = c1.CloseNow()

	// 2. Session invalidated -> client closed with 4401
	tmp := t.TempDir()
	cfg := &config.Config{
		Port:         8080,
		Username:     "admin",
		Password:     "pass123",
		SessionTTL:   time.Hour,
		CookieSecure: "false",
		ConfigDir:    tmp,
		DownloadDir:  "/downloads",
	}
	st, err := store.Open(filepath.Join(tmp, "ariazero", "ariazero.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()
	authMgr, err := auth.NewManager(cfg, st, logger)
	if err != nil {
		t.Fatalf("auth manager: %v", err)
	}

	upstreamWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = up.CloseNow() }()
		for {
			mt, data, err := up.Read(r.Context())
			if err != nil {
				return
			}
			_ = up.Write(r.Context(), mt, data)
		}
	}))
	defer upstreamWS.Close()

	upURL, _ := url.Parse(upstreamWS.URL)
	_, upPortStr, _ := net.SplitHostPort(upURL.Host)
	upPort, _ := strconv.Atoi(upPortStr)

	proxy := NewProxy(upPort, "topsecret", "/downloads", authMgr, logger)
	proxy.sessionCheck = 40 * time.Millisecond

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", authMgr.HandleLogin)
	mux.HandleFunc("POST /api/auth/logout", authMgr.HandleLogout)
	mux.Handle("/jsonrpc", authMgr.RequireAuthMiddleware(proxy))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Login to get session cookie
	loginResp, err := http.Post(srv.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"pass123"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: resp=%v err=%v", loginResp, err)
	}
	cookies := loginResp.Cookies()
	_ = loginResp.Body.Close()

	hdr := http.Header{}
	hdr.Set("Cookie", cookies[0].Name+"="+cookies[0].Value)
	c2, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/jsonrpc", &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatalf("dial authenticated WS: %v", err)
	}
	defer func() { _ = c2.CloseNow() }()

	// Send one message and verify token was injected when echoed back
	if err := c2.Write(ctx, websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"1","method":"aria2.getVersion","params":[]}`)); err != nil {
		t.Fatalf("write WS: %v", err)
	}
	_, echoed, err := c2.Read(ctx)
	if err != nil {
		t.Fatalf("read WS echo: %v", err)
	}
	var echoedObj struct {
		Params []string `json:"params"`
	}
	if err := json.Unmarshal(echoed, &echoedObj); err != nil || len(echoedObj.Params) != 1 || echoedObj.Params[0] != "token:topsecret" {
		t.Fatalf("expected echoed token:topsecret, got %s", echoed)
	}

	// Logout to invalidate session -> WS should close with 4401
	logoutReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/auth/logout", nil)
	logoutReq.AddCookie(cookies[0])
	logoutResp, err := http.DefaultClient.Do(logoutReq)
	if err != nil || logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout failed: %v", err)
	}
	_ = logoutResp.Body.Close()

	_, _, err = c2.Read(ctx)
	if status := websocket.CloseStatus(err); status != wsCloseSessionExp {
		t.Fatalf("expected WS close status 4401 after logout, got %d (err=%v)", status, err)
	}
}
