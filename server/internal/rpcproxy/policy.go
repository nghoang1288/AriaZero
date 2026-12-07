package rpcproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"strings"
)

var optionParamIndex = map[string]int{
	"aria2.addUri":             2,
	"aria2.addTorrent":         3,
	"aria2.addMetalink":        2,
	"aria2.changeOption":       2,
	"aria2.changeGlobalOption": 1,
}

var blockedOptionKeys = map[string]struct{}{
	"log":             {},
	"save-session":    {},
	"save-cookies":    {},
	"load-cookies":    {},
	"server-stat-of":  {},
	"server-stat-if":  {},
	"input-file":      {},
	"conf-path":       {},
	"dht-file-path":   {},
	"dht-file-path6":  {},
	"netrc-path":      {},
	"ca-certificate":  {},
	"certificate":     {},
	"private-key":     {},
	"daemon":          {},
	"enable-rpc":      {},
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Policy enforces token injection, blocked methods, and option sandboxing on JSON-RPC payloads.
type Policy struct {
	secret      string
	downloadDir string
}

// NewPolicy creates a Policy for the given internal aria2 secret and download directory.
func NewPolicy(secret, downloadDir string) *Policy {
	cleanDL := path.Clean(strings.ReplaceAll(strings.TrimSpace(downloadDir), "\\", "/"))
	if cleanDL == "" || cleanDL == "." {
		cleanDL = "/downloads"
	}
	return &Policy{
		secret:      secret,
		downloadDir: cleanDL,
	}
}

type rpcEnvelope struct {
	JSONRPC string            `json:"jsonrpc,omitempty"`
	ID      json.RawMessage   `json:"id,omitempty"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params,omitempty"`
}

type multicallItem struct {
	MethodName string            `json:"methodName"`
	Params     []json.RawMessage `json:"params,omitempty"`
}

// BatchResult captures transformed forward items and locally rejected error responses.
type BatchResult struct {
	IsBatch      bool
	ForwardBody  []byte
	ForwardCount int
	LocalErrors  []json.RawMessage
	HasIDMap     []int // -1 for forward index, >=0 for LocalErrors index
	ForwardSlots []int // maps forward response index -> result slot
}

// TransformPayload validates and rewrites a single or batch JSON-RPC payload.
func (p *Policy) TransformPayload(raw []byte) (*BatchResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty JSON-RPC payload")
	}

	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("invalid JSON-RPC batch: %w", err)
		}
		if len(items) == 0 {
			return nil, fmt.Errorf("empty JSON-RPC batch")
		}

		res := &BatchResult{IsBatch: true}
		var forwardItems []json.RawMessage
		for _, item := range items {
			transformed, errResp, err := p.transformSingle(item)
			if err != nil {
				return nil, err
			}
			if errResp != nil {
				if len(errResp) > 0 {
					idx := len(res.LocalErrors)
					res.LocalErrors = append(res.LocalErrors, errResp)
					res.HasIDMap = append(res.HasIDMap, idx)
				}
				continue
			}
			res.HasIDMap = append(res.HasIDMap, -1)
			res.ForwardSlots = append(res.ForwardSlots, len(res.HasIDMap)-1)
			forwardItems = append(forwardItems, transformed)
		}

		if len(forwardItems) > 0 {
			b, err := json.Marshal(forwardItems)
			if err != nil {
				return nil, err
			}
			res.ForwardBody = b
			res.ForwardCount = len(forwardItems)
		}
		return res, nil
	}

	transformed, errResp, err := p.transformSingle(trimmed)
	if err != nil {
		return nil, err
	}
	res := &BatchResult{IsBatch: false}
	if errResp != nil {
		res.LocalErrors = []json.RawMessage{errResp}
		return res, nil
	}
	res.ForwardBody = transformed
	res.ForwardCount = 1
	return res, nil
}

// MergeBatchResponses combines local JSON-RPC error responses with upstream aria2 batch responses.
func MergeBatchResponses(br *BatchResult, upstream []byte) ([]byte, error) {
	if !br.IsBatch {
		if len(br.LocalErrors) > 0 {
			return br.LocalErrors[0], nil
		}
		return upstream, nil
	}

	slots := make([]json.RawMessage, len(br.HasIDMap))
	for i, errIdx := range br.HasIDMap {
		if errIdx >= 0 {
			slots[i] = br.LocalErrors[errIdx]
		}
	}

	if br.ForwardCount > 0 {
		var upItems []json.RawMessage
		if err := json.Unmarshal(bytes.TrimSpace(upstream), &upItems); err != nil {
			return nil, fmt.Errorf("decode upstream batch response: %w", err)
		}
		for i := 0; i < len(upItems) && i < len(br.ForwardSlots); i++ {
			slots[br.ForwardSlots[i]] = upItems[i]
		}
	}

	out := make([]json.RawMessage, 0, len(slots))
	for _, s := range slots {
		if len(s) > 0 {
			out = append(out, s)
		}
	}
	return json.Marshal(out)
}

func (p *Policy) transformSingle(raw json.RawMessage) (transformed json.RawMessage, errResp json.RawMessage, err error) {
	var env rpcEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil, fmt.Errorf("invalid JSON-RPC request: %w", err)
	}
	if env.Method == "" {
		return nil, nil, fmt.Errorf("missing JSON-RPC method")
	}

	newParams, rpcErr := p.transformCall(env.Method, env.Params)
	if rpcErr != nil {
		if len(bytes.TrimSpace(env.ID)) == 0 || bytes.Equal(bytes.TrimSpace(env.ID), []byte("null")) {
			// Notification with no id: reject locally without forwarding; return empty error marker.
			return nil, []byte{}, nil
		}
		respBytes, err := marshalRPCError(env.ID, rpcErr)
		if err != nil {
			return nil, nil, err
		}
		return nil, respBytes, nil
	}

	// Preserve any extra fields on the original JSON object while updating params.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, nil, err
	}
	paramsBytes, err := json.Marshal(newParams)
	if err != nil {
		return nil, nil, err
	}
	obj["params"] = paramsBytes
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, nil, err
	}
	return out, nil, nil
}

