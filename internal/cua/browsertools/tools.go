// Package browsertools adapts internal/cua/browser.Manager to internal/tool.Tool.
package browsertools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/snowtraces/youyou/internal/cua/browser"
	"github.com/snowtraces/youyou/internal/cua/policy"
	cuatools "github.com/snowtraces/youyou/internal/cua/tools"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

const defaultTimeout = 20 * time.Second

func untrustedBrowserMeta(extra map[string]any) map[string]any {
	meta := map[string]any{
		"untrusted":    true,
		"content_kind": "browser-page-content",
	}
	for k, v := range extra {
		meta[k] = v
	}
	return meta
}

func failureFromError(err error) *types.ToolResult {
	var blocked *browser.PolicyBlockedError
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
	return &types.ToolResult{Success: false, Error: err.Error()}
}

func requireTaskID(ctx context.Context) (string, error) {
	tid := policy.TaskIDFromContext(ctx)
	if tid == "" {
		return "", policy.ErrTaskIDRequired
	}
	return tid, nil
}

// NewAll builds all 14 browser.* tool adapters.
func NewAll(mgr *browser.Manager, shots *cuatools.ScreenshotStore) []tool.Tool {
	if shots == nil {
		shots = cuatools.NewScreenshotStore()
	}
	return []tool.Tool{
		&listTargetsTool{mgr: mgr},
		&attachTool{mgr: mgr},
		&launchTool{mgr: mgr},
		&closeTool{mgr: mgr},
		&snapshotTool{mgr: mgr},
		&screenshotTool{mgr: mgr, shots: shots},
		&navigateTool{mgr: mgr},
		&clickTool{mgr: mgr},
		&typeTextTool{mgr: mgr},
		&scrollTool{mgr: mgr},
		&keyPressTool{mgr: mgr},
		&consoleTool{mgr: mgr},
		&networkTool{mgr: mgr},
		&evaluateTool{mgr: mgr},
	}
}

type listTargetsTool struct{ mgr *browser.Manager }

func (t *listTargetsTool) Name() string        { return tool.BrowserListTargets }
func (t *listTargetsTool) Description() string { return "List Browser, Electron, and Node.js (--inspect) targets on a local or remote CDP debugging endpoint." }
func (t *listTargetsTool) InputSchema() map[string]any { return listTargetsSchema() }
func (t *listTargetsTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *listTargetsTool) RiskLevel() types.RiskLevel  { return types.RiskL0 }
func (t *listTargetsTool) Timeout() time.Duration      { return defaultTimeout }
func (t *listTargetsTool) Idempotent() bool            { return true }
func (t *listTargetsTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	ep, targets, err := t.mgr.ListTargets(ctx, in.Endpoint)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(targets)
	return &types.ToolResult{
		Success:  true,
		Output:   string(out),
		Data:     map[string]any{"endpoint": ep, "targets": targets, "count": len(targets)},
		Metadata: untrustedBrowserMeta(nil),
	}, nil
}

type attachTool struct{ mgr *browser.Manager }

