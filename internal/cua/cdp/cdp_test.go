package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNormalizeEndpoint(t *testing.T) {
	tests := []struct {
		raw      string
		wantBase string
		wantWS   string
		loopback bool
		wantErr  bool
	}{
		{raw: "9222", wantBase: "http://127.0.0.1:9222", loopback: true},
		{raw: "localhost:9222", wantBase: "http://localhost:9222", loopback: true},
		{raw: "http://127.0.0.1:9222/json/list", wantBase: "http://127.0.0.1:9222", loopback: true},
		{raw: "http://192.168.1.25:9222", wantBase: "http://192.168.1.25:9222", loopback: false},
		{raw: "https://debug.example.com:9443", wantBase: "https://debug.example.com:9443", loopback: false},
		{raw: "ws://127.0.0.1:9222/devtools/browser/abc", wantBase: "http://127.0.0.1:9222", wantWS: "ws://127.0.0.1:9222/devtools/browser/abc", loopback: true},
		{raw: "wss://remote.example.com/devtools/page/1", wantBase: "https://remote.example.com", wantWS: "wss://remote.example.com/devtools/page/1", loopback: false},
		{raw: "", wantErr: true},
		{raw: "ftp://127.0.0.1:9222", wantErr: true},
	}

	for _, tc := range tests {
		ep, err := NormalizeEndpoint(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NormalizeEndpoint(%q) expected error", tc.raw)
			}
			continue
		}
		if err != nil {
			t.Errorf("NormalizeEndpoint(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if ep.BaseURL != tc.wantBase || ep.WSURL != tc.wantWS || ep.IsLoopback != tc.loopback {
			t.Errorf("NormalizeEndpoint(%q) = %+v, want base=%q ws=%q loopback=%v",
				tc.raw, ep, tc.wantBase, tc.wantWS, tc.loopback)
		}
	}
}

func TestDiscoveryAndClassification(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(VersionInfo{
			Browser:   "Chrome/132.0.0.0",
			UserAgent: "Mozilla/5.0 Electron/34.0.0",
		})
	})
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]TargetInfo{
			{ID: "t1", Type: "page", Title: "App", URL: "vscode-file://vscode-app/index.html"},
			{ID: "t2", Type: "node", Title: "node[1234]", URL: "file:///app.js"},
			{ID: "t3", Type: "service_worker", Title: "SW", URL: "https://example.com/sw.js"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ep, err := NormalizeEndpoint(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := ListTargets(context.Background(), ep, DiscoveryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 3 {
		t.Fatalf("got %d targets, want 3", len(targets))
	}
	if targets[0].Kind != TargetElectron {
		t.Errorf("target 0 kind = %s, want electron", targets[0].Kind)
	}
	if targets[1].Kind != TargetNode {
		t.Errorf("target 1 kind = %s, want node", targets[1].Kind)
	}
	if targets[2].Kind != TargetOther {
		t.Errorf("target 2 kind = %s, want other", targets[2].Kind)
	}
}

func TestClientMultiplexEventsAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		conn.SetReadLimit(DefaultReadLimit)

		var writeMu sync.Mutex
		sendJSON := func(v any) {
			b, _ := json.Marshal(v)
			writeMu.Lock()
			_ = conn.Write(context.Background(), websocket.MessageText, b)
			writeMu.Unlock()
		}

		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var req rpcRequest
			if err := json.Unmarshal(data, &req); err != nil {
				continue
			}
			switch req.Method {
			case "Test.echo":
				go func(r rpcRequest) {
					time.Sleep(10 * time.Millisecond)
					sendJSON(map[string]any{
						"id":        r.ID,
						"sessionId": r.SessionID,
						"result":    map[string]any{"ok": true, "session": r.SessionID},
					})
				}(req)
			case "Test.fail":
				sendJSON(map[string]any{
					"id": req.ID,
					"error": map[string]any{
						"code":    -32000,
						"message": "boom",
						"data":    "detail",
					},
				})
			case "Test.burst":
				for i := 0; i < 5; i++ {
					sendJSON(map[string]any{
						"sessionId": req.SessionID,
						"method":    "Runtime.consoleAPICalled",
						"params":    map[string]any{"seq": i},
					})
				}
				sendJSON(map[string]any{"id": req.ID, "result": map[string]any{"sent": 5}})
			case "Test.large":
				big := strings.Repeat("a", 3<<20)
				sendJSON(map[string]any{"id": req.ID, "result": map[string]any{"data": big}})
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, err := Dial(context.Background(), wsURL, DialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Concurrent multiplexed calls.
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sid := fmt.Sprintf("s%d", idx%3)
			var out struct {
				OK      bool   `json:"ok"`
				Session string `json:"session"`
			}
			if err := client.Call(context.Background(), sid, "Test.echo", nil, &out); err != nil {
				t.Errorf("call %d failed: %v", idx, err)
				return
			}
			if !out.OK || out.Session != sid {
				t.Errorf("call %d got %+v, want session %s", idx, out, sid)
			}
		}(i)
	}
	wg.Wait()

	// Protocol error mapping.
	err = client.Call(context.Background(), "", "Test.fail", nil, nil)
	var pe *ProtocolError
	if !errors.As(err, &pe) || pe.Code != -32000 || pe.Message != "boom" {
		t.Fatalf("got err=%v, want ProtocolError(-32000, boom)", err)
	}

	// Event subscription with small buffer triggers drop accounting cleanly.
	sub := client.Subscribe("s1", "Runtime.consoleAPICalled", 2)
	defer sub.Close()
	if err := client.Call(context.Background(), "s1", "Test.burst", nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if sub.Dropped() == 0 {
		t.Errorf("expected dropped events with buffer=2 and burst=5")
	}

	// Large (> 2 MiB) payload support.
	var large struct {
		Data string `json:"data"`
	}
	if err := client.Call(context.Background(), "", "Test.large", nil, &large); err != nil {
		t.Fatal(err)
	}
	if len(large.Data) != 3<<20 {
		t.Fatalf("large payload len = %d, want %d", len(large.Data), 3<<20)
	}

	// Closing client unblocks further calls.
	_ = client.Close()
	if err := client.Call(context.Background(), "", "Test.echo", nil, nil); !errors.Is(err, ErrClientClosed) {
		t.Fatalf("expected ErrClientClosed after Close, got %v", err)
	}
}
