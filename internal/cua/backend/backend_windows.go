//go:build windows

package backend

import (
	"context"
	"fmt"
	"time"

	"github.com/snowtraces/youyou/internal/cua/policy"
)

type windowsBackend struct {
	gate  *policy.Gate
	cache *ElementCache
	uia   *uiaWorker
}

// New constructs the pure-Go Windows desktop automation backend.
func New(gate *policy.Gate) Backend {
	if gate == nil {
		gate = policy.NewGate(policy.Hooks{})
	}
	return &windowsBackend{
		gate:  gate,
		cache: NewElementCache(2 * time.Minute),
		uia:   newUIAWorker(),
	}
}

func (b *windowsBackend) ListWindows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error) {
	dec := b.gate.Submit(ctx, policy.Operation{
		TaskID: policy.TaskIDFromContext(ctx),
		Kind:   policy.OpListWindows,
	})
	if dec.Action != policy.ActionAllow {
		return nil, &PolicyBlockedError{Decision: dec}
	}
	return enumTopLevelWindows(filter)
}

func (b *windowsBackend) InspectTree(ctx context.Context, taskID string, hwnd uint64, opts TreeOptions) (*UITreeSnapshot, error) {
	info, err := getWindowInfoByHWND(hwnd)
	if err != nil {
		return nil, err
	}
	dec := b.gate.Submit(ctx, policy.Operation{
		TaskID: taskID,
		Kind:   policy.OpInspectTree,
		Target: info.ToTarget(),
	})
	if dec.Action != policy.ActionAllow {
		return nil, &PolicyBlockedError{Decision: dec}
	}
	elements, truncated, err := b.uia.inspectTree(ctx, hwnd, opts)
	if err != nil {
		return nil, err
	}
	b.cache.Store(taskID, hwnd, elements)
	note := ""
	if truncated {
		note = "控件树超过深度/节点/超时上限，已截断"
	}
	return &UITreeSnapshot{
		Window:    info,
		Elements:  elements,
		Truncated: truncated,
		Note:      note,
		Captured:  time.Now().UTC(),
	}, nil
}

func (b *windowsBackend) Screenshot(ctx context.Context, taskID string, opts CaptureOptions) (*CaptureResult, error) {
	scope := opts.Scope
	if scope == "" {
		if opts.HWND != 0 {
			scope = CaptureWindow
		} else if opts.Region != nil {
			scope = CaptureRegion
		} else {
			scope = CaptureScreen
		}
	}
	var (
		info   WindowInfo
		target policy.Target
		err    error
	)
	if scope == CaptureWindow || opts.HWND != 0 {
		info, err = getWindowInfoByHWND(opts.HWND)
		if err != nil {
			return nil, err
		}
		target = info.ToTarget()
	} else {
		// Check visible windows intersecting the requested capture bounds so
		// region/screen captures cannot silently bypass sensitive-app blocking.
		captureBounds := virtualScreenBounds()
		if scope == CaptureRegion && opts.Region != nil {
			captureBounds = *opts.Region
		}
		if wins, listErr := enumTopLevelWindows(WindowFilter{Limit: 100}); listErr == nil {
			for _, w := range wins {
				if !rectsIntersect(w.Bounds, captureBounds) {
					continue
				}
				probe := b.gate.Submit(ctx, policy.Operation{
					TaskID: taskID,
					Kind:   policy.OpScreenshot,
					Target: w.ToTarget(),
				})
				if probe.Action != policy.ActionAllow {
					return nil, &PolicyBlockedError{Decision: probe}
				}
			}
		}
	}
	dec := b.gate.Submit(ctx, policy.Operation{
		TaskID: taskID,
		Kind:   policy.OpScreenshot,
		Target: target,
	})
	if dec.Action != policy.ActionAllow {
		return nil, &PolicyBlockedError{Decision: dec}
	}

	switch scope {
	case CaptureWindow:
		return captureWindowNative(opts.HWND, info)
	case CaptureRegion:
		if opts.Region == nil {
			return nil, fmt.Errorf("region 截图需要指定 region 参数")
		}
		return captureRectNative(*opts.Region, string(CaptureRegion), info)
	default:
		return captureRectNative(virtualScreenBounds(), string(CaptureScreen), info)
	}
}

func (b *windowsBackend) InvokeElement(ctx context.Context, req ElementActionRequest) (*ActionResult, error) {
	info, err := getWindowInfoByHWND(req.HWND)
	if err != nil {
		return nil, err
	}
	el, ok := b.cache.Lookup(req.TaskID, req.HWND, req.ElementID)
	if !ok || el.RuntimeID == "" {
		return nil, ErrElementStale
	}
	kind := policy.OpUIAInvoke
	switch req.Action {
	case ElementActionSetValue:
		kind = policy.OpUIASetValue
	case ElementActionToggle:
		kind = policy.OpUIAToggle
	case ElementActionScroll:
		kind = policy.OpUIAScroll
	}
	target := info.ToTarget()
	target.ControlType = el.ControlType
	target.ControlName = el.Name
	target.IsPassword = el.IsPassword

	op := policy.Operation{
		TaskID:     req.TaskID,
		Kind:       kind,
		Target:     target,
		Text:       req.Value,
		Background: true,
	}
	if err := b.checkWrite(ctx, op); err != nil {
		return nil, err
	}
	if err := b.uia.performElementAction(ctx, req.HWND, el.RuntimeID, req.Action, req.Value, req.DeltaY); err != nil {
		return nil, err
	}
	return &ActionResult{
		OK:      true,
		Method:  "uia",
		Message: fmt.Sprintf("已通过 UIA 执行 %s（控件 %s）", req.Action, req.ElementID),
		Window:  info,
	}, nil
}