func (t *attachTool) Name() string        { return tool.BrowserAttach }
func (t *attachTool) Description() string { return "Attach to an existing Browser, Electron, or Node.js CDP target (local or remote)." }
func (t *attachTool) InputSchema() map[string]any { return attachSchema() }
func (t *attachTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *attachTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *attachTool) Timeout() time.Duration      { return defaultTimeout }
func (t *attachTool) Idempotent() bool            { return false }
func (t *attachTool) Preview(raw json.RawMessage) string { return previewAttach(raw) }
func (t *attachTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		Endpoint     string `json:"endpoint"`
		TargetID     string `json:"target_id"`
		DailyProfile bool   `json:"daily_profile"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	info, err := t.mgr.Attach(ctx, tid, in.Endpoint, in.TargetID, in.DailyProfile)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(info)
	return &types.ToolResult{Success: true, Output: string(out), Data: map[string]any{"session": info}}, nil
}

type launchTool struct{ mgr *browser.Manager }

func (t *launchTool) Name() string        { return tool.BrowserLaunch }
func (t *launchTool) Description() string { return "Launch a local Chrome or Edge browser (optionally reusing the user's daily profile) and attach a CDP session." }
func (t *launchTool) InputSchema() map[string]any { return launchSchema() }
func (t *launchTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *launchTool) RiskLevel() types.RiskLevel  { return types.RiskL3 }
func (t *launchTool) Timeout() time.Duration      { return 30 * time.Second }
func (t *launchTool) Idempotent() bool            { return false }
func (t *launchTool) Preview(raw json.RawMessage) string { return previewLaunch(raw) }
func (t *launchTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in browser.LaunchOptions
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
		}
	}
	info, err := t.mgr.Launch(ctx, tid, in)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(info)
	return &types.ToolResult{Success: true, Output: string(out), Data: map[string]any{"session": info}}, nil
}

type closeTool struct{ mgr *browser.Manager }

func (t *closeTool) Name() string        { return tool.BrowserClose }
func (t *closeTool) Description() string { return "Close an active browser/Electron/Node CDP session and release its resources." }
func (t *closeTool) InputSchema() map[string]any { return sessionOnlySchema() }
func (t *closeTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *closeTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *closeTool) Timeout() time.Duration      { return defaultTimeout }
func (t *closeTool) Idempotent() bool            { return true }
func (t *closeTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	ok := t.mgr.CloseSession(in.SessionID)
	return &types.ToolResult{Success: ok, Output: fmt.Sprintf("会话 %s 关闭结果: %v", in.SessionID, ok)}, nil
}

type snapshotTool struct{ mgr *browser.Manager }

func (t *snapshotTool) Name() string        { return tool.BrowserSnapshot }
func (t *snapshotTool) Description() string { return "Capture a bounded Accessibility tree snapshot of a page with short element refs (r1, r2...) for click/type_text." }
func (t *snapshotTool) InputSchema() map[string]any { return snapshotSchema() }
func (t *snapshotTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *snapshotTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *snapshotTool) Timeout() time.Duration      { return defaultTimeout }
func (t *snapshotTool) Idempotent() bool            { return true }
func (t *snapshotTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		SessionID string `json:"session_id"`
		MaxNodes  int    `json:"max_nodes"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	snap, err := t.mgr.Snapshot(ctx, policy.TaskIDFromContext(ctx), in.SessionID, browser.SnapshotOptions{MaxNodes: in.MaxNodes})
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(snap)
	return &types.ToolResult{
		Success:  true,
		Output:   string(out),
		Data:     map[string]any{"snapshot": snap},
		Metadata: untrustedBrowserMeta(map[string]any{"session_id": in.SessionID}),
	}, nil
}

type screenshotTool struct {
	mgr   *browser.Manager
	shots *cuatools.ScreenshotStore
}

func (t *screenshotTool) Name() string        { return tool.BrowserScreenshot }
func (t *screenshotTool) Description() string { return "Capture a PNG screenshot of a Browser or Electron page and store it in ScreenshotStore." }
func (t *screenshotTool) InputSchema() map[string]any { return screenshotSchema() }
func (t *screenshotTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *screenshotTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *screenshotTool) Timeout() time.Duration      { return defaultTimeout }
func (t *screenshotTool) Idempotent() bool            { return true }
func (t *screenshotTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		SessionID string `json:"session_id"`
		FullPage  bool   `json:"full_page"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	tid := policy.TaskIDFromContext(ctx)
	res, err := t.mgr.Screenshot(ctx, tid, in.SessionID, in.FullPage)
	if err != nil {
		return failureFromError(err), nil
	}
	shotID := t.shots.Put(tid, res.PNG, res.Width, res.Height)
	return &types.ToolResult{
		Success: true,
		Output:  fmt.Sprintf("已捕获页面截图（%dx%d，句柄 %s）", res.Width, res.Height, shotID),
		Data: map[string]any{
			"screenshot_id": shotID,
			"width":         res.Width,
			"height":        res.Height,
			"session_id":    in.SessionID,
		},
		Metadata: untrustedBrowserMeta(map[string]any{"screenshot_id": shotID}),
	}, nil
}

type navigateTool struct{ mgr *browser.Manager }

func (t *navigateTool) Name() string        { return tool.BrowserNavigate }
func (t *navigateTool) Description() string { return "Navigate an attached Browser/Electron page to a URL." }
func (t *navigateTool) InputSchema() map[string]any { return navigateSchema() }
func (t *navigateTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *navigateTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *navigateTool) Timeout() time.Duration      { return defaultTimeout }
func (t *navigateTool) Idempotent() bool            { return false }
func (t *navigateTool) Preview(raw json.RawMessage) string { return previewNavigate(raw) }
func (t *navigateTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		SessionID string `json:"session_id"`
		URL       string `json:"url"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	msg, err := t.mgr.Navigate(ctx, tid, in.SessionID, in.URL)
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: true, Output: msg}, nil
}

