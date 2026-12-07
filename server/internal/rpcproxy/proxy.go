package rpcproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/nghoang1288/AriaZero/server/internal/auth"
)

const (
	maxRPCMessageBytes = 32 << 20
	wsCloseSessionExp  = websocket.StatusCode(4401)
	wsPingInterval     = 25 * time.Second
)

// Proxy handles HTTP and WebSocket JSON-RPC proxying to local aria2c.
type Proxy struct {
	httpEndpoint string
	wsEndpoint   string
	policy       *Policy
	authMgr      *auth.Manager
	httpClient   *http.Client
	logger       *slog.Logger
	sessionCheck time.Duration
}

// NewProxy creates a JSON-RPC proxy targeting http://127.0.0.1:<port>/jsonrpc and ws://127.0.0.1:<port>/jsonrpc.
func NewProxy(aria2Port int, secret, downloadDir string, authMgr *auth.Manager, logger *slog.Logger) *Proxy {
	if logger == nil {
		logger = slog.Default()
	}
	return &Proxy{
		httpEndpoint: fmt.Sprintf("http://127.0.0.1:%d/jsonrpc", aria2Port),
		wsEndpoint:   fmt.Sprintf("ws://127.0.0.1:%d/jsonrpc", aria2Port),
		policy:       NewPolicy(secret, downloadDir),
		authMgr:      authMgr,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		logger:       logger.With("component", "rpcproxy"),
		sessionCheck: wsPingInterval,
	}
}

// ServeHTTP routes HTTP POST /jsonrpc and WebSocket Upgrade GET /jsonrpc, rejecting plain GET with 405.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		p.handleWebSocket(w, r)
		return
	}
	if r.Method == http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	p.handleHTTPPost(w, r)
}

func (p *Proxy) handleHTTPPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRPCMessageBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "Payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	br, err := p.policy.TransformPayload(rawBody)
	if err != nil {
		writeRPCParseError(w, err.Error())
		return
	}

	if br.ForwardCount == 0 {
		out, err := MergeBatchResponses(br, nil)
		if err != nil {
			http.Error(w, "Failed to build response", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(out) == 0 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{}"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(out)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, p.httpEndpoint, bytes.NewReader(br.ForwardBody))
	if err != nil {
		http.Error(w, "Failed to create upstream request", http.StatusBadGateway)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		p.logger.Warn("upstream aria2 HTTP RPC unreachable", "error", err)
		http.Error(w, "aria2 RPC unavailable", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	upBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRPCMessageBytes))
	if err != nil {
		http.Error(w, "Failed to read upstream response", http.StatusBadGateway)
		return
	}

	if br.IsBatch && len(br.LocalErrors) > 0 {
		merged, err := MergeBatchResponses(br, upBody)
		if err != nil {
			http.Error(w, "Failed to merge batch response", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(merged)
		return
	}

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(upBody)
}

func (p *Proxy) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	// Origin & auth have already been validated by middleware; InsecureSkipVerify lets ARIAZERO_ALLOWED_ORIGINS pass.
	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		p.logger.Debug("websocket accept failed", "error", err)
		return
	}
	clientConn.SetReadLimit(maxRPCMessageBytes)

	dialCtx, dialCancel := context.WithTimeout(r.Context(), 5*time.Second)
	upConn, _, err := websocket.Dial(dialCtx, p.wsEndpoint, nil)
	dialCancel()
	if err != nil {
		p.logger.Warn("upstream aria2 WebSocket unavailable", "error", err)
		_ = clientConn.Close(websocket.StatusInternalError, "aria2 unavailable")
		return
	}
	upConn.SetReadLimit(maxRPCMessageBytes)
	defer func() {
		_ = upConn.CloseNow()
		_ = clientConn.CloseNow()
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	writeClient := func(msgType websocket.MessageType, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		wCtx, wCancel := context.WithTimeout(ctx, 10*time.Second)
		defer wCancel()
		return clientConn.Write(wCtx, msgType, data)
	}

	var pendingMu sync.Mutex
	var pendingBatches []*BatchResult

	errCh := make(chan error, 3)

	// 1. Keepalive ping & session validity loop
	go func() {
		interval := p.sessionCheck
		if interval <= 0 {
			interval = wsPingInterval
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if p.authMgr != nil && !p.authMgr.IsSessionValid(ctx, r) {
					_ = clientConn.Close(wsCloseSessionExp, "session expired")
					errCh <- errors.New("session expired")
					return
				}
				pCtx, pCancel := context.WithTimeout(ctx, 5*time.Second)
				err := clientConn.Ping(pCtx)
				pCancel()
				if err != nil {
					errCh <- err
					return
				}
			}
		}
	}()

	// 2. Client -> aria2 pump
	go func() {
		for {
			msgType, data, err := clientConn.Read(ctx)
			if err != nil {
				errCh <- err
				return
			}
			if msgType != websocket.MessageText {
				continue
			}

			br, err := p.policy.TransformPayload(data)
			if err != nil {
				errMsg, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      nil,
					"error":   RPCError{Code: -32700, Message: err.Error()},
				})
				if wErr := writeClient(websocket.MessageText, errMsg); wErr != nil {
					errCh <- wErr
					return
				}
				continue
			}

			if br.ForwardCount == 0 {
				out, err := MergeBatchResponses(br, nil)
				if err == nil && len(out) > 0 {
					if wErr := writeClient(websocket.MessageText, out); wErr != nil {
						errCh <- wErr
						return
					}
				}
				continue
			}

			if br.IsBatch && len(br.LocalErrors) > 0 {
				pendingMu.Lock()
				pendingBatches = append(pendingBatches, br)
				pendingMu.Unlock()
			}

			uCtx, uCancel := context.WithTimeout(ctx, 10*time.Second)
			err = upConn.Write(uCtx, websocket.MessageText, br.ForwardBody)
			uCancel()
			if err != nil {
				_ = clientConn.Close(websocket.StatusInternalError, "aria2 connection error")
				errCh <- err
				return
			}
		}
	}()

	// 3. aria2 -> client pump
	go func() {
		for {
			msgType, data, err := upConn.Read(ctx)
			if err != nil {
				_ = clientConn.Close(websocket.StatusInternalError, "aria2 disconnected")
				errCh <- err
				return
			}

			out := data
			trimmed := bytes.TrimSpace(data)
			if msgType == websocket.MessageText && len(trimmed) > 0 && trimmed[0] == '[' {
				pendingMu.Lock()
				var br *BatchResult
				if len(pendingBatches) > 0 {
					br = pendingBatches[0]
					pendingBatches = pendingBatches[1:]
				}
				pendingMu.Unlock()

				if br != nil {
					if merged, err := MergeBatchResponses(br, data); err == nil {
						out = merged
					}
				}
			}

			if err := writeClient(msgType, out); err != nil {
				errCh <- err
				return
			}
		}
	}()

	<-errCh
	cancel()
}

func writeRPCParseError(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      nil,
		"error":   RPCError{Code: -32600, Message: msg},
	})
}