func (b *windowsBackend) Click(ctx context.Context, req ClickRequest) (*ActionResult, error) {
	info, err := getWindowInfoByHWND(req.HWND)
	if err != nil {
		return nil, err
	}
	op := policy.Operation{
		TaskID:     req.TaskID,
		Kind:       policy.OpClick,
		Target:     info.ToTarget(),
		Background: req.Background,
	}
	if err := b.checkWrite(ctx, op); err != nil {
		return nil, err
	}
	relX, relY, absX, absY := ResolvePoint(info.Bounds, req.X, req.Y, req.Normalized)
	method, err := clickNative(req.HWND, relX, relY, absX, absY, req.Button, req.Background)
	if err != nil {
		return nil, err
	}
	return &ActionResult{
		OK:      true,
		Method:  method,
		Message: fmt.Sprintf("已在坐标 (%d, %d) 执行点击", relX, relY),
		Window:  info,
	}, nil
}

func (b *windowsBackend) TypeText(ctx context.Context, req TypeTextRequest) (*ActionResult, error) {
	info, err := getWindowInfoByHWND(req.HWND)
	if err != nil {
		return nil, err
	}
	op := policy.Operation{
		TaskID:     req.TaskID,
		Kind:       policy.OpTypeText,
		Target:     info.ToTarget(),
		Text:       req.Text,
		Background: req.Background,
	}
	if err := b.checkWrite(ctx, op); err != nil {
		return nil, err
	}
	method, err := typeTextNative(req.HWND, req.Text, req.Background)
	if err != nil {
		return nil, err
	}
	return &ActionResult{
		OK:      true,
		Method:  method,
		Message: fmt.Sprintf("已输入 %d 个字符", len([]rune(req.Text))),
		Window:  info,
	}, nil
}

func (b *windowsBackend) KeyCombo(ctx context.Context, req KeyComboRequest) (*ActionResult, error) {
	info, err := getWindowInfoByHWND(req.HWND)
	if err != nil {
		return nil, err
	}
	op := policy.Operation{
		TaskID:     req.TaskID,
		Kind:       policy.OpKeyCombo,
		Target:     info.ToTarget(),
		Keys:       req.Keys,
		Background: req.Background,
	}
	if err := b.checkWrite(ctx, op); err != nil {
		return nil, err
	}
	method, err := keyComboNative(req.Keys, req.Background)
	if err != nil {
		return nil, err
	}
	return &ActionResult{
		OK:      true,
		Method:  method,
		Message: fmt.Sprintf("已发送快捷键 %v", req.Keys),
		Window:  info,
	}, nil
}

func (b *windowsBackend) Scroll(ctx context.Context, req ScrollRequest) (*ActionResult, error) {
	info, err := getWindowInfoByHWND(req.HWND)
	if err != nil {
		return nil, err
	}
	op := policy.Operation{
		TaskID:     req.TaskID,
		Kind:       policy.OpScroll,
		Target:     info.ToTarget(),
		Background: req.Background,
	}
	if err := b.checkWrite(ctx, op); err != nil {
		return nil, err
	}
	_, _, absX, absY := ResolvePoint(info.Bounds, req.X, req.Y, req.Normalized)
	method, err := scrollNative(req.HWND, absX, absY, req.DeltaY, req.Background)
	if err != nil {
		return nil, err
	}
	return &ActionResult{
		OK:      true,
		Method:  method,
		Message: fmt.Sprintf("已执行滚轮滚动（deltaY=%d）", req.DeltaY),
		Window:  info,
	}, nil
}

func (b *windowsBackend) ActivateWindow(ctx context.Context, taskID string, hwnd uint64) (*ActionResult, error) {
	info, err := getWindowInfoByHWND(hwnd)
	if err != nil {
		return nil, err
	}
	op := policy.Operation{
		TaskID: taskID,
		Kind:   policy.OpActivate,
		Target: info.ToTarget(),
	}
	if err := b.checkWrite(ctx, op); err != nil {
		return nil, err
	}
	if err := activateWindowNative(hwnd); err != nil {
		return nil, err
	}
	return &ActionResult{
		OK:      true,
		Method:  "win32",
		Message: fmt.Sprintf("已激活窗口：%s", info.Title),
		Window:  info,
	}, nil
}

func (b *windowsBackend) checkWrite(ctx context.Context, op policy.Operation) error {
	if dec := b.gate.Submit(ctx, op); dec.Action != policy.ActionAllow {
		return &PolicyBlockedError{Decision: dec}
	}
	if dec := b.gate.Prepare(ctx, op); dec.Action != policy.ActionAllow {
		return &PolicyBlockedError{Decision: dec}
	}
	return nil
}

func rectsIntersect(a, b Rect) bool {
	if a.Width <= 0 || a.Height <= 0 || b.Width <= 0 || b.Height <= 0 {
		return false
	}
	return a.X < b.X+b.Width && a.X+a.Width > b.X && a.Y < b.Y+b.Height && a.Y+a.Height > b.Y
}