type clickTool struct{ mgr *browser.Manager }

func (t *clickTool) Name() string        { return tool.BrowserClick }
func (t *clickTool) Description() string { return "Click an element ref returned by browser.snapshot." }
func (t *clickTool) InputSchema() map[string]any { return clickSchema() }
func (t *clickTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *clickTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *clickTool) Timeout() time.Duration      { return defaultTimeout }
func (t *clickTool) Idempotent() bool            { return false }
func (t *clickTool) Preview(raw json.RawMessage) string { return previewClick(raw) }
func (t *clickTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		SessionID string `json:"session_id"`
		Ref       string `json:"ref"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	msg, err := t.mgr.ClickRef(ctx, tid, in.SessionID, in.Ref)
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: true, Output: msg}, nil
}

type typeTextTool struct{ mgr *browser.Manager }

func (t *typeTextTool) Name() string        { return tool.BrowserTypeText }
func (t *typeTextTool) Description() string { return "Focus a snapshot element ref and type text. Password fields are always blocked." }
func (t *typeTextTool) InputSchema() map[string]any { return typeTextSchema() }
func (t *typeTextTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *typeTextTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *typeTextTool) Timeout() time.Duration      { return defaultTimeout }
func (t *typeTextTool) Idempotent() bool            { return false }
func (t *typeTextTool) Preview(raw json.RawMessage) string { return previewTypeText(raw) }
func (t *typeTextTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		SessionID string `json:"session_id"`
		Ref       string `json:"ref"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	msg, err := t.mgr.TypeRef(ctx, tid, in.SessionID, in.Ref, in.Text)
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: true, Output: msg}, nil
}

type scrollTool struct{ mgr *browser.Manager }

func (t *scrollTool) Name() string        { return tool.BrowserScroll }
func (t *scrollTool) Description() string { return "Scroll a Browser or Electron page vertically." }
func (t *scrollTool) InputSchema() map[string]any { return scrollSchema() }
func (t *scrollTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *scrollTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *scrollTool) Timeout() time.Duration      { return defaultTimeout }
func (t *scrollTool) Idempotent() bool            { return false }
func (t *scrollTool) Preview(raw json.RawMessage) string { return previewScroll(raw) }
func (t *scrollTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		SessionID string `json:"session_id"`
		DeltaY    int    `json:"delta_y"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	msg, err := t.mgr.Scroll(ctx, tid, in.SessionID, in.DeltaY)
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: true, Output: msg}, nil
}

type keyPressTool struct{ mgr *browser.Manager }

func (t *keyPressTool) Name() string        { return tool.BrowserKeyPress }
func (t *keyPressTool) Description() string { return "Send a keyboard key event (e.g. Enter, Escape, Tab) to a Browser or Electron page." }
func (t *keyPressTool) InputSchema() map[string]any { return keyPressSchema() }
func (t *keyPressTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *keyPressTool) RiskLevel() types.RiskLevel  { return types.RiskL2 }
func (t *keyPressTool) Timeout() time.Duration      { return defaultTimeout }
func (t *keyPressTool) Idempotent() bool            { return false }
func (t *keyPressTool) Preview(raw json.RawMessage) string { return previewKeyPress(raw) }
func (t *keyPressTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		SessionID string `json:"session_id"`
		Key       string `json:"key"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	msg, err := t.mgr.KeyPress(ctx, tid, in.SessionID, in.Key)
	if err != nil {
		return failureFromError(err), nil
	}
	return &types.ToolResult{Success: true, Output: msg}, nil
}

