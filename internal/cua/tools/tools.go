// Package tools adapts cua-backend primitives to the unified tool.Tool contract.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/internal/cua/backend"
	"github.com/snowtraces/youyou/internal/cua/policy"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

const (
	defaultToolTimeout  = 15 * time.Second
	maxShotsPerTask     = 10
)

// ScreenshotStore holds in-memory screenshot PNG payloads scoped by task ID so
// raw multi-megabyte image bytes are never stuffed directly into ToolResult.Output.
type ScreenshotStore struct {
	mu      sync.RWMutex
	counter int
	items   map[string]screenshotEntry
	order   map[string][]string // taskID -> insertion-ordered shot IDs
}

type screenshotEntry struct {
	taskID string
	png    []byte
	width  int
	height int
}

// NewScreenshotStore creates an empty in-memory screenshot cache.
func NewScreenshotStore() *ScreenshotStore {
	return &ScreenshotStore{
		items: make(map[string]screenshotEntry),
		order: make(map[string][]string),
	}
}

// Put stores a PNG screenshot and returns an opaque handle ID. Older entries
// beyond maxShotsPerTask for the same task are evicted automatically.
func (s *ScreenshotStore) Put(taskID string, png []byte, width, height int) string {
	if s == nil {
		return ""
	}
	tid := strings.TrimSpace(taskID)
	s.mu.Lock()
	s.counter++
	id := fmt.Sprintf("shot-%d", s.counter)
	s.items[id] = screenshotEntry{
		taskID: tid,
		png:    append([]byte(nil), png...),
		width:  width,
		height: height,
	}
	ids := append(s.order[tid], id)
	for len(ids) > maxShotsPerTask {
		oldest := ids[0]
		ids = ids[1:]
		delete(s.items, oldest)
	}
	s.order[tid] = ids
	s.mu.Unlock()
	return id
}

// Get retrieves a stored screenshot by ID.
func (s *ScreenshotStore) Get(id string) ([]byte, int, int, bool) {
	if s == nil {
		return nil, 0, 0, false
	}
	s.mu.RLock()
	entry, ok := s.items[id]
	s.mu.RUnlock()
	if !ok {
		return nil, 0, 0, false
	}
	return append([]byte(nil), entry.png...), entry.width, entry.height, true
}

// ClearTask deletes all screenshots captured for taskID.
func (s *ScreenshotStore) ClearTask(taskID string) int {
	if s == nil {
		return 0
	}
	tid := strings.TrimSpace(taskID)
	removed := 0
	s.mu.Lock()
	for id, entry := range s.items {
		if entry.taskID == tid {
			delete(s.items, id)
			removed++
		}
	}
	delete(s.order, tid)
	s.mu.Unlock()
	return removed
}

func untrustedDesktopMeta(extra map[string]any) map[string]any {
	meta := map[string]any{
		"untrusted":    true,
		"content_kind": "desktop-ui-content",
	}
	for k, v := range extra {
		meta[k] = v
	}
	return meta
}

func failureFromError(err error) *types.ToolResult {
	var blocked *backend.PolicyBlockedError
	if errors.As(err, &blocked) {
		return &types.ToolResult{
			Success: false,
			Error:   blocked.Decision.Reason,
			Data: map[string]any{
				"policy_action": string(blocked.Decision.Action),
				"policy_rule":   blocked.Decision.Rule,
				"grant_scope":   blocked.Decision.GrantScope,
				"risk_level":    blocked.Decision.Risk.String(),
			},
		}
	}
	return &types.ToolResult{
		Success: false,
		Error:   err.Error(),
	}
}

func requireTaskID(ctx context.Context) (string, error) {
	tid := policy.TaskIDFromContext(ctx)
	if tid == "" {
		return "", policy.ErrTaskIDRequired
	}
	return tid, nil
}

// NewAll builds all 9 computer.* tool adapters.
func NewAll(b backend.Backend, shots *ScreenshotStore) []tool.Tool {
	if shots == nil {
		shots = NewScreenshotStore()
	}
	return []tool.Tool{
		&listWindowsTool{b: b},
		&inspectTreeTool{b: b},
		&screenshotTool{b: b, shots: shots},
		&elementActionTool{b: b},
		&clickTool{b: b},
		&typeTextTool{b: b},
		&keyComboTool{b: b},
		&scrollTool{b: b},
		&activateWindowTool{b: b},
	}
}

type listWindowsTool struct{ b backend.Backend }

