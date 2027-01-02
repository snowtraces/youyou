// Package backend defines the platform-agnostic desktop automation primitives
// used by Computer Use tools. On Windows it uses pure Go Win32 + COM UI
// Automation calls with zero external runtime dependencies.
package backend

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/internal/cua/policy"
)

var (
	// ErrPlatformUnsupported is returned on non-Windows platforms.
	ErrPlatformUnsupported = errors.New("当前平台暂不支持原生 Computer Use（仅支持 Windows 10/11）")
	// ErrElementStale is returned when a cached UIA element_id is missing or no
	// longer valid on the target window. Callers should re-run inspect_tree.
	ErrElementStale = errors.New("目标 UI 控件已失效或不在缓存中，请重新读取控件树（computer.inspect_tree）")
	// ErrBackgroundUnsupported is returned when background input cannot be
	// delivered reliably without stealing foreground focus.
	ErrBackgroundUnsupported = errors.New("目标窗口不支持无焦点后台输入，请显式激活前台窗口或改用 UIA 控件动作")
	// ErrWindowNotFound is returned when the specified HWND is invalid or closed.
	ErrWindowNotFound = errors.New("目标窗口不存在或已关闭")
)

// PolicyBlockedError wraps a non-allow policy.Decision so callers can inspect
// whether approval is required or the operation was denied.
type PolicyBlockedError struct {
	Decision policy.Decision
}

func (e *PolicyBlockedError) Error() string {
	return e.Decision.Reason
}

// Rect is a rectangle in screen physical pixels.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// WindowInfo describes one visible top-level window.
type WindowInfo struct {
	HWND        uint64  `json:"hwnd"`
	PID         uint32  `json:"pid"`
	ProcessName string  `json:"process_name"`
	ProcessPath string  `json:"process_path,omitempty"`
	Title       string  `json:"title"`
	ClassName   string  `json:"class_name"`
	Bounds      Rect    `json:"bounds"`
	DPI         uint32  `json:"dpi"`
	Scale       float64 `json:"scale"`
	IsElevated  bool    `json:"is_elevated,omitempty"`
	IsMinimized bool    `json:"is_minimized,omitempty"`
	IsActive    bool    `json:"is_active,omitempty"`
}

// ToTarget converts WindowInfo into a policy.Target.
func (w WindowInfo) ToTarget() policy.Target {
	return policy.Target{
		ProcessName: w.ProcessName,
		ProcessPath: w.ProcessPath,
		PID:         w.PID,
		WindowTitle: w.Title,
		WindowClass: w.ClassName,
		HWND:        w.HWND,
		IsElevated:  w.IsElevated,
	}
}

