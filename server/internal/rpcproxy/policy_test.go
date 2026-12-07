package rpcproxy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTokenInjectionSingleBatchMulticallAndNotification(t *testing.T) {
	p := NewPolicy("s3cr3t", "/downloads")

	// 1. Single request without token + notification without id
	br, err := p.TransformPayload([]byte(`{"jsonrpc":"2.0","id":"1","method":"aria2.getVersion","params":[]}`))
	if err != nil || br.ForwardCount != 1 {
		t.Fatalf("transform single failed: err=%v count=%d", err, br.ForwardCount)
	}
	var req struct {
		Params []string `json:"params"`
	}
	if err := json.Unmarshal(br.ForwardBody, &req); err != nil {
		t.Fatalf("unmarshal forward: %v", err)
	}
	if len(req.Params) != 1 || req.Params[0] != "token:s3cr3t" {
		t.Fatalf("expected [token:s3cr3t], got %v", req.Params)
	}

	// Notification (no id) with client-supplied bogus token stripped
	brNotif, err := p.TransformPayload([]byte(`{"jsonrpc":"2.0","method":"aria2.pauseAll","params":["token:evil"]}`))
	if err != nil || brNotif.ForwardCount != 1 {
		t.Fatalf("transform notif failed: err=%v", err)
	}
	var notifObj map[string]any
	if err := json.Unmarshal(brNotif.ForwardBody, &notifObj); err != nil {
		t.Fatalf("unmarshal notif: %v", err)
	}
	if _, hasID := notifObj["id"]; hasID {
		t.Fatalf("notification should remain without id")
	}
	params := notifObj["params"].([]any)
	if len(params) != 1 || params[0] != "token:s3cr3t" {
		t.Fatalf("expected stripped client token and server token injected, got %v", params)
	}

	// 2. Batch with system.listMethods (no token) and aria2.tellActive (client token stripped)
	batch := `[
		{"jsonrpc":"2.0","id":"a","method":"system.listMethods","params":[]},
		{"jsonrpc":"2.0","id":"b","method":"aria2.tellActive","params":["token:client-sent",["gid"]]}
	]`
	brBatch, err := p.TransformPayload([]byte(batch))
	if err != nil || !brBatch.IsBatch || brBatch.ForwardCount != 2 {
		t.Fatalf("batch transform failed: err=%v br=%+v", err, brBatch)
	}
	var batchOut []struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params []any  `json:"params"`
	}
	if err := json.Unmarshal(brBatch.ForwardBody, &batchOut); err != nil {
		t.Fatalf("unmarshal batch: %v", err)
	}
	if len(batchOut[0].Params) != 0 {
		t.Fatalf("system.listMethods should not get token, got %v", batchOut[0].Params)
	}
	if len(batchOut[1].Params) != 2 || batchOut[1].Params[0] != "token:s3cr3t" {
		t.Fatalf("expected server token replacing client token, got %v", batchOut[1].Params)
	}

	// 3. system.multicall injects token into every aria2.* subcall
	mc := `{"jsonrpc":"2.0","id":"mc","method":"system.multicall","params":[[{"methodName":"aria2.getGlobalStat","params":["token:old"]},{"methodName":"aria2.tellActive","params":[]}]]}`
	brMC, err := p.TransformPayload([]byte(mc))
	if err != nil || brMC.ForwardCount != 1 {
		t.Fatalf("multicall failed: err=%v", err)
	}
	var mcOut struct {
		Params [][]struct {
			MethodName string   `json:"methodName"`
			Params     []string `json:"params"`
		} `json:"params"`
	}
	if err := json.Unmarshal(brMC.ForwardBody, &mcOut); err != nil {
		t.Fatalf("unmarshal multicall: %v", err)
	}
	for i, call := range mcOut.Params[0] {
		if len(call.Params) != 1 || call.Params[0] != "token:s3cr3t" {
			t.Fatalf("subcall %d expected [token:s3cr3t], got %v", i, call.Params)
		}
	}
}