func (p *Policy) transformCall(method string, params []json.RawMessage) ([]json.RawMessage, *RPCError) {
	if method == "aria2.shutdown" || method == "aria2.forceShutdown" {
		return nil, &RPCError{Code: 1, Message: fmt.Sprintf("method %s không được phép", method)}
	}

	if method == "system.multicall" {
		if len(params) == 0 {
			return nil, &RPCError{Code: 1, Message: "system.multicall requires params"}
		}
		var calls []multicallItem
		if err := json.Unmarshal(params[0], &calls); err != nil {
			return nil, &RPCError{Code: 1, Message: "invalid system.multicall params"}
		}
		for i := range calls {
			subParams, rpcErr := p.transformCall(calls[i].MethodName, calls[i].Params)
			if rpcErr != nil {
				return nil, rpcErr
			}
			calls[i].Params = subParams
		}
		encoded, err := json.Marshal(calls)
		if err != nil {
			return nil, &RPCError{Code: 1, Message: "failed to encode multicall"}
		}
		out := append([]json.RawMessage{encoded}, params[1:]...)
		return out, nil
	}

	if method == "system.listMethods" || method == "system.listNotifications" {
		return params, nil
	}

	updated := params
	if strings.HasPrefix(method, "aria2.") {
		stripped := stripClientToken(params)
		tokBytes, _ := json.Marshal("token:" + p.secret)
		updated = make([]json.RawMessage, 0, len(stripped)+1)
		updated = append(updated, tokBytes)
		updated = append(updated, stripped...)
	}

	if optIdx, needsCheck := optionParamIndex[method]; needsCheck && optIdx < len(updated) {
		rawOpt := bytes.TrimSpace(updated[optIdx])
		if len(rawOpt) > 0 && !bytes.Equal(rawOpt, []byte("null")) {
			if rpcErr := p.validateOptions(rawOpt); rpcErr != nil {
				return nil, rpcErr
			}
		}
	}

	return updated, nil
}

func stripClientToken(params []json.RawMessage) []json.RawMessage {
	if len(params) == 0 {
		return params
	}
	var first string
	if err := json.Unmarshal(params[0], &first); err == nil && strings.HasPrefix(first, "token:") {
		return params[1:]
	}
	return params
}

func (p *Policy) validateOptions(raw json.RawMessage) *RPCError {
	var opts map[string]json.RawMessage
	if err := json.Unmarshal(raw, &opts); err != nil {
		return &RPCError{Code: 1, Message: "options phải là JSON object"}
	}
	for k, v := range opts {
		lk := strings.ToLower(strings.TrimSpace(k))
		if strings.HasPrefix(lk, "on-") || strings.HasPrefix(lk, "rpc-") {
			return &RPCError{Code: 1, Message: fmt.Sprintf("option %s không được phép", k)}
		}
		if _, blocked := blockedOptionKeys[lk]; blocked {
			return &RPCError{Code: 1, Message: fmt.Sprintf("option %s không được phép", k)}
		}

		switch lk {
		case "dir":
			var dirVal string
			if err := json.Unmarshal(v, &dirVal); err != nil || !p.isAllowedDir(dirVal) {
				return &RPCError{Code: 1, Message: fmt.Sprintf("option %s không được phép", k)}
			}
		case "out":
			var outVal string
			if err := json.Unmarshal(v, &outVal); err != nil || !isSafeRelativePath(outVal) {
				return &RPCError{Code: 1, Message: fmt.Sprintf("option %s không được phép", k)}
			}
		case "index-out":
			if !isValidIndexOut(v) {
				return &RPCError{Code: 1, Message: fmt.Sprintf("option %s không được phép", k)}
			}
		}
	}
	return nil
}

func (p *Policy) isAllowedDir(dirVal string) bool {
	if dirVal == "" || strings.Contains(dirVal, "\\") || strings.ContainsRune(dirVal, 0) {
		return false
	}
	if !strings.HasPrefix(dirVal, "/") {
		return false
	}
	clean := path.Clean(dirVal)
	if clean == p.downloadDir {
		return true
	}
	prefix := p.downloadDir
	if prefix != "/" {
		prefix += "/"
	}
	return strings.HasPrefix(clean, prefix)
}

func isSafeRelativePath(p string) bool {
	if p == "" || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return false
	}
	if strings.HasPrefix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	clean := path.Clean(p)
	return clean != ".." && !strings.HasPrefix(clean, "../") && !strings.HasPrefix(clean, "/")
}

func isValidIndexOut(raw json.RawMessage) bool {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return validateIndexOutEntry(single)
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		for _, entry := range many {
			if !validateIndexOutEntry(entry) {
				return false
			}
		}
		return true
	}
	return false
}

func validateIndexOutEntry(entry string) bool {
	idx := strings.IndexByte(entry, '=')
	if idx <= 0 {
		return false
	}
	return isSafeRelativePath(entry[idx+1:])
}

func marshalRPCError(id json.RawMessage, rpcErr *RPCError) ([]byte, error) {
	return json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *RPCError       `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Error:   rpcErr,
	})
}
