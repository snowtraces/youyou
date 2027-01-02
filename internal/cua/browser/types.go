// Package browser implements session lifecycle management and high-level
// semantic DOM / AXTree / runtime primitives for Browser (Chrome/Edge/Chromium),
// Electron, and Node.js (--inspect) targets over pure-Go CDP.
package browser

import (
	"errors"
	"time"

	"github.com/snowtraces/youyou/internal/cua/browserpolicy"
	"github.com/snowtraces/youyou/internal/cua/cdp"
	"github.com/snowtraces/youyou/internal/cua/policy"
)

var (
	// ErrSessionNotFound is returned when the requested session ID is unknown or closed.
	ErrSessionNotFound = errors.New("浏览器/调试会话不存在或已关闭，请先执行 browser.attach 或 browser.launch")
	// ErrRefStale is returned when a snapshot element ref is missing or expired.
	ErrRefStale = errors.New("目标元素引用 ref 已失效或不存在，请重新调用 browser.snapshot")
	// ErrBrowserNotFound is returned when no local Chrome/Edge binary can be located.
	ErrBrowserNotFound = errors.New("未在本机找到 Chrome 或 Edge 可执行文件")
)

// PolicyBlockedError wraps a non-allow policy.Decision.
type PolicyBlockedError struct {
	Decision policy.Decision
}

func (e *PolicyBlockedError) Error() string {
	return e.Decision.Reason
}

// SessionInfo describes an active CDP session attached to a Browser, Electron,
// or Node.js target.
type SessionInfo struct {
	SessionID   string         `json:"session_id"`
	TaskID      string         `json:"task_id"`
	Endpoint    string         `json:"endpoint"`
	IsLoopback  bool           `json:"is_loopback"`
	TargetID    string         `json:"target_id"`
	TargetKind  cdp.TargetKind `json:"target_kind"`
	Title       string         `json:"title,omitempty"`
	URL         string         `json:"url,omitempty"`
	DailyProf   bool           `json:"daily_profile,omitempty"`
	ManagedProc bool           `json:"managed_process,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

func (s SessionInfo) toPolicyTarget() browserpolicy.Target {
	return browserpolicy.Target{
		Endpoint:   s.Endpoint,
		IsLoopback: s.IsLoopback,
		TargetID:   s.TargetID,
		TargetKind: s.TargetKind,
		URL:        s.URL,
		Title:      s.Title,
		DailyProf:  s.DailyProf,
	}
}

// LaunchOptions configures starting a local Chromium-based browser instance.
type LaunchOptions struct {
	Browser          string `json:"browser,omitempty"`            // "edge", "chrome", or "" (auto)
	ExecutablePath   string `json:"executable_path,omitempty"`
	UseDailyProfile  bool   `json:"use_daily_profile,omitempty"`  // defaults to true when explicitly opted in by caller
	ProfileDir       string `json:"profile_dir,omitempty"`
	Headless         bool   `json:"headless,omitempty"`
	URL              string `json:"url,omitempty"`
	DebugPort        int    `json:"debug_port,omitempty"`
}

// SnapshotOptions bounds AXTree snapshot generation.
type SnapshotOptions struct {
	MaxNodes int `json:"max_nodes,omitempty"`
}

// SnapshotNode is a concise semantic representation of one accessible element.
type SnapshotNode struct {
	Ref         string `json:"ref"`
	Role        string `json:"role"`
	Name        string `json:"name,omitempty"`
	Value       string `json:"value,omitempty"`
	IsPassword  bool   `json:"is_password,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
	BackendID   int64  `json:"-"`
}

// Snapshot is returned by Manager.Snapshot.
type Snapshot struct {
	SessionID  string         `json:"session_id"`
	URL        string         `json:"url,omitempty"`
	Title      string         `json:"title,omitempty"`
	Nodes      []SnapshotNode `json:"nodes"`
	Truncated  bool           `json:"truncated,omitempty"`
	CapturedAt time.Time      `json:"captured_at"`
}

// ConsoleEntry records one console log or uncaught runtime exception.
type ConsoleEntry struct {
	Level     string    `json:"level"`
	Text      string    `json:"text"`
	Timestamp time.Time `json:"timestamp"`
}

// NetworkFailure records one failed network request observed on a page.
type NetworkFailure struct {
	RequestID string    `json:"request_id"`
	URL       string    `json:"url"`
	Status    int       `json:"status,omitempty"`
	ErrorText string    `json:"error_text,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// ScreenshotResult contains decoded PNG bytes and image dimensions.
type ScreenshotResult struct {
	PNG        []byte    `json:"-"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	CapturedAt time.Time `json:"captured_at"`
}

// EvalResult holds the JSON-friendly outcome of Runtime.evaluate.
type EvalResult struct {
	Type        string `json:"type"`
	Value       any    `json:"value,omitempty"`
	Description string `json:"description,omitempty"`
	IsException bool   `json:"is_exception,omitempty"`
	Exception   string `json:"exception,omitempty"`
}