// WindowFilter narrows ListWindows results.
type WindowFilter struct {
	ProcessName string `json:"process_name,omitempty"`
	Title       string `json:"title,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// TreeOptions bounds UI Automation tree traversal to avoid stalling on huge DOMs.
type TreeOptions struct {
	MaxDepth int           `json:"max_depth,omitempty"`
	MaxNodes int           `json:"max_nodes,omitempty"`
	Timeout  time.Duration `json:"timeout,omitempty"`
}

func (o TreeOptions) Normalized() TreeOptions {
	if o.MaxDepth <= 0 {
		o.MaxDepth = 5
	}
	if o.MaxDepth > 12 {
		o.MaxDepth = 12
	}
	if o.MaxNodes <= 0 {
		o.MaxNodes = 250
	}
	if o.MaxNodes > 1000 {
		o.MaxNodes = 1000
	}
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	return o
}

// UIElement describes one structured UI Automation control node.
// When IsPassword is true, Value is always redacted to empty string.
type UIElement struct {
	ElementID    string   `json:"element_id"`
	ParentID     string   `json:"parent_id,omitempty"`
	Depth        int      `json:"depth"`
	ControlType  string   `json:"control_type"`
	Name         string   `json:"name,omitempty"`
	AutomationID string   `json:"automation_id,omitempty"`
	ClassName    string   `json:"class_name,omitempty"`
	Value        string   `json:"value,omitempty"`
	Bounds       Rect     `json:"bounds"`
	Enabled      bool     `json:"enabled"`
	Offscreen    bool     `json:"offscreen,omitempty"`
	IsPassword   bool     `json:"is_password,omitempty"`
	Patterns     []string `json:"patterns,omitempty"`
	RuntimeID    string   `json:"-"`
}

// UITreeSnapshot is the bounded UI Automation snapshot of one window.
type UITreeSnapshot struct {
	Window    WindowInfo  `json:"window"`
	Elements  []UIElement `json:"elements"`
	Truncated bool        `json:"truncated,omitempty"`
	Note      string      `json:"note,omitempty"`
	Captured  time.Time   `json:"captured_at"`
}

// CaptureScope defines what area Screenshot captures.
type CaptureScope string

const (
	CaptureWindow CaptureScope = "window"
	CaptureRegion CaptureScope = "region"
	CaptureScreen CaptureScope = "screen"
)

// CaptureOptions configures Screenshot.
type CaptureOptions struct {
	Scope  CaptureScope `json:"scope"`
	HWND   uint64       `json:"hwnd,omitempty"`
	Region *Rect        `json:"region,omitempty"`
}

// CaptureResult holds raw PNG bytes and exact geometry metadata.
type CaptureResult struct {
	PNG        []byte     `json:"-"`
	Width      int        `json:"width"`
	Height     int        `json:"height"`
	Scope      string     `json:"scope"`
	Window     WindowInfo `json:"window,omitempty"`
	Bounds     Rect       `json:"bounds"`
	CapturedAt time.Time  `json:"captured_at"`
}

// ElementActionKind defines supported UIA pattern actions.
type ElementActionKind string

const (
	ElementActionInvoke   ElementActionKind = "invoke"
	ElementActionSetValue ElementActionKind = "set_value"
	ElementActionToggle   ElementActionKind = "toggle"
	ElementActionScroll   ElementActionKind = "scroll"
)

// ElementActionRequest targets a cached UIA element_id.
type ElementActionRequest struct {
	TaskID    string            `json:"task_id"`
	HWND      uint64            `json:"hwnd"`
	ElementID string            `json:"element_id"`
	Action    ElementActionKind `json:"action"`
	Value     string            `json:"-"`
	DeltaY    int               `json:"delta_y,omitempty"`
}

// ClickRequest clicks at normalized (0..1) or window-relative coordinates.
type ClickRequest struct {
	TaskID     string  `json:"task_id"`
	HWND       uint64  `json:"hwnd"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Normalized bool    `json:"normalized"`
	Button     string  `json:"button,omitempty"` // "left" (default), "right", "double"
	Background bool    `json:"background"`
}

// TypeTextRequest sends text input to a window.
type TypeTextRequest struct {
	TaskID     string `json:"task_id"`
	HWND       uint64 `json:"hwnd"`
	Text       string `json:"-"`
	Background bool   `json:"background"`
}

// KeyComboRequest sends a key combination such as ["ctrl", "c"].
type KeyComboRequest struct {
	TaskID     string   `json:"task_id"`
	HWND       uint64   `json:"hwnd"`
	Keys       []string `json:"keys"`
	Background bool     `json:"background"`
}

