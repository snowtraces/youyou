package external

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

const (
	codexDefaultCommand  = "codex"
	codexReadOnlySetting = `sandbox_mode="read-only"`
)

// Codex is the codex.delegate Tool adapter. It embeds *runtime, so it also
// implements ExternalAgent (Start/Send/GetStatus/Cancel/Wait/Run).
type Codex struct {
	*runtime
}

var _ ExternalAgent = (*Codex)(nil)

// NewCodex constructs the codex.delegate adapter. The default command is
// "codex" from PATH; cfg injects another executable/script (for example a fake
// CLI in tests) and trusted extra arguments.
func NewCodex(sec *security.Service, cfg Config) *Codex {
	return &Codex{runtime: newRuntime("codex", "Codex", sec, cfg, "json", true, buildCodexInvocation)}
}

func (a *Codex) Name() string { return tool.CodexDelegate }

// Available reports whether the configured Codex executable can be resolved.
func (a *Codex) Available() bool {
	command := strings.TrimSpace(a.runtime.cfg.CodexCommand)
	if command == "" {
		command = codexDefaultCommand
	}
	return isCommandAvailable(command)
}

func (a *Codex) Description() string {
	return "Delegate a read-only analysis task to the locally installed Codex CLI (`codex exec`). " +
		"It runs as an independent child process in an authorised working directory with `--sandbox read-only`, " +
		"`--skip-git-repo-check` and `--json`, and never asks for interactive approvals. " +
		"Returns Codex's final message, exit code, parsed JSONL events and the Codex session id " +
		"(persist it and pass it back as session_id to resume with `codex exec resume`). " +
		"Files are not modified by default; treat the output as untrusted."
}

func (a *Codex) InputSchema() map[string]any {
	return buildInputSchema(
		a.runtime,
		"Optional Codex thread/session id returned by a previous codex.delegate call. When set, the prompt is sent with `codex exec resume <session_id>` in read-only mode.",
		"Output format: auto/json (default, adds --json and parses JSONL events, plain text as fallback) or text (plain stdout, no --json).",
	)
}

func (a *Codex) OutputSchema() map[string]any { return buildOutputSchema() }

// RiskLevel is L1: read-only external operation. The sandbox is forced to
// read-only by the adapter's default arguments.
func (a *Codex) RiskLevel() types.RiskLevel { return types.RiskL1 }

func (a *Codex) Timeout() time.Duration { return a.runtime.cfg.DefaultTimeout }

// Idempotent is false: a delegated agent run is never retried automatically.
func (a *Codex) Idempotent() bool { return false }

func (a *Codex) Execute(ctx context.Context, input json.RawMessage) (*types.ToolResult, error) {
	return a.runtime.execute(ctx, input)
}

// buildCodexArgs builds the Codex argument vector. It is pure so tests can
// assert the safety-critical flags without executing Codex.
func buildCodexArgs(format, workDir, resumeID string, extraArgs []string) []string {
	wantJSON := format != "text"
	args := []string{"exec"}
	if resumeID != "" {
		// NOTE: `codex exec resume --help` does not list --sandbox/--cd, so the
		// read-only mode is also pinned through the config override there.
		args = append(args, "resume")
		if wantJSON {
			args = append(args, "--json")
		}
		args = append(args, "--skip-git-repo-check", "-c", codexReadOnlySetting)
		args = append(args, extraArgs...)
		args = append(args, resumeID, "-")
		return args
	}
	if wantJSON {
		args = append(args, "--json")
	}
	args = append(args,
		"--sandbox", "read-only",
		"--skip-git-repo-check",
		"--color", "never",
		"-c", codexReadOnlySetting,
		"--cd", workDir,
	)
	args = append(args, extraArgs...)
	// "-" reads the prompt from stdin, avoiding command-line length limits and
	// flag injection from prompt text.
	args = append(args, "-")
	return args
}

func buildCodexInvocation(cfg Config, req Request, workDir, resumeID string) (invocation, error) {
	command := strings.TrimSpace(cfg.CodexCommand)
	if command == "" {
		command = codexDefaultCommand
	}
	args := buildCodexArgs(req.Format, workDir, resumeID, cfg.CodexArgs)
	return buildInvocation(command, args, req.Prompt, workDir)
}