func (t *listWindowsTool) Name() string        { return tool.ComputerListWindows }
func (t *listWindowsTool) Description() string { return "Enumerate visible top-level desktop windows with process name, PID, HWND, title, bounds and DPI scale." }
func (t *listWindowsTool) InputSchema() map[string]any { return listWindowsSchema() }
func (t *listWindowsTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *listWindowsTool) RiskLevel() types.RiskLevel  { return types.RiskL0 }
func (t *listWindowsTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *listWindowsTool) Idempotent() bool            { return true }
func (t *listWindowsTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in backend.WindowFilter
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
		}
	}
	wins, err := t.b.ListWindows(ctx, in)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(wins)
	return &types.ToolResult{
		Success:  true,
		Output:   string(out),
		Data:     map[string]any{"windows": wins, "count": len(wins)},
		Metadata: untrustedDesktopMeta(nil),
	}, nil
}

type inspectTreeTool struct{ b backend.Backend }

func (t *inspectTreeTool) Name() string        { return tool.ComputerInspectTree }
func (t *inspectTreeTool) Description() string { return "Inspect the bounded Windows UI Automation control tree of a target window. Prefer this over screenshot + coordinate clicking." }
func (t *inspectTreeTool) InputSchema() map[string]any { return inspectTreeSchema() }
func (t *inspectTreeTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *inspectTreeTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *inspectTreeTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *inspectTreeTool) Idempotent() bool            { return true }
func (t *inspectTreeTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		HWND     uint64 `json:"hwnd"`
		MaxDepth int    `json:"max_depth"`
		MaxNodes int    `json:"max_nodes"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	snap, err := t.b.InspectTree(ctx, policy.TaskIDFromContext(ctx), in.HWND, backend.TreeOptions{
		MaxDepth: in.MaxDepth,
		MaxNodes: in.MaxNodes,
	})
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(snap)
	return &types.ToolResult{
		Success:  true,
		Output:   string(out),
		Data:     map[string]any{"window": snap.Window, "elements": snap.Elements, "truncated": snap.Truncated, "note": snap.Note},
		Metadata: untrustedDesktopMeta(map[string]any{"hwnd": in.HWND}),
	}, nil
}

type screenshotTool struct {
	b     backend.Backend
	shots *ScreenshotStore
}

func (t *screenshotTool) Name() string        { return tool.ComputerScreenshot }
func (t *screenshotTool) Description() string { return "Capture a PNG screenshot of a target window (preferred), region, or full screen. Returns geometry metadata and a screenshot handle id." }
func (t *screenshotTool) InputSchema() map[string]any { return screenshotSchema() }
func (t *screenshotTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *screenshotTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *screenshotTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *screenshotTool) Idempotent() bool            { return true }
func (t *screenshotTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in backend.CaptureOptions
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	tid := policy.TaskIDFromContext(ctx)
	res, err := t.b.Screenshot(ctx, tid, in)
	if err != nil {
		return failureFromError(err), nil
	}
	shotID := t.shots.Put(tid, res.PNG, res.Width, res.Height)
	summary := fmt.Sprintf("已捕获 %s 截图（%dx%d，句柄 %s）", res.Scope, res.Width, res.Height, shotID)
	return &types.ToolResult{
		Success: true,
		Output:  summary,
		Data: map[string]any{
			"screenshot_id": shotID,
			"scope":         res.Scope,
			"width":         res.Width,
			"height":        res.Height,
			"bounds":        res.Bounds,
			"window":        res.Window,
		},
		Metadata: untrustedDesktopMeta(map[string]any{"screenshot_id": shotID}),
	}, nil
}

type elementActionTool struct{ b backend.Backend }

func (t *elementActionTool) Name() string        { return tool.ComputerElementAction }
func (t *elementActionTool) Description() string { return "Perform a UI Automation action (invoke, set_value, toggle, scroll) on a cached element_id without stealing foreground focus." }
func (t *elementActionTool) InputSchema() map[string]any { return elementActionSchema() }
func (t *elementActionTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *elementActionTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *elementActionTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *elementActionTool) Idempotent() bool            { return false }
func (t *elementActionTool) Preview(raw json.RawMessage) string { return previewElementAction(raw) }
func (t *elementActionTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		HWND      uint64                    `json:"hwnd"`
		ElementID string                    `json:"element_id"`
		Action    backend.ElementActionKind `json:"action"`
		Value     string                    `json:"value"`
		DeltaY    int                       `json:"delta_y"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.b.InvokeElement(ctx, backend.ElementActionRequest{
		TaskID:    tid,
		HWND:      in.HWND,
		ElementID: in.ElementID,
		Action:    in.Action,
		Value:     in.Value,
		DeltaY:    in.DeltaY,
	})
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: res.OK, Output: res.Message, Data: map[string]any{"method": res.Method, "window": res.Window}}, nil
}

type clickTool struct{ b backend.Backend }

