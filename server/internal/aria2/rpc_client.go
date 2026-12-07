package aria2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// RPCClient talks to the local aria2c HTTP JSON-RPC endpoint.
type RPCClient struct {
	endpoint   string
	secret     string
	httpClient *http.Client
}

// NewRPCClient constructs an internal JSON-RPC client for aria2c.
func NewRPCClient(port int, secret string) *RPCClient {
	return &RPCClient{
		endpoint: fmt.Sprintf("http://127.0.0.1:%d/jsonrpc", port),
		secret:   secret,
		httpClient: &http.Client{
			Timeout: 5 * time.Second,
		},
	}
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      string `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// GetVersion calls aria2.getVersion to verify RPC readiness.
func (c *RPCClient) GetVersion(ctx context.Context) error {
	return c.call(ctx, "aria2.getVersion")
}

// SaveSession calls aria2.saveSession before shutting down aria2c.
func (c *RPCClient) SaveSession(ctx context.Context) error {
	return c.call(ctx, "aria2.saveSession")
}

func (c *RPCClient) call(ctx context.Context, method string, extraParams ...any) error {
	params := make([]any, 0, len(extraParams)+1)
	if c.secret != "" {
		params = append(params, "token:"+c.secret)
	}
	params = append(params, extraParams...)

	body, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      "ariazero-internal",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("marshal %s request: %w", method, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build %s request: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("call %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read %s response: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned HTTP %d", method, resp.StatusCode)
	}

	var parsed rpcResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return fmt.Errorf("decode %s response: %w", method, err)
	}
	if parsed.Error != nil {
		return fmt.Errorf("%s RPC error %d: %s", method, parsed.Error.Code, parsed.Error.Message)
	}
	return nil
}
