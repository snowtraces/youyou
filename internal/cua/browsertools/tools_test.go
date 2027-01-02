package browsertools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/cua/browser"
	"github.com/snowtraces/youyou/internal/cua/browserpolicy"
	"github.com/snowtraces/youyou/internal/cua/policy"
	cuatools "github.com/snowtraces/youyou/internal/cua/tools"
	"github.com/snowtraces/youyou/internal/tool"
)

func TestBrowserToolsRegistrationAndValidation(t *testing.T) {
	gate := browserpolicy.NewGate(policy.NewGate(policy.Hooks{}), browserpolicy.Hooks{})
	mgr := browser.NewManager(gate)
	defer mgr.Close()
	shots := cuatools.NewScreenshotStore()

	reg := tool.NewRegistry()
	list := NewAll(mgr, shots)
	if len(list) != 14 {
		t.Fatalf("expected 14 browser tools, got %d", len(list))
	}
	for _, adapter := range list {
		if err := reg.Register(adapter); err != nil {
			t.Fatalf("register %s failed: %v", adapter.Name(), err)
		}
		if !strings.HasPrefix(adapter.Name(), "browser.") {
			t.Fatalf("unexpected tool prefix: %s", adapter.Name())
		}
	}

	// Extra field rejected by additionalProperties: false.
	if _, err := reg.Validate(tool.BrowserListTargets, json.RawMessage(`{"endpoint":"9222","skip_approval":true}`)); err == nil {
		t.Fatal("expected schema validation to reject unknown field")
	}

	// Preview redacts raw text and expressions.
	p := previewTypeText(json.RawMessage(`{"session_id":"bs-1","ref":"r1","text":"secret-token"}`))
	if strings.Contains(p, "secret-token") {
		t.Fatalf("preview leaked text: %s", p)
	}
	evp := previewEvaluate(json.RawMessage(`{"session_id":"bs-1","expression":"document.cookie"}`))
	if strings.Contains(evp, "document.cookie") {
		t.Fatalf("evaluate preview leaked expression: %s", evp)
	}

	// Missing TaskID blocks write tools cleanly.
	evalTool, err := reg.Get(tool.BrowserEvaluate)
	if err != nil {
		t.Fatalf("browser.evaluate not found: %v", err)
	}
	res, err := evalTool.Execute(context.Background(), json.RawMessage(`{"session_id":"bs-1","expression":"1+1"}`))
	if err != nil || res.Success {
		t.Fatalf("expected denied ToolResult without TaskID, got res=%+v err=%v", res, err)
	}
}
