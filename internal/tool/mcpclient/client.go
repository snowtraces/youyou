package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type Client struct {
	cfg     ServerConfig
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	nextID  atomic.Int64
	mu      sync.Mutex
	pending map[int64]chan rpcResponse
	done    chan struct{}
	waitErr error
	closed  atomic.Bool
}

func NewClient(ctx context.Context, cfg ServerConfig) (*Client, error) {
	command := exec.Command(cfg.Command, cfg.Args...)
	command.Env = os.Environ()
	for key, value := range cfg.Env {
		command.Env = append(command.Env, key+"="+value)
	}
	command.Stderr = os.Stderr
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	if err := command.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start MCP command: %w", err)
	}
	c := &Client{cfg: cfg, cmd: command, stdin: stdin, pending: make(map[int64]chan rpcResponse), done: make(chan struct{})}
	go c.readLoop(stdout)
	go func() {
		c.waitErr = command.Wait()
		close(c.done)
		c.failPending(errors.New("MCP server exited"))
	}()
	if err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "youyou", "version": "1.0"},
	}, nil); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if err := c.notify("notifications/initialized", nil); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) readLoop(stdout io.ReadCloser) {
	defer stdout.Close()
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var response rpcResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			continue
		}
		id, ok := parseID(response.ID)
		if !ok {
			// Notifications and server-initiated requests are ignored; this
			// client only supports tool invocation.
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- response
		}
	}
}

func parseID(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err != nil {
		return 0, false
	}
	return id, true
}

func (c *Client) failPending(cause error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, ch := range c.pending {
		select {
		case ch <- rpcResponse{Error: &rpcError{Code: -32000, Message: cause.Error()}}:
		default:
		}
		delete(c.pending, id)
	}
}

func (c *Client) writeMessage(message any) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errors.New("MCP client is closed")
	}
	_, err = c.stdin.Write(raw)
	return err
}

func (c *Client) notify(method string, params any) error {
	return c.writeMessage(rpcRequest{JSONRPC: "2.0", Method: method, Params: params})
}

func (c *Client) request(ctx context.Context, method string, params any, target any) error {
	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	cleanup := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.writeMessage(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
		cleanup()
		return err
	}
	select {
	case <-ctx.Done():
		cleanup()
		return ctx.Err()
	case <-c.done:
		cleanup()
		return errors.New("MCP server exited before responding")
	case response := <-ch:
		if response.Error != nil {
			return fmt.Errorf("MCP error %d: %s", response.Error.Code, response.Error.Message)
		}
		if target == nil || len(response.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(response.Result, target); err != nil {
			return fmt.Errorf("decode MCP result: %w", err)
		}
		return nil
	}
}

func (c *Client) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
	}
	return nil
}

type RemoteTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (c *Client) ListTools(ctx context.Context) ([]RemoteTool, error) {
	var result struct {
		Tools []RemoteTool `json:"tools"`
	}
	if err := c.request(ctx, "tools/list", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Tools, nil
}

type CallResult struct {
	Content           []map[string]any `json:"content"`
	StructuredContent any              `json:"structuredContent,omitempty"`
	IsError           bool             `json:"isError,omitempty"`
}

func (c *Client) CallTool(ctx context.Context, name string, arguments map[string]any) (*CallResult, error) {
	var result CallResult
	if err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

type remoteToolAdapter struct {
	client *Client
	global string
	remote string
	desc   string
	schema map[string]any
	risk   types.RiskLevel
}

func newRemoteTool(client *Client, cfg ServerConfig, remote RemoteTool) (*remoteToolAdapter, error) {
	if strings.TrimSpace(remote.Name) == "" {
		return nil, errors.New("remote tool name is empty")
	}
	schema := remote.InputSchema
	if len(schema) == 0 {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	desc := strings.TrimSpace(remote.Description)
	if desc == "" {
		desc = "MCP tool " + remote.Name + " from " + cfg.Name
	}
	return &remoteToolAdapter{
		client: client, global: "mcp." + cfg.Name + "." + remote.Name, remote: remote.Name,
		desc: desc, schema: schema, risk: types.RiskLevel(cfg.RiskLevel),
	}, nil
}

func (t *remoteToolAdapter) Name() string                { return t.global }
func (t *remoteToolAdapter) Description() string         { return t.desc }
func (t *remoteToolAdapter) InputSchema() map[string]any { return t.schema }
func (t *remoteToolAdapter) OutputSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"content": map[string]any{"type": "array"}, "is_error": map[string]any{"type": "boolean"},
	}}
}
func (t *remoteToolAdapter) RiskLevel() types.RiskLevel { return t.risk }
func (t *remoteToolAdapter) Timeout() time.Duration     { return 5 * time.Minute }
func (t *remoteToolAdapter) Idempotent() bool           { return false }

func (t *remoteToolAdapter) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	arguments := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &arguments); err != nil {
			return &types.ToolResult{Success: false, Error: "MCP 工具参数无效: " + err.Error()}, nil
		}
	}
	result, err := t.client.CallTool(ctx, t.remote, arguments)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	texts := make([]string, 0, len(result.Content))
	for _, item := range result.Content {
		if text, ok := item["text"].(string); ok && text != "" {
			texts = append(texts, text)
		}
	}
	output := strings.Join(texts, "\n")
	if output == "" && result.StructuredContent != nil {
		if rawJSON, mErr := json.Marshal(result.StructuredContent); mErr == nil {
			output = string(rawJSON)
		}
	}
	data := map[string]any{
		"content": result.Content, "structured_content": result.StructuredContent, "is_error": result.IsError,
	}
	if result.IsError {
		return &types.ToolResult{Success: false, Output: output, Error: output, Data: data,
			Metadata: map[string]any{"untrusted": true, "content_kind": "mcp-tool-result", "server": t.client.cfg.Name}}, nil
	}
	return &types.ToolResult{Success: true, Output: output, Data: data,
		Metadata: map[string]any{"untrusted": true, "content_kind": "mcp-tool-result", "server": t.client.cfg.Name}}, nil
}
