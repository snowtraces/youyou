package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/snowtraces/youyou/internal/cua/browserpolicy"
	"github.com/snowtraces/youyou/internal/cua/cdp"
	"github.com/snowtraces/youyou/internal/cua/policy"
)

func TestBrowserManagerFullFlow(t *testing.T) {
	var tinyPNG bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	_ = png.Encode(&tinyPNG, img)
	pngB64 := base64.StdEncoding.EncodeToString(tinyPNG.Bytes())

	var srvURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(cdp.VersionInfo{Browser: "Chrome/132.0.0.0"})
	})
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		wsURL := "ws" + strings.TrimPrefix(srvURL, "http") + "/ws"
		_ = json.NewEncoder(w).Encode([]cdp.TargetInfo{
			{ID: "p1", Type: "page", Title: "Demo", URL: "https://example.com", WebSocketDebuggerURL: wsURL},
		})
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		send := func(v any) {
			b, _ := json.Marshal(v)
			_ = conn.Write(context.Background(), websocket.MessageText, b)
		}
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var req struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			switch req.Method {
			case "Runtime.enable":
				send(map[string]any{"method": "Runtime.consoleAPICalled", "params": map[string]any{
					"type": "error",
					"args": []map[string]any{{"value": "test-err"}},
				}})
				send(map[string]any{"id": req.ID, "result": map[string]any{}})
			case "Accessibility.getFullAXTree":
				send(map[string]any{"id": req.ID, "result": map[string]any{
					"nodes": []map[string]any{
						{"role": map[string]any{"value": "button"}, "name": map[string]any{"value": "Submit"}, "backendDOMNodeId": 11},
						{"role": map[string]any{"value": "textbox"}, "name": map[string]any{"value": "Password"}, "backendDOMNodeId": 12,
							"properties": []map[string]any{{"name": "password", "value": map[string]any{"value": true}}}},
					},
				}})
			case "DOM.getBoxModel":
				send(map[string]any{"id": req.ID, "result": map[string]any{
					"model": map[string]any{"content": []float64{10, 10, 50, 10, 50, 30, 10, 30}},
				}})
			case "Page.captureScreenshot":
				send(map[string]any{"id": req.ID, "result": map[string]any{"data": pngB64}})
			case "Runtime.evaluate":
				send(map[string]any{"id": req.ID, "result": map[string]any{
					"result": map[string]any{"type": "number", "value": 42},
				}})
			default:
				send(map[string]any{"id": req.ID, "result": map[string]any{}})
			}
		}
	})
	srv := httptest.NewServer(mux)
	srvURL = srv.URL
	defer srv.Close()

	gate := browserpolicy.NewGate(policy.NewGate(policy.Hooks{}), browserpolicy.Hooks{})
	mgr := NewManager(gate)
	defer mgr.Close()

	ctx := context.Background()
	_, targets, err := mgr.ListTargets(ctx, srv.URL)
	if err != nil || len(targets) != 1 {
		t.Fatalf("ListTargets err=%v len=%d", err, len(targets))
	}

	// Attach requires grant first.
	if _, err := mgr.Attach(ctx, "t1", srv.URL, "p1", false); err == nil {
		t.Fatal("expected policy block on ungranted attach")
	}
	gate.GrantTarget("t1", browserpolicy.Target{Endpoint: srv.URL, TargetID: "p1"})
	sess, err := mgr.Attach(ctx, "t1", srv.URL, "p1", false)
	if err != nil {
		t.Fatalf("Attach failed: %v", err)
	}

	// Wait briefly for console event collection.
	time.Sleep(30 * time.Millisecond)
	logs, err := mgr.ConsoleEntries(ctx, "t1", sess.SessionID, 10)
	if err != nil || len(logs) == 0 || logs[0].Text != "test-err" {
		t.Fatalf("expected console error log, got err=%v logs=%+v", err, logs)
	}

	// Snapshot returns short refs.
	snap, err := mgr.Snapshot(ctx, "t1", sess.SessionID, SnapshotOptions{})
	if err != nil || len(snap.Nodes) != 2 {
		t.Fatalf("Snapshot err=%v nodes=%+v", err, snap)
	}

	// Grant origin for DOM actions.
	gate.GrantTarget("t1", browserpolicy.Target{URL: "https://example.com"})
	if _, err := mgr.ClickRef(ctx, "t1", sess.SessionID, "r1"); err != nil {
		t.Fatalf("ClickRef failed: %v", err)
	}
	if _, err := mgr.ClickRef(ctx, "t1", sess.SessionID, "r999"); !errors.Is(err, ErrRefStale) {
		t.Fatalf("expected ErrRefStale, got %v", err)
	}

	// Password field typing is hard-denied.
	if _, err := mgr.TypeRef(ctx, "t1", sess.SessionID, "r2", "secret"); err == nil {
		t.Fatal("expected password input denial")
	}

	// Screenshot decodes dimensions cleanly.
	shot, err := mgr.Screenshot(ctx, "t1", sess.SessionID, false)
	if err != nil || shot.Width != 4 || shot.Height != 3 {
		t.Fatalf("Screenshot err=%v shot=%+v", err, shot)
	}

	// Evaluate is ALWAYS blocked without explicit approval even with target grant.
	if _, err := mgr.Evaluate(ctx, "t1", sess.SessionID, "40+2", false); err == nil {
		t.Fatal("expected evaluate approval requirement")
	}
}