func (t *clickTool) Name() string        { return tool.ComputerClick }
func (t *clickTool) Description() string { return "Click at window-relative or normalized (0..1) coordinates. Fallback when UI Automation element_action is unavailable." }
func (t *clickTool) InputSchema() map[string]any { return clickSchema() }
func (t *clickTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *clickTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *clickTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *clickTool) Idempotent() bool            { return false }
func (t *clickTool) Preview(raw json.RawMessage) string { return previewClick(raw) }
func (t *clickTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		HWND       uint64  `json:"hwnd"`
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		Normalized bool    `json:"normalized"`
		Button     string  `json:"button"`
		Background bool    `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.b.Click(ctx, backend.ClickRequest{
		TaskID:     tid,
		HWND:       in.HWND,
		X:          in.X,
		Y:          in.Y,
		Normalized: in.Normalized,
		Button:     in.Button,
		Background: in.Background,
	})
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: res.OK, Output: res.Message, Data: map[string]any{"method": res.Method, "window": res.Window}}, nil
}

type typeTextTool struct{ b backend.Backend }

func (t *typeTextTool) Name() string        { return tool.ComputerTypeText }
func (t *typeTextTool) Description() string { return "Type Unicode text into a target window. Sensitive/password targets are always blocked by policy." }
func (t *typeTextTool) InputSchema() map[string]any { return typeTextSchema() }
func (t *typeTextTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *typeTextTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *typeTextTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *typeTextTool) Idempotent() bool            { return false }
func (t *typeTextTool) Preview(raw json.RawMessage) string { return previewTypeText(raw) }
func (t *typeTextTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		HWND       uint64 `json:"hwnd"`
		Text       string `json:"text"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.b.TypeText(ctx, backend.TypeTextRequest{
		TaskID:     tid,
		HWND:       in.HWND,
		Text:       in.Text,
		Background: in.Background,
	})
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: res.OK, Output: res.Message, Data: map[string]any{"method": res.Method, "window": res.Window}}, nil
}

type keyComboTool struct{ b backend.Backend }

func (t *keyComboTool) Name() string        { return tool.ComputerKeyCombo }
func (t *keyComboTool) Description() string { return "Send a keyboard shortcut combination to a target window. Dangerous OS shortcuts are blocked or require L4 approval." }
func (t *keyComboTool) InputSchema() map[string]any { return keyComboSchema() }
func (t *keyComboTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *keyComboTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *keyComboTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *keyComboTool) Idempotent() bool            { return false }
func (t *keyComboTool) Preview(raw json.RawMessage) string { return previewKeyCombo(raw) }
func (t *keyComboTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		HWND       uint64   `json:"hwnd"`
		Keys       []string `json:"keys"`
		Background bool     `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.b.KeyCombo(ctx, backend.KeyComboRequest{
		TaskID:     tid,
		HWND:       in.HWND,
		Keys:       in.Keys,
		Background: in.Background,
	})
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: res.OK, Output: res.Message, Data: map[string]any{"method": res.Method, "window": res.Window}}, nil
}

type scrollTool struct{ b backend.Backend }

func (t *scrollTool) Name() string        { return tool.ComputerScroll }
func (t *scrollTool) Description() string { return "Scroll vertically within a target window." }
func (t *scrollTool) InputSchema() map[string]any { return scrollSchema() }
func (t *scrollTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *scrollTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *scrollTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *scrollTool) Idempotent() bool            { return false }
func (t *scrollTool) Preview(raw json.RawMessage) string { return previewScroll(raw) }
func (t *scrollTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		HWND       uint64  `json:"hwnd"`
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		Normalized bool    `json:"normalized"`
		DeltaY     int     `json:"delta_y"`
		Background bool    `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.b.Scroll(ctx, backend.ScrollRequest{
		TaskID:     tid,
		HWND:       in.HWND,
		X:          in.X,
		Y:          in.Y,
		Normalized: in.Normalized,
		DeltaY:     in.DeltaY,
		Background: in.Background,
	})
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: res.OK, Output: res.Message, Data: map[string]any{"method": res.Method, "window": res.Window}}, nil
}

type activateWindowTool struct{ b backend.Backend }

func (t *activateWindowTool) Name() string        { return tool.ComputerActivateWindow }
func (t *activateWindowTool) Description() string { return "Bring a target window to the foreground when foreground input is explicitly required." }
func (t *activateWindowTool) InputSchema() map[string]any { return activateWindowSchema() }
func (t *activateWindowTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *activateWindowTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *activateWindowTool) Timeout() time.Duration      { return defaultToolTimeout }
func (t *activateWindowTool) Idempotent() bool            { return false }
func (t *activateWindowTool) Preview(raw json.RawMessage) string { return previewActivateWindow(raw) }
func (t *activateWindowTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		HWND uint64 `json:"hwnd"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.b.ActivateWindow(ctx, tid, in.HWND)
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: res.OK, Output: res.Message, Data: map[string]any{"method": res.Method, "window": res.Window}}, nil
}