func TestOptionAndMethodPolicyViolations(t *testing.T) {
	p := NewPolicy("s3cr3t", "/downloads")

	blockedCases := []struct {
		name    string
		payload string
	}{
		{
			name:    "dir outside download dir",
			payload: `{"jsonrpc":"2.0","id":"1","method":"aria2.addUri","params":[["http://x/a.bin"],{"dir":"/etc"}]}`,
		},
		{
			name:    "dir relative path",
			payload: `{"jsonrpc":"2.0","id":"2","method":"aria2.addUri","params":[["http://x/a.bin"],{"dir":"movies"}]}`,
		},
		{
			name:    "dir nested traversal",
			payload: `{"jsonrpc":"2.0","id":"3","method":"aria2.addUri","params":[["http://x/a.bin"],{"dir":"/downloads/a/../../etc"}]}`,
		},
		{
			name:    "out absolute path",
			payload: `{"jsonrpc":"2.0","id":"4","method":"aria2.addUri","params":[["http://x/a.bin"],{"out":"/etc/passwd"}]}`,
		},
		{
			name:    "index-out traversal",
			payload: `{"jsonrpc":"2.0","id":"5","method":"aria2.addTorrent","params":["b64",[],{"index-out":"1=../../etc/cron.d/pwn"}]}`,
		},
		{
			name:    "index-out array traversal",
			payload: `{"jsonrpc":"2.0","id":"5b","method":"aria2.addTorrent","params":["b64",[],{"index-out":["1=ok/a.mkv","2=../evil"]}]}`,
		},
		{
			name:    "on-download-complete rejected",
			payload: `{"jsonrpc":"2.0","id":"6","method":"aria2.addUri","params":[["http://x/a.bin"],{"on-download-complete":"/tmp/evil.sh"}]}`,
		},
		{
			name:    "log in changeGlobalOption rejected",
			payload: `{"jsonrpc":"2.0","id":"7","method":"aria2.changeGlobalOption","params":[{"log":"/config/x"}]}`,
		},
		{
			name:    "rpc- prefix rejected",
			payload: `{"jsonrpc":"2.0","id":"8","method":"aria2.changeGlobalOption","params":[{"rpc-secret":"hijack"}]}`,
		},
		{
			name:    "aria2.shutdown top-level rejected",
			payload: `{"jsonrpc":"2.0","id":"9","method":"aria2.shutdown","params":[]}`,
		},
		{
			name:    "aria2.forceShutdown in multicall rejected",
			payload: `{"jsonrpc":"2.0","id":"10","method":"system.multicall","params":[[{"methodName":"aria2.getVersion","params":[]},{"methodName":"aria2.forceShutdown","params":[]}]]}`,
		},
	}

	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			br, err := p.TransformPayload([]byte(tc.payload))
			if err != nil {
				t.Fatalf("unexpected parse error: %v", err)
			}
			if br.ForwardCount != 0 || len(br.LocalErrors) != 1 {
				t.Fatalf("expected request to be blocked locally without forwarding, got forward=%d errors=%d", br.ForwardCount, len(br.LocalErrors))
			}
			var errResp struct {
				Error *RPCError `json:"error"`
			}
			if err := json.Unmarshal(br.LocalErrors[0], &errResp); err != nil || errResp.Error == nil {
				t.Fatalf("expected JSON-RPC error payload, got %s", br.LocalErrors[0])
			}
			if !strings.Contains(errResp.Error.Message, "không được phép") {
				t.Fatalf("unexpected error message: %q", errResp.Error.Message)
			}
		})
	}

	// Valid options must pass
	validCases := []string{
		`{"jsonrpc":"2.0","id":"ok1","method":"aria2.addUri","params":[["http://x/a.bin"],{"dir":"/downloads/TV Shows/Show/Season 01","out":"ep1.mkv"}]}`,
		`{"jsonrpc":"2.0","id":"ok2","method":"aria2.addTorrent","params":["b64",[],{"dir":"/downloads","index-out":["1=Movies/a.mkv"]}]}`,
		`{"jsonrpc":"2.0","id":"ok3","method":"aria2.changeOption","params":["gid1",{"max-download-limit":"500K"}]}`,
	}
	for _, raw := range validCases {
		br, err := p.TransformPayload([]byte(raw))
		if err != nil || br.ForwardCount != 1 || len(br.LocalErrors) != 0 {
			t.Fatalf("expected valid case to forward, got err=%v br=%+v", err, br)
		}
	}
}
