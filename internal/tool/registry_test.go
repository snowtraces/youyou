package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

type fakeTool struct {
	name    string
	risk    types.RiskLevel
	timeout time.Duration
	run     func(context.Context, json.RawMessage) (*types.ToolResult, error)
}

func (f *fakeTool) Name() string        { return f.name }
func (f *fakeTool) Description() string { return "fake" }
func (f *fakeTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{"type": "string"},
		},
		"required":             []any{"text"},
		"additionalProperties": false,
	}
}
func (f *fakeTool) OutputSchema() map[string]any { return map[string]any{"type": "object"} }
func (f *fakeTool) RiskLevel() types.RiskLevel   { return f.risk }
func (f *fakeTool) Timeout() time.Duration {
	if f.timeout == 0 {
		return time.Second
	}
	return f.timeout
}
func (f *fakeTool) Execute(ctx context.Context, input json.RawMessage) (*types.ToolResult, error) {
	return f.run(ctx, input)
}
func (f *fakeTool) Idempotent() bool { return true }

func TestRegistryValidatesSchemaAndDuplicateRegistration(t *testing.T) {
	r := NewRegistry()
	tl := &fakeTool{name: "fake.echo", risk: types.RiskL0, run: func(_ context.Context, raw json.RawMessage) (*types.ToolResult, error) {
		return &types.ToolResult{Success: true, Output: string(raw)}, nil
	}}
	if err := r.Register(tl); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(tl); err == nil {
		t.Fatal("duplicate registration should fail")
	}
	if _, err := r.Validate("fake.echo", json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "missing property") {
		t.Fatalf("missing required field: %v", err)
	}
	if _, err := r.Validate("fake.echo", json.RawMessage(`{"text":5}`)); err == nil {
		t.Fatal("wrong type should fail")
	}
	if _, err := r.Validate("fake.echo", json.RawMessage(`{"text":"hi","extra":1}`)); err == nil {
		t.Fatal("unknown property should fail")
	}
	if _, err := r.Validate("fake.echo", json.RawMessage(`{"text":"hi"}`)); err != nil {
		t.Fatalf("valid input failed: %v", err)
	}
}

func TestRegistryTimeoutAndDisabled(t *testing.T) {
	r := NewRegistry()
	tl := &fakeTool{name: "fake.slow", timeout: 15 * time.Millisecond, run: func(ctx context.Context, _ json.RawMessage) (*types.ToolResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	if err := r.Register(tl); err != nil {
		t.Fatal(err)
	}
	result, err := r.Execute(context.Background(), "fake.slow", json.RawMessage(`{"text":"x"}`))
	if err != nil {
		t.Fatalf("timeout should be represented as a failed ToolResult: %v", err)
	}
	if result.Success || result.Error == "" {
		t.Fatalf("expected failed timeout result, got %+v", result)
	}
	if err := r.SetEnabled("fake.slow", false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Execute(context.Background(), "fake.slow", json.RawMessage(`{"text":"x"}`)); err == nil {
		t.Fatal("disabled tool should not execute")
	}
	if !r.Idempotent("fake.slow") {
		t.Fatal("IdempotentTool should be detected")
	}
}
