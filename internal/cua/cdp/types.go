// Package cdp implements a pure-Go Chrome DevTools Protocol (CDP) and V8
// Inspector client over WebSocket with zero external runtime dependencies.
//
// It supports local and remote Browser (Chrome/Edge/Chromium/WebView2),
// Electron, and Node.js (--inspect) targets using flat sessionId multiplexing.
package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	// ErrClientClosed is returned when a call is made on a closed client or the
	// underlying WebSocket disconnects while a call is in flight.
	ErrClientClosed = errors.New("CDP 连接已关闭")
	// ErrInvalidEndpoint is returned when a debugging endpoint string cannot be
	// normalized into a valid HTTP(S) or WS(S) URL.
	ErrInvalidEndpoint = errors.New("无效的 CDP 调试端点地址")
)

// TargetKind classifies the runtime behind a DevTools/Inspector target.
type TargetKind string

const (
	TargetBrowser  TargetKind = "browser"
	TargetElectron TargetKind = "electron"
	TargetNode     TargetKind = "node"
	TargetOther    TargetKind = "other"
)

// Endpoint describes a normalized local or remote debugging endpoint.
type Endpoint struct {
	Raw        string `json:"raw"`
	BaseURL    string `json:"base_url,omitempty"`
	WSURL      string `json:"ws_url,omitempty"`
	Scheme     string `json:"scheme"`
	Host       string `json:"host"`
	IsLoopback bool   `json:"is_loopback"`
}

// VersionInfo corresponds to the response from /json/version.
type VersionInfo struct {
	Browser              string `json:"Browser"`
	ProtocolVersion      string `json:"Protocol-Version"`
	UserAgent            string `json:"User-Agent"`
	V8Version            string `json:"V8-Version"`
	WebKitVersion        string `json:"WebKit-Version"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// TargetInfo corresponds to one entry returned by /json/list or /json.
type TargetInfo struct {
	ID                   string     `json:"id"`
	Type                 string     `json:"type"`
	Title                string     `json:"title"`
	URL                  string     `json:"url"`
	Description          string     `json:"description,omitempty"`
	DevToolsFrontendURL  string     `json:"devtoolsFrontendUrl,omitempty"`
	WebSocketDebuggerURL string     `json:"webSocketDebuggerUrl,omitempty"`
	Kind                 TargetKind `json:"kind"`
}

// ProtocolError wraps a JSON-RPC error object returned by CDP/V8 Inspector.
type ProtocolError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *ProtocolError) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("CDP 协议错误 %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("CDP 协议错误 %d: %s", e.Code, e.Message)
}

// Event represents one asynchronous event pushed by the target.
type Event struct {
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
}

// Subscription receives filtered CDP events until Close is called or the parent
// client disconnects.
type Subscription struct {
	Events  <-chan Event
	Dropped func() uint64
	Close   func()
}

// Client is a concurrency-safe CDP / V8 Inspector WebSocket client.
type Client interface {
	Endpoint() Endpoint
	Call(ctx context.Context, sessionID, method string, params any, result any) error
	Subscribe(sessionID, method string, buffer int) *Subscription
	Done() <-chan struct{}
	Close() error
}
