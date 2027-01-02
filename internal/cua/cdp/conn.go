package cdp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

const (
	// DefaultReadLimit allows large Page.captureScreenshot and AXTree payloads.
	DefaultReadLimit int64 = 32 << 20 // 32 MiB
	defaultEventBuf        = 64
)

// DialOptions configures WebSocket dialing for CDP / V8 Inspector.
type DialOptions struct {
	Headers    http.Header
	HTTPClient *http.Client
	ReadLimit  int64
}

type rpcRequest struct {
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

type rpcMessage struct {
	ID        *int64          `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *ProtocolError  `json:"error,omitempty"`
}

type rpcResponse struct {
	result json.RawMessage
	err    error
}

type subscriber struct {
	sessionID string
	method    string
	ch        chan Event
	dropped   atomic.Uint64
	closed    atomic.Bool
}

type wsClient struct {
	endpoint Endpoint
	conn     *websocket.Conn

	nextID atomic.Int64

	writeMu sync.Mutex

	mu      sync.Mutex
	closed  bool
	pending map[int64]chan rpcResponse
	nextSub int64
	subs    map[int64]*subscriber

	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// Dial connects to a CDP or V8 Inspector WebSocket URL and starts the reader loop.
func Dial(ctx context.Context, rawWSURL string, opts DialOptions) (Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ep, err := NormalizeEndpoint(rawWSURL)
	if err != nil {
		return nil, err
	}
	if ep.WSURL == "" {
		return nil, fmt.Errorf("%w: Dial 需要 ws:// 或 wss:// 地址", ErrInvalidEndpoint)
	}

	wsOpts := &websocket.DialOptions{
		HTTPClient: opts.HTTPClient,
		HTTPHeader: opts.Headers,
	}
	conn, _, err := websocket.Dial(ctx, ep.WSURL, wsOpts)
	if err != nil {
		return nil, fmt.Errorf("连接 CDP WebSocket 失败: %w", err)
	}

	readLimit := opts.ReadLimit
	if readLimit <= 0 {
		readLimit = DefaultReadLimit
	}
	conn.SetReadLimit(readLimit)

	c := &wsClient{
		endpoint: ep,
		conn:     conn,
		pending:  make(map[int64]chan rpcResponse),
		subs:     make(map[int64]*subscriber),
		done:     make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *wsClient) Endpoint() Endpoint {
	return c.endpoint
}

func (c *wsClient) Done() <-chan struct{} {
	return c.done
}

func (c *wsClient) Call(ctx context.Context, sessionID, method string, params any, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rawParams, err := marshalParams(params)
	if err != nil {
		return fmt.Errorf("编码 CDP 参数失败（%s）: %w", method, err)
	}

	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClientClosed
	}
	c.pending[id] = ch
	c.mu.Unlock()
	defer c.removePending(id)

	payload, err := json.Marshal(rpcRequest{
		ID:        id,
		Method:    method,
		Params:    rawParams,
		SessionID: sessionID,
	})
	if err != nil {
		return fmt.Errorf("序列化 CDP 请求失败（%s）: %w", method, err)
	}

	c.writeMu.Lock()
	writeErr := c.conn.Write(ctx, websocket.MessageText, payload)
	c.writeMu.Unlock()
	if writeErr != nil {
		return fmt.Errorf("发送 CDP 请求失败（%s）: %w", method, writeErr)
	}

	select {
	case resp := <-ch:
		if resp.err != nil {
			return resp.err
		}
		if result != nil && len(resp.result) > 0 {
			if err := json.Unmarshal(resp.result, result); err != nil {
				return fmt.Errorf("解析 CDP 响应失败（%s）: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("CDP 请求超时或已取消（%s）: %w", method, ctx.Err())
	case <-c.done:
		return ErrClientClosed
	}
}

func (c *wsClient) Subscribe(sessionID, method string, buffer int) *Subscription {
	if buffer <= 0 {
		buffer = defaultEventBuf
	}
	if method == "" {
		method = "*"
	}
	sub := &subscriber{
		sessionID: sessionID,
		method:    method,
		ch:        make(chan Event, buffer),
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		close(sub.ch)
		return &Subscription{
			Events:  sub.ch,
			Dropped: sub.dropped.Load,
			Close:   func() {},
		}
	}
	c.nextSub++
	subID := c.nextSub
	c.subs[subID] = sub
	c.mu.Unlock()

	var closeOnce sync.Once
	return &Subscription{
		Events:  sub.ch,
		Dropped: sub.dropped.Load,
		Close: func() {
			closeOnce.Do(func() {
				c.mu.Lock()
				if existing, ok := c.subs[subID]; ok {
					delete(c.subs, subID)
					existing.closed.Store(true)
					close(existing.ch)
				}
				c.mu.Unlock()
			})
		},
	}
}

func (c *wsClient) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		pending := c.pending
		c.pending = make(map[int64]chan rpcResponse)
		subs := c.subs
		c.subs = make(map[int64]*subscriber)
		c.mu.Unlock()

		for _, ch := range pending {
			select {
			case ch <- rpcResponse{err: ErrClientClosed}:
			default:
			}
		}
		for _, sub := range subs {
			sub.closed.Store(true)
			close(sub.ch)
		}

		c.closeErr = c.conn.Close(websocket.StatusNormalClosure, "client closed")
		close(c.done)
	})
	return c.closeErr
}

func (c *wsClient) removePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *wsClient) readLoop() {
	defer func() { _ = c.Close() }()

	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}

		if msg.ID != nil {
			c.dispatchResponse(*msg.ID, msg)
			continue
		}
		if msg.Method != "" {
			c.dispatchEvent(Event{
				SessionID: msg.SessionID,
				Method:    msg.Method,
				Params:    msg.Params,
			})
		}
	}
}

func (c *wsClient) dispatchResponse(id int64, msg rpcMessage) {
	c.mu.Lock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if !ok {
		return
	}

	resp := rpcResponse{result: msg.Result}
	if msg.Error != nil {
		resp.err = msg.Error
	}
	select {
	case ch <- resp:
	default:
	}
}

func (c *wsClient) dispatchEvent(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sub := range c.subs {
		if sub.closed.Load() {
			continue
		}
		if sub.sessionID != "" && sub.sessionID != ev.SessionID {
			continue
		}
		if sub.method != "*" && sub.method != ev.Method {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			sub.dropped.Add(1)
		}
	}
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	if raw, ok := params.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(params)
}