// ScrollRequest sends a wheel scroll event at optional coordinates.
type ScrollRequest struct {
	TaskID     string  `json:"task_id"`
	HWND       uint64  `json:"hwnd"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Normalized bool    `json:"normalized"`
	DeltaY     int     `json:"delta_y"`
	Background bool    `json:"background"`
}

// ActionResult is returned by all mutating backend operations.
type ActionResult struct {
	OK      bool       `json:"ok"`
	Method  string     `json:"method"` // "uia", "postmessage", "sendinput", "win32"
	Message string     `json:"message"`
	Window  WindowInfo `json:"window,omitempty"`
}

// Backend is the unified native desktop automation contract.
type Backend interface {
	ListWindows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error)
	InspectTree(ctx context.Context, taskID string, hwnd uint64, opts TreeOptions) (*UITreeSnapshot, error)
	Screenshot(ctx context.Context, taskID string, opts CaptureOptions) (*CaptureResult, error)
	InvokeElement(ctx context.Context, req ElementActionRequest) (*ActionResult, error)
	Click(ctx context.Context, req ClickRequest) (*ActionResult, error)
	TypeText(ctx context.Context, req TypeTextRequest) (*ActionResult, error)
	KeyCombo(ctx context.Context, req KeyComboRequest) (*ActionResult, error)
	Scroll(ctx context.Context, req ScrollRequest) (*ActionResult, error)
	ActivateWindow(ctx context.Context, taskID string, hwnd uint64) (*ActionResult, error)
}

// ResolvePoint converts either normalized (0..1) or pixel coordinates relative
// to bounds into clamped window-relative (relX, relY) and screen (absX, absY).
func ResolvePoint(bounds Rect, x, y float64, normalized bool) (relX, relY, absX, absY int) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return 0, 0, bounds.X, bounds.Y
	}
	if normalized {
		nx := math.Max(0, math.Min(1, x))
		ny := math.Max(0, math.Min(1, y))
		relX = int(math.Round(nx * float64(bounds.Width-1)))
		relY = int(math.Round(ny * float64(bounds.Height-1)))
	} else {
		relX = int(math.Round(x))
		relY = int(math.Round(y))
		if relX < 0 {
			relX = 0
		}
		if relY < 0 {
			relY = 0
		}
		if relX >= bounds.Width {
			relX = bounds.Width - 1
		}
		if relY >= bounds.Height {
			relY = bounds.Height - 1
		}
	}
	return relX, relY, bounds.X + relX, bounds.Y + relY
}

// ElementCache maps short element IDs (e.g. "e1") within a task+window to their
// latest inspected UIElement metadata and RuntimeId.
type ElementCache struct {
	mu      sync.RWMutex
	entries map[string]cachedSnapshot
	ttl     time.Duration
}

type cachedSnapshot struct {
	createdAt time.Time
	elements  map[string]UIElement
}

// NewElementCache creates an ElementCache with the given TTL.
func NewElementCache(ttl time.Duration) *ElementCache {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	return &ElementCache{
		entries: make(map[string]cachedSnapshot),
		ttl:     ttl,
	}
}

func cacheKey(taskID string, hwnd uint64) string {
	return fmt.Sprintf("%s|%d", strings.TrimSpace(taskID), hwnd)
}

// Store replaces the cached elements for (taskID, hwnd).
func (c *ElementCache) Store(taskID string, hwnd uint64, elements []UIElement) {
	key := cacheKey(taskID, hwnd)
	m := make(map[string]UIElement, len(elements))
	for _, el := range elements {
		m[el.ElementID] = el
	}
	c.mu.Lock()
	c.entries[key] = cachedSnapshot{createdAt: time.Now(), elements: m}
	c.mu.Unlock()
}

// Lookup fetches a non-expired element by ID.
func (c *ElementCache) Lookup(taskID string, hwnd uint64, elementID string) (UIElement, bool) {
	key := cacheKey(taskID, hwnd)
	c.mu.RLock()
	snap, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || time.Since(snap.createdAt) > c.ttl {
		return UIElement{}, false
	}
	el, ok := snap.elements[strings.TrimSpace(elementID)]
	return el, ok
}

// ClearTask removes all cached snapshots owned by taskID.
func (c *ElementCache) ClearTask(taskID string) {
	prefix := strings.TrimSpace(taskID) + "|"
	c.mu.Lock()
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

// MatchesFilter checks whether info satisfies filter.
func MatchesFilter(info WindowInfo, filter WindowFilter) bool {
	if pf := strings.ToLower(strings.TrimSpace(filter.ProcessName)); pf != "" {
		if !strings.Contains(strings.ToLower(info.ProcessName), pf) {
			return false
		}
	}
	if tf := strings.ToLower(strings.TrimSpace(filter.Title)); tf != "" {
		if !strings.Contains(strings.ToLower(info.Title), tf) {
			return false
		}
	}
	return true
}
