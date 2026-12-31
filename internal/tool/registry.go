// Package tool defines the unified Tool Adapter contract and registry. Every
// tool call is schema-validated and policy-checked before an adapter runs.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/snowtraces/youyou/pkg/types"
)

type Tool interface {
	Name() string
	Description() string
	InputSchema() map[string]any
	OutputSchema() map[string]any
	RiskLevel() types.RiskLevel
	Timeout() time.Duration
	Execute(ctx context.Context, input json.RawMessage) (*types.ToolResult, error)
}

// IdempotentTool is an optional extension used by the task engine to decide
// whether an automatic retry is safe. Any tool that does not implement it is
// conservatively treated as non-idempotent.
type IdempotentTool interface {
	Idempotent() bool
}

// Previewer lets a tool describe a pending change before approval. It is
// advisory display text only and never participates in policy decisions.
type Previewer interface {
	Preview(input json.RawMessage) string
}

type registration struct {
	tool    Tool
	schema  *jsonschema.Schema
	enabled bool
	timeout time.Duration
}

type Registry struct {
	mu    sync.RWMutex
	tools map[string]*registration
}

func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]*registration)}
}

func (r *Registry) Register(tool Tool) error {
	if tool == nil {
		return errors.New("tool is nil")
	}
	name := strings.TrimSpace(tool.Name())
	if name == "" {
		return errors.New("tool name is required")
	}
	if strings.TrimSpace(tool.Description()) == "" {
		return fmt.Errorf("tool %s description is required", name)
	}
	schema := tool.InputSchema()
	if len(schema) == 0 {
		return fmt.Errorf("tool %s input schema is required", name)
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		return fmt.Errorf("tool %s schema: %w", name, err)
	}
	resource, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("tool %s schema: %w", name, err)
	}
	compiler := jsonschema.NewCompiler()
	const resourceURL = "memory://tool-input.json"
	if err := compiler.AddResource(resourceURL, resource); err != nil {
		return fmt.Errorf("tool %s schema: %w", name, err)
	}
	compiled, err := compiler.Compile(resourceURL)
	if err != nil {
		return fmt.Errorf("tool %s schema: %w", name, err)
	}
	timeout := tool.Timeout()
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("tool %s is already registered", name)
	}
	r.tools[name] = &registration{tool: tool, schema: compiled, enabled: true, timeout: timeout}
	return nil
}

func (r *Registry) List() []types.ToolDefinition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]types.ToolDefinition, 0, len(r.tools))
	for name, reg := range r.tools {
		out = append(out, types.ToolDefinition{
			Name:           name,
			Description:    reg.tool.Description(),
			InputSchema:    reg.tool.InputSchema(),
			OutputSchema:   reg.tool.OutputSchema(),
			RiskLevel:      reg.tool.RiskLevel(),
			TimeoutSeconds: int(reg.timeout / time.Second),
			Enabled:        reg.enabled,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Registry) Get(name string) (Tool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	if !ok {
		return nil, fmt.Errorf("tool %q is not registered", name)
	}
	return reg.tool, nil
}

func (r *Registry) SetEnabled(name string, enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg, ok := r.tools[name]
	if !ok {
		return fmt.Errorf("tool %q is not registered", name)
	}
	reg.enabled = enabled
	return nil
}

func (r *Registry) IsEnabled(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	return ok && reg.enabled
}

func (r *Registry) Timeout(name string) time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if reg, ok := r.tools[name]; ok {
		return reg.timeout
	}
	return 0
}

func (r *Registry) Idempotent(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	if !ok {
		return false
	}
	if tool, ok := reg.tool.(IdempotentTool); ok {
		return tool.Idempotent()
	}
	return false
}

// Validate checks a raw JSON input against the registered schema and returns
// the parsed object plus the original raw bytes for the adapter.
func (r *Registry) Validate(name string, raw json.RawMessage) (map[string]any, error) {
	r.mu.RLock()
	reg, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("tool %q is not registered", name)
	}
	if !reg.enabled {
		return nil, fmt.Errorf("tool %q is disabled", name)
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid JSON input: %w", err)
	}
	if err := reg.schema.Validate(instance); err != nil {
		return nil, fmt.Errorf("input schema validation failed: %w", err)
	}
	object, ok := instance.(map[string]any)
	if !ok {
		return nil, errors.New("tool input must be a JSON object")
	}
	return object, nil
}

// Execute runs a previously validated tool with its registered timeout.
// Schema validation is repeated so callers cannot accidentally bypass it.
func (r *Registry) Execute(ctx context.Context, name string, raw json.RawMessage) (*types.ToolResult, error) {
	if _, err := r.Validate(name, raw); err != nil {
		return nil, err
	}
	r.mu.RLock()
	reg := r.tools[name]
	r.mu.RUnlock()
	runCtx, cancel := context.WithTimeout(ctx, reg.timeout)
	defer cancel()
	result, err := reg.tool.Execute(runCtx, raw)
	if err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return &types.ToolResult{Success: false, Error: fmt.Sprintf("工具执行超过 %s 超时限制", reg.timeout), Output: ""}, nil
		}
		if errors.Is(runCtx.Err(), context.Canceled) {
			return &types.ToolResult{Success: false, Error: "工具执行已取消", Output: ""}, nil
		}
		return nil, err
	}
	if result == nil {
		return nil, errors.New("tool returned a nil result")
	}
	return result, nil
}
