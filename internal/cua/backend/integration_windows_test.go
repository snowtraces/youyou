//go:build windows

package backend

import (
	"context"
	"os"
	"testing"

	"github.com/snowtraces/youyou/internal/cua/policy"
)

func TestIntegrationListWindowsAndInspect(t *testing.T) {
	if os.Getenv("YOUYOU_CUA_INTEGRATION") != "1" {
		t.Skip("set YOUYOU_CUA_INTEGRATION=1 to run live Windows desktop integration tests")
	}
	gate := policy.NewGate(policy.Hooks{})
	b := New(gate)
	wins, err := b.ListWindows(context.Background(), WindowFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListWindows failed: %v", err)
	}
	if len(wins) == 0 {
		t.Fatal("expected at least one visible top-level window")
	}
	target := wins[0]
	tree, err := b.InspectTree(context.Background(), "int-task", target.HWND, TreeOptions{MaxDepth: 2, MaxNodes: 30})
	if err != nil {
		t.Fatalf("InspectTree(%s) failed: %v", target.Title, err)
	}
	if len(tree.Elements) == 0 {
		t.Fatalf("expected non-empty UIA tree for %s", target.Title)
	}
}