type consoleTool struct{ mgr *browser.Manager }

func (t *consoleTool) Name() string        { return tool.BrowserConsole }
func (t *consoleTool) Description() string { return "Read recent console messages and runtime exceptions collected from a Browser, Electron, or Node.js session." }
func (t *consoleTool) InputSchema() map[string]any { return limitSchema() }
func (t *consoleTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *consoleTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *consoleTool) Timeout() time.Duration      { return defaultTimeout }
func (t *consoleTool) Idempotent() bool            { return true }
func (t *consoleTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	entries, err := t.mgr.ConsoleEntries(ctx, policy.TaskIDFromContext(ctx), in.SessionID, in.Limit)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(entries)
	return &types.ToolResult{
		Success:  true,
		Output:   string(out),
		Data:     map[string]any{"entries": entries, "count": len(entries)},
		Metadata: untrustedBrowserMeta(map[string]any{"session_id": in.SessionID}),
	}, nil
}

type networkTool struct{ mgr *browser.Manager }

func (t *networkTool) Name() string        { return tool.BrowserNetwork }
func (t *networkTool) Description() string { return "Read recent failed network requests (4xx/5xx or loadingFailed) from a Browser or Electron session." }
func (t *networkTool) InputSchema() map[string]any { return limitSchema() }
func (t *networkTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *networkTool) RiskLevel() types.RiskLevel  { return types.RiskL1 }
func (t *networkTool) Timeout() time.Duration      { return defaultTimeout }
func (t *networkTool) Idempotent() bool            { return true }
func (t *networkTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	fails, err := t.mgr.NetworkFailures(ctx, policy.TaskIDFromContext(ctx), in.SessionID, in.Limit)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(fails)
	return &types.ToolResult{
		Success:  true,
		Output:   string(out),
		Data:     map[string]any{"failures": fails, "count": len(fails)},
		Metadata: untrustedBrowserMeta(map[string]any{"session_id": in.SessionID}),
	}, nil
}

type evaluateTool struct{ mgr *browser.Manager }

func (t *evaluateTool) Name() string        { return tool.BrowserEvaluate }
func (t *evaluateTool) Description() string { return "Evaluate a JS expression in Browser, Electron, or Node.js V8 Inspector. Always requires explicit L3/L4 approval." }
func (t *evaluateTool) InputSchema() map[string]any { return evaluateSchema() }
func (t *evaluateTool) OutputSchema() map[string]any { return genericOutputSchema() }
func (t *evaluateTool) RiskLevel() types.RiskLevel  { return types.RiskL3 }
func (t *evaluateTool) Timeout() time.Duration      { return defaultTimeout }
func (t *evaluateTool) Idempotent() bool            { return false }
func (t *evaluateTool) Preview(raw json.RawMessage) string { return previewEvaluate(raw) }
func (t *evaluateTool) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	tid, err := requireTaskID(ctx)
	if err != nil {
		return failureFromError(err), nil
	}
	var in struct {
		SessionID    string `json:"session_id"`
		Expression   string `json:"expression"`
		AwaitPromise bool   `json:"await_promise"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效参数: " + err.Error()}, nil
	}
	res, err := t.mgr.Evaluate(ctx, tid, in.SessionID, in.Expression, in.AwaitPromise)
	if err != nil {
		return failureFromError(err), nil
	}
	out, _ := json.Marshal(res)
	return &types.ToolResult{
		Success:  !res.IsException,
		Output:   string(out),
		Data:     map[string]any{"result": res},
		Metadata: untrustedBrowserMeta(map[string]any{"session_id": in.SessionID}),
	}, nil
}
