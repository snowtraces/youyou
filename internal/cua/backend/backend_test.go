package backend

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/snowtraces/youyou/internal/cua/policy"
)

func TestResolvePointNormalizedAndClamped(t *testing.T) {
	bounds := Rect{X: 100, Y: 200, Width: 1001, Height: 501}

	rx, ry, ax, ay := ResolvePoint(bounds, 0.5, 0.5, true)
	if rx != 500 || ry != 250 || ax != 600 || ay != 450 {
		t.Fatalf("normalized center = (%d,%d,%d,%d), want (500,250,600,450)", rx, ry, ax, ay)
	}

	rx, ry, ax, ay = ResolvePoint(bounds, 1.5, -0.2, true)
	if rx != 1000 || ry != 0 || ax != 1100 || ay != 200 {
		t.Fatalf("clamped normalized = (%d,%d,%d,%d), want (1000,0,1100,200)", rx, ry, ax, ay)
	}

	rx, ry, ax, ay = ResolvePoint(bounds, 30, 40, false)
	if rx != 30 || ry != 40 || ax != 130 || ay != 240 {
		t.Fatalf("pixel point = (%d,%d,%d,%d), want (30,40,130,240)", rx, ry, ax, ay)
	}
}

func TestElementCacheLifecycleAndExpiry(t *testing.T) {
	cache := NewElementCache(30 * time.Millisecond)
	cache.Store("task-1", 42, []UIElement{
		{ElementID: "e1", ControlType: "Button", Name: "确定", RuntimeID: "1.2.3"},
	})

	el, ok := cache.Lookup("task-1", 42, "e1")
	if !ok || el.Name != "确定" {
		t.Fatalf("lookup failed: %+v ok=%v", el, ok)
	}
	if _, ok := cache.Lookup("task-2", 42, "e1"); ok {
		t.Fatal("different task should not hit cache")
	}

	time.Sleep(45 * time.Millisecond)
	if _, ok := cache.Lookup("task-1", 42, "e1"); ok {
		t.Fatal("expired element should miss cache")
	}

	cache.Store("task-1", 99, []UIElement{{ElementID: "e2", Name: "取消"}})
	cache.ClearTask("task-1")
	if _, ok := cache.Lookup("task-1", 99, "e2"); ok {
		t.Fatal("ClearTask should remove snapshot")
	}
}

func TestMatchesFilter(t *testing.T) {
	info := WindowInfo{ProcessName: "Notepad.exe", Title: "notes.txt - 记事本"}
	if !MatchesFilter(info, WindowFilter{ProcessName: "notepad"}) {
		t.Fatal("expected case-insensitive process match")
	}
	if !MatchesFilter(info, WindowFilter{Title: "记事本"}) {
		t.Fatal("expected title substring match")
	}
	if MatchesFilter(info, WindowFilter{ProcessName: "calc"}) {
		t.Fatal("unexpected process match")
	}
}

func TestPolicyBlockedErrorFormatting(t *testing.T) {
	err := &PolicyBlockedError{Decision: policy.Decision{
		Action: policy.ActionDeny,
		Rule:   "cua.estop.active",
		Reason: "急停中",
	}}
	var target *PolicyBlockedError
	if !errors.As(err, &target) || target.Error() != "急停中" {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = context.Background()
}
