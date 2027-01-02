package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/cua/backend"
	"github.com/snowtraces/youyou/internal/cua/policy"
	"github.com/snowtraces/youyou/internal/tool"
)

type fakeBackend struct {
	writes int
}

func (f *fakeBackend) ListWindows(context.Context, backend.WindowFilter) ([]backend.WindowInfo, error) {
	return []backend.WindowInfo{{HWND: 100, ProcessName: "notepad.exe", Title: "Demo"}}, nil
}
func (f *fakeBackend) InspectTree(context.Context, string, uint64, backend.TreeOptions) (*backend.UITreeSnapshot, error) {
	return &backend.UITreeSnapshot{
		Window:   backend.WindowInfo{HWND: 100, ProcessName: "notepad.exe"},
		Elements: []backend.UIElement{{ElementID: "e1", ControlType: "Button", Name: "OK"}},
	}, nil
}
func (f *fakeBackend) Screenshot(context.Context, string, backend.CaptureOptions) (*backend.CaptureResult, error) {
	return &backend.CaptureResult{PNG: []byte("png"), Width: 100, Height: 80, Scope: "window"}, nil
}
func (f *fakeBackend) InvokeElement(context.Context, backend.ElementActionRequest) (*backend.ActionResult, error) {
	f.writes++
	return &backend.ActionResult{OK: true, Method: "uia", Message: "ok"}, nil
}
func (f *fakeBackend) Click(context.Context, backend.ClickRequest) (*backend.ActionResult, error) {
	f.writes++
	return &backend.ActionResult{OK: true, Method: "postmessage", Message: "ok"}, nil
}
func (f *fakeBackend) TypeText(context.Context, backend.TypeTextRequest) (*backend.ActionResult, error) {
	f.writes++
	return &backend.ActionResult{OK: true, Method: "postmessage", Message: "ok"}, nil
}
func (f *fakeBackend) KeyCombo(context.Context, backend.KeyComboRequest) (*backend.ActionResult, error) {
	f.writes++
	return &backend.ActionResult{OK: true, Method: "sendinput", Message: "ok"}, nil
}
func (f *fakeBackend) Scroll(context.Context, backend.ScrollRequest) (*backend.ActionResult, error) {
	f.writes++
	return &backend.ActionResult{OK: true, Method: "postmessage", Message: "ok"}, nil
}
func (f *fakeBackend) ActivateWindow(context.Context, string, uint64) (*backend.ActionResult, error) {
	f.writes++
	return &backend.ActionResult{OK: true, Method: "win32", Message: "ok"}, nil
}

func TestRegistryRegistrationAndStrictSchemas(t *testing.T) {
	reg := tool.NewRegistry()
	fb := &fakeBackend{}
	shots := NewScreenshotStore()
	all := NewAll(fb, shots)
	if len(all) != 9 {
		t.Fatalf("expected 9 tools, got %d", len(all))
	}
	for _, tl := range all {
		if err := reg.Register(tl); err != nil {
			t.Fatalf("register %s failed: %v", tl.Name(), err)
		}
	}

	// Extra unknown fields must be rejected by JSON Schema validation.
	if _, err := reg.Validate("computer.click", json.RawMessage(`{"hwnd":100,"x":0.5,"y":0.5,"skip_approval":true}`)); err == nil {
		t.Fatal("expected additionalProperties: false to reject skip_approval")
	}

	// Read tools are idempotent; write tools are non-idempotent.
	if !reg.Idempotent("computer.list_windows") || !reg.Idempotent("computer.inspect_tree") || !reg.Idempotent("computer.screenshot") {
		t.Fatal("read tools must be idempotent")
	}
	if reg.Idempotent("computer.click") || reg.Idempotent("computer.element_action") || reg.Idempotent("computer.type_text") {
		t.Fatal("write tools must not be idempotent")
	}
}

func TestUntrustedMetadataPreviewRedactionAndTaskID(t *testing.T) {
	reg := tool.NewRegistry()
	fb := &fakeBackend{}
	shots := NewScreenshotStore()
	for _, tl := range NewAll(fb, shots) {
		if err := reg.Register(tl); err != nil {
			t.Fatal(err)
		}
	}

	res, err := reg.Execute(context.Background(), "computer.list_windows", json.RawMessage(`{}`))
	if err != nil || !res.Success {
		t.Fatalf("list_windows failed: res=%+v err=%v", res, err)
	}
	if res.Metadata["untrusted"] != true {
		t.Fatalf("expected untrusted metadata, got %+v", res.Metadata)
	}

	// Missing TaskID must reject write tools without calling backend.
	res, err = reg.Execute(context.Background(), "computer.click", json.RawMessage(`{"hwnd":100,"x":0.5,"y":0.5}`))
	if err != nil || res.Success {
		t.Fatalf("expected failure without task id, got res=%+v err=%v", res, err)
	}
	if fb.writes != 0 {
		t.Fatalf("backend should not be called without task id, writes=%d", fb.writes)
	}

	// With TaskID, write executes.
	ctx := policy.WithTaskID(context.Background(), "task-cua-1")
	res, err = reg.Execute(ctx, "computer.click", json.RawMessage(`{"hwnd":100,"x":0.5,"y":0.5,"normalized":true}`))
	if err != nil || !res.Success || fb.writes != 1 {
		t.Fatalf("expected click success with task id: res=%+v err=%v writes=%d", res, err, fb.writes)
	}

	// Screenshot stores bytes in cache and clears by task.
	sres, err := reg.Execute(ctx, "computer.screenshot", json.RawMessage(`{"hwnd":100}`))
	if err != nil || !sres.Success {
		t.Fatalf("screenshot failed: res=%+v err=%v", sres, err)
	}
	shotID, _ := sres.Data["screenshot_id"].(string)
	if data, _, _, ok := shots.Get(shotID); !ok || string(data) != "png" {
		t.Fatalf("screenshot handle %q missing", shotID)
	}
	if removed := shots.ClearTask("task-cua-1"); removed != 1 {
		t.Fatalf("expected 1 cleared screenshot, got %d", removed)
	}

	// Preview text redacts secrets.
	tl, _ := reg.Get("computer.type_text")
	pv, ok := tl.(tool.Previewer)
	if !ok {
		t.Fatal("type_text should implement Previewer")
	}
	preview := pv.Preview(json.RawMessage(`{"hwnd":100,"text":"TopSecret999"}`))
	if strings.Contains(preview, "TopSecret999") {
		t.Fatalf("preview leaked secret text: %q", preview)
	}
}

func TestScreenshotStoreEvictsOldestBeyondLimit(t *testing.T) {
	store := NewScreenshotStore()
	var ids []string
	for i := 0; i < maxShotsPerTask+3; i++ {
		ids = append(ids, store.Put("task-evict", []byte("png"), 10, 10))
	}
	for i := 0; i < 3; i++ {
		if _, _, _, ok := store.Get(ids[i]); ok {
			t.Fatalf("expected oldest screenshot %s to be evicted", ids[i])
		}
	}
	for i := 3; i < len(ids); i++ {
		if _, _, _, ok := store.Get(ids[i]); !ok {
			t.Fatalf("expected recent screenshot %s to remain cached", ids[i])
		}
	}
}
