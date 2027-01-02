package external

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

const (
	dshDefaultCommand = "dsh"
)

// DSH is the dsh.delegate Tool adapter. It embeds *runtime, so it also
// implements ExternalAgent (Start/Send/GetStatus/Cancel/Wait/Run).
type DSH struct {
	*runtime
}

var _ ExternalAgent = (*DSH)(nil)

// NewDSH constructs the dsh.delegate adapter. The default command is "dsh"
// from PATH; cfg injects another executable/script and trusted extra arguments.
func NewDSH(sec *security.Service, cfg Config) *DSH {
	return &DSH{runtime: newRuntime("dsh", "DSH", sec, cfg, "auto", false, buildDSHInvocation)}
}

func (a *DSH) Name() string { return tool.DSHDelegate }

// Available reports whether the configured DSH executable can be resolved.
func (a *DSH) Available() bool {
	command := strings.TrimSpace(a.runtime.cfg.DSHCommand)
	if command == "" {
		command = dshDefaultCommand
	}
	return isCommandAvailable(command)
}

func (a *DSH) Description() string {
	return "Delegate a task to the locally installed DeepSeek Harness non-interactive headless profile " +
		"(`dsh --profile headless`). It runs as an independent one-shot child process in an authorised working " +
		"directory, prints the final assistant message and exits. Returns the final text (or parsed JSONL events " +
		"when the CLI emits them), exit code and a session id. Headless always creates a fresh session and cannot " +
		"be resumed. The delegated DSH agent may use its own tools to modify files, so this tool is classified L2."
}

func (a *DSH) InputSchema() map[string]any {
	return buildInputSchema(
		a.runtime,
		"Not supported: the DSH headless profile always starts a fresh session. A non-empty value is rejected with a clear error.",
		"Output format: auto (default; JSONL when typed events are detected, otherwise plain text), json (prefer JSONL, plain text fallback) or text (plain stdout).",
	)
}

func (a *DSH) OutputSchema() map[string]any { return buildOutputSchema() }

// RiskLevel is L2: dsh headless runs a full agent that may modify files
// through its own tools, so the policy gate should normally require approval.
func (a *DSH) RiskLevel() types.RiskLevel { return types.RiskL2 }

func (a *DSH) Timeout() time.Duration { return a.runtime.cfg.DefaultTimeout }

// Idempotent is false: a delegated agent run is never retried automatically.
func (a *DSH) Idempotent() bool { return false }

func (a *DSH) Execute(ctx context.Context, input json.RawMessage) (*types.ToolResult, error) {
	return a.runtime.execute(ctx, input)
}

// buildDSHArgs builds the DSH argument vector. It is pure so tests can assert
// exact argument assembly. "--" terminates option parsing, so prompts that
// start with "-" (including "--help") are passed as the task text instead of
// being interpreted as launcher flags.
func buildDSHArgs(prompt string, extraArgs []string) []string {
	args := []string{"--profile", "headless"}
	args = append(args, extraArgs...)
	args = append(args, "--", prompt)
	return args
}

func buildDSHInvocation(cfg Config, req Request, workDir, resumeID string) (invocation, error) {
	if resumeID != "" {
		return invocation{}, fmt.Errorf("DSH: %w", ErrResumeUnsupported)
	}
	command := strings.TrimSpace(cfg.DSHCommand)
	if command == "" {
		command = dshDefaultCommand
	}
	args := buildDSHArgs(req.Prompt, cfg.DSHArgs)
	// DSH headless only accepts the task as positional arguments; stdin is not
	// used. The prompt is passed as one argument after "--".
	return buildInvocation(command, args, "", workDir)
}
