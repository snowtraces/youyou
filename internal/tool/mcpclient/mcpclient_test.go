package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	write := func(value any) {
		raw, _ := json.Marshal(value)
		fmt.Fprintln(os.Stdout, string(raw))
	}
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "test-helper", "version": "1"},
			}})
		case "tools/list":
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"tools": []any{
					map[string]any{"name": "echo", "description": "echo text", "inputSchema": map[string]any{
						"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}},
						"required": []any{"text"}, "additionalProperties": false,
					}},
					map[string]any{"name": "fail", "description": "always fails", "inputSchema": map[string]any{
						"type": "object", "properties": map[string]any{},
					}},
				},
			}})
		case "tools/call":
			name, _ := req.Params["name"].(string)
			arguments, _ := req.Params["arguments"].(map[string]any)
			if name == "fail" {
				write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
					"content": []any{map[string]any{"type": "text", "text": "failed as requested"}}, "isError": true,
				}})
				continue
			}
			text, _ := arguments["text"].(string)
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "echo:" + text}},
			}})
		default:
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
	os.Exit(0)
}

func TestManagerDiscoversAndCallsRemoteTools(t *testing.T) {
	registry := tool.NewRegistry()
	enabled := true
	cfg := ServerConfig{
		Name: "helper", Command: os.Args[0], Args: []string{"-test.run=TestMCPHelperProcess", "--"},
		Env: map[string]string{"GO_WANT_MCP_HELPER": "1"}, Enabled: &enabled,
	}
	manager := NewManager(registry, []ServerConfig{cfg}, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := manager.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	tools := registry.List()
	names := map[string]types.ToolDefinition{}
	for _, tl := range tools {
		names[tl.Name] = tl
	}
	for _, want := range []string{"mcp.helper.echo", "mcp.helper.fail"} {
		def, ok := names[want]
		if !ok {
			t.Fatalf("discovered tools missing %s: %v", want, names)
		}
		if def.RiskLevel != types.RiskL2 || !def.Enabled {
			t.Fatalf("tool definition = %+v", def)
		}
	}
	if _, err := registry.Validate("mcp.helper.echo", json.RawMessage(`{}`)); err == nil {
		t.Fatal("remote schema should reject missing text")
	}
	result, err := registry.Execute(ctx, "mcp.helper.echo", json.RawMessage(`{"text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Output != "echo:hello" {
		t.Fatalf("echo result = %+v", result)
	}
	if result.Metadata["untrusted"] != true || result.Metadata["content_kind"] != "mcp-tool-result" {
		t.Fatalf("MCP result must be marked untrusted: %+v", result.Metadata)
	}
	failed, err := registry.Execute(ctx, "mcp.helper.fail", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if failed.Success || !strings.Contains(failed.Error, "failed as requested") {
		t.Fatalf("failure tool result = %+v", failed)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	if result, err := registry.Execute(ctx, "mcp.helper.echo", json.RawMessage(`{"text":"after-close"}`)); err == nil && result.Success {
		t.Fatal("closed MCP server should not serve calls")
	}
}

func TestLoadConfigFile(t *testing.T) {
	dir := t.TempDir()
	missing, err := LoadConfigFile(filepath.Join(dir, "missing.json"))
	if err != nil || len(missing) != 0 {
		t.Fatalf("missing config = %v err=%v", missing, err)
	}
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, []byte(`{"servers":[{"name":"demo","command":"node","args":["server.js"],"risk_level":3}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	configs, err := LoadConfigFile(path)
	if err != nil || len(configs) != 1 || configs[0].Name != "demo" || configs[0].RiskLevel != 3 {
		t.Fatalf("configs = %+v err=%v", configs, err)
	}
	if err := os.WriteFile(path, []byte(`{"servers":[{"name":"bad name","command":"node"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfigFile(path); err == nil {
		t.Fatal("invalid server name accepted")
	}
}
