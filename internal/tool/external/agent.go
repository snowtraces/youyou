// Package external adapts locally installed external coding agents (Codex CLI
// and DeepSeek Harness) to the unified Tool contract.
//
// A Tool call is synchronous from the task engine's point of view, while the
// external agent always runs as an independent child process. Every run is
// tracked in memory as a session with an id that is returned in ToolResult.Data
// so the caller can persist it and later query or cancel the run. The same
// operations are exposed through the ExternalAgent interface so other agents
// can be added without changing the Tool contract.
package external

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

const (
	defaultMaxOutputBytes = 1 << 20 // 1 MiB cap for the final agent text
	defaultMaxStdoutBytes = 4 << 20 // 4 MiB raw stdout kept for JSONL parsing
	defaultMaxStderrBytes = 256 << 10
	defaultMaxEvents      = 2000
	defaultKeepSessions   = 64
	defaultTimeout        = 15 * time.Minute
)

// Status is the lifecycle state of an external agent run.
type Status string

const (
	StatusRunning   Status = "running"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
	StatusTimedOut  Status = "timed_out"
)

var (
	// ErrSessionNotFound is returned when a session id is unknown to this
	// adapter (for example after a process restart or session eviction).
	ErrSessionNotFound = errors.New("外部 Agent 会话不存在")
	// ErrResumeUnsupported is returned when a follow-up prompt is sent to an
	// adapter whose CLI cannot resume an earlier session.
	ErrResumeUnsupported = errors.New("外部 Agent 不支持恢复会话")
)

// Config configures both external agent adapters. The zero value is usable:
// it invokes "codex" and "dsh" from PATH with the built-in safe defaults.
type Config struct {
	// CodexCommand overrides the Codex CLI executable or script. Default "codex".
	CodexCommand string
	// CodexArgs are extra trusted arguments inserted after the built-in safe
	// Codex flags and before the prompt ("-"). The built-in read-only flags
	// cannot be removed. Useful for values such as "-m", "gpt-5".
	CodexArgs []string
	// DSHCommand overrides the DSH CLI executable or script. Default "dsh".
	DSHCommand string
	// DSHArgs are extra trusted arguments placed after "--profile headless"
	// and before the prompt. The prompt is always passed after "--".
	DSHArgs []string
	// DefaultTimeout is both the tool timeout and the default per-run timeout.
	// Default 15 minutes.
	DefaultTimeout time.Duration
	// MaxOutputBytes caps the final Output string (UTF-8 safe). Default 1 MiB.
	MaxOutputBytes int
	// MaxStdoutBytes caps raw stdout retained for parsing. Default 4 MiB.
	MaxStdoutBytes int
	// MaxStderrBytes caps raw stderr retained for diagnostics. Default 256 KiB.
	MaxStderrBytes int
	// MaxEvents caps how many parsed JSONL events are returned in Data.
	// Default 2000; final-text/session extraction still sees all parsed events.
	MaxEvents int
	// KeepSessions caps how many finished sessions stay queryable in memory.
	// Default 64. Running sessions are never evicted.
	KeepSessions int
}

func normalizeConfig(cfg Config) Config {
	cfg.CodexArgs = append([]string(nil), cfg.CodexArgs...)
	cfg.DSHArgs = append([]string(nil), cfg.DSHArgs...)
	if strings.TrimSpace(cfg.CodexCommand) == "" {
		cfg.CodexCommand = "codex"
	}
	if strings.TrimSpace(cfg.DSHCommand) == "" {
		cfg.DSHCommand = "dsh"
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = defaultTimeout
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = defaultMaxOutputBytes
	}
	if cfg.MaxStdoutBytes <= 0 {
		cfg.MaxStdoutBytes = defaultMaxStdoutBytes
	}
	if cfg.MaxStderrBytes <= 0 {
		cfg.MaxStderrBytes = defaultMaxStderrBytes
	}
	if cfg.MaxEvents <= 0 {
		cfg.MaxEvents = defaultMaxEvents
	}
	if cfg.KeepSessions <= 0 {
		cfg.KeepSessions = defaultKeepSessions
	}
	return cfg
}

// Request describes one external agent run. Prompt is mandatory.
type Request struct {
	Prompt string
	// WorkingDir is resolved through security.Service.ResolveAllowedPath.
	// Empty means the workspace root.
	WorkingDir string
	// Timeout is an optional per-run timeout, capped by Config.DefaultTimeout.
	Timeout time.Duration
	// Format is "auto", "json" or "text" ("" uses the adapter default).
	Format string
}

// ExternalAgent is the extensible interface implemented by Codex and DSH.
// Start/Send launch a run asynchronously; GetStatus/Cancel inspect or stop a
// tracked run; Wait blocks until the run finishes. Tool.Execute uses the same
// primitives synchronously.
type ExternalAgent interface {
	Start(ctx context.Context, req Request) (sessionID string, err error)
	Send(ctx context.Context, sessionID string, req Request) (newSessionID string, err error)
	GetStatus(sessionID string) (SessionStatus, bool)
	Cancel(sessionID string) bool
	Wait(ctx context.Context, sessionID string) (*RunResult, error)
}

// RunResult is the complete outcome of one external agent run. SessionID is
// the external thread id when the CLI exposes one (Codex), otherwise the local
// run id returned by Start.
type RunResult struct {
	SessionID       string           `json:"session_id"`
	RunID           string           `json:"run_id"`
	Agent           string           `json:"agent"`
	Status          Status           `json:"status"`
	Resumable       bool             `json:"resumable"`
	ResumedFrom     string           `json:"resumed_from,omitempty"`
	ExitCode        int              `json:"exit_code"`
	Output          string           `json:"output"`
	Error           string           `json:"error,omitempty"`
	Events          []map[string]any `json:"events"`
	Stderr          string           `json:"stderr,omitempty"`
	WorkingDir      string           `json:"working_dir,omitempty"`
	Format          string           `json:"format"` // "jsonl" or "text"
	TimedOut        bool             `json:"timed_out"`
	Cancelled       bool             `json:"cancelled"`
	Truncated       bool             `json:"truncated"`
	OutputTruncated bool             `json:"output_truncated"`
	StdoutTruncated bool             `json:"stdout_truncated"`
	StderrTruncated bool             `json:"stderr_truncated"`
	EventsTruncated bool             `json:"events_truncated"`
	UnparsedLines   int              `json:"unparsed_lines,omitempty"`
	EventCount      int              `json:"event_count"`
	DurationMS      int64            `json:"duration_ms"`
	StartedAt       time.Time        `json:"started_at"`
	CompletedAt     time.Time        `json:"completed_at,omitempty"`
}

// SessionStatus is the in-memory status of a tracked session.
type SessionStatus struct {
	SessionID   string    `json:"session_id"`
	RunID       string    `json:"run_id"`
	Agent       string    `json:"agent"`
	Status      Status    `json:"status"`
	Resumable   bool      `json:"resumable"`
	ExitCode    int       `json:"exit_code"`
	WorkingDir  string    `json:"working_dir,omitempty"`
	Error       string    `json:"error,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
}

// ToolResult converts the run into the shared ToolResult shape.
func (r *RunResult) ToolResult() *types.ToolResult {
	events := r.Events
	if events == nil {
		events = []map[string]any{}
	}
	data := map[string]any{
		"session_id":       r.SessionID,
		"run_id":           r.RunID,
		"agent":            r.Agent,
		"status":           string(r.Status),
		"resumable":        r.Resumable,
		"exit_code":        r.ExitCode,
		"events":           events,
		"event_count":      len(events),
		"format":           r.Format,
		"working_dir":      r.WorkingDir,
		"duration_ms":      r.DurationMS,
		"timed_out":        r.TimedOut,
		"cancelled":        r.Cancelled,
		"truncated":        r.Truncated,
		"output_truncated": r.OutputTruncated,
		"stdout_truncated": r.StdoutTruncated,
		"stderr_truncated": r.StderrTruncated,
		"events_truncated": r.EventsTruncated,
		"unparsed_lines":   r.UnparsedLines,
		"stderr":           r.Stderr,
	}
	if r.ResumedFrom != "" {
		data["resumed_from"] = r.ResumedFrom
	}
	result := &types.ToolResult{
		Success: r.Status == StatusCompleted,
		Output:  r.Output,
		Data:    data,
		Metadata: map[string]any{
			"untrusted":    true,
			"content_kind": "external-agent-output",
			"agent":        r.Agent,
			"session_id":   r.SessionID,
		},
	}
	if !result.Success {
		result.Error = r.Error
		if result.Error == "" {
			result.Error = "外部 Agent 执行失败"
		}
	}
	return result
}

// runtime is shared by all external agent adapters. It owns the process
// invocation, output parsing and the in-memory session table.
type runtime struct {
	agent         string
	display       string
	sec           *security.Service
	cfg           Config
	defaultFormat string
	canResume     bool
	build         func(cfg Config, req Request, workDir, resumeID string) (invocation, error)

	mu       sync.Mutex
	sessions map[string]*session
	order    []string
}

func newRuntime(agent, display string, sec *security.Service, cfg Config, defaultFormat string, canResume bool, build func(Config, Request, string, string) (invocation, error)) *runtime {
	return &runtime{
		agent:         agent,
		display:       display,
		sec:           sec,
		cfg:           normalizeConfig(cfg),
		defaultFormat: defaultFormat,
		canResume:     canResume,
		build:         build,
		sessions:      make(map[string]*session),
	}
}

type session struct {
	runID       string
	externalID  string
	workDir     string
	format      string
	resumeFrom  string
	startedAt   time.Time
	completedAt time.Time
	status      Status
	resumable   bool
	exitCode    int
	errText     string
	result      *RunResult
	cancel      context.CancelFunc
	done        chan struct{}
}

func (a *runtime) effectiveFormat(raw string) (string, error) {
	format := strings.ToLower(strings.TrimSpace(raw))
	if format == "" {
		format = a.defaultFormat
	}
	if format == "jsonl" {
		format = "json"
	}
	switch format {
	case "auto", "json", "text":
		return format, nil
	default:
		return "", fmt.Errorf("不支持的输出格式 %q（可选 auto、json、text）", raw)
	}
}

func (a *runtime) resolveWorkingDir(ctx context.Context, raw string) (string, error) {
	if a.sec == nil {
		return "", errors.New("外部 Agent 未配置安全策略服务")
	}
	workDir, err := a.sec.ResolveAllowedPathFor(ctx, raw, true)
	if err != nil {
		return "", fmt.Errorf("工作目录不可用: %w", err)
	}
	info, err := os.Stat(workDir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("工作目录不存在或不是目录: %s", workDir)
	}
	return workDir, nil
}

// Start launches a new run and returns its local run id immediately.
func (a *runtime) Start(ctx context.Context, req Request) (string, error) {
	return a.start(ctx, req, "")
}

// Send launches a follow-up run. For Codex this resumes the persisted thread
// through `codex exec resume <session_id>`; DSH headless returns
// ErrResumeUnsupported.
func (a *runtime) Send(ctx context.Context, sessionID string, req Request) (string, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", errors.New("session_id 不能为空")
	}
	if !a.canResume {
		return "", fmt.Errorf("%s: %w", a.display, ErrResumeUnsupported)
	}
	if strings.HasPrefix(sessionID, "-") || strings.ContainsAny(sessionID, "\r\n\x00") {
		return "", fmt.Errorf("无效的 session_id: %q", sessionID)
	}
	a.mu.Lock()
	running := a.lookupLocked(sessionID)
	stillRunning := running != nil && running.status == StatusRunning
	a.mu.Unlock()
	if stillRunning {
		return "", fmt.Errorf("%s 会话 %q 仍在运行，不能并发续跑", a.display, sessionID)
	}
	return a.start(ctx, req, sessionID)
}

func (a *runtime) start(ctx context.Context, req Request, resumeID string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return "", errors.New("prompt 不能为空")
	}
	format, err := a.effectiveFormat(req.Format)
	if err != nil {
		return "", err
	}
	req.Format = format
	workDir, err := a.resolveWorkingDir(ctx, req.WorkingDir)
	if err != nil {
		return "", err
	}
	inv, err := a.build(a.cfg, req, workDir, resumeID)
	if err != nil {
		return "", err
	}
	timeout := req.Timeout
	if timeout <= 0 || timeout > a.cfg.DefaultTimeout {
		timeout = a.cfg.DefaultTimeout
	}
	baseCtx, timeoutCancel := context.WithTimeout(ctx, timeout)
	runCtx, cancel := context.WithCancel(baseCtx)
	stop := func() {
		cancel()
		timeoutCancel()
	}
	runID := types.NewID("ext")
	s := &session{
		runID:      runID,
		workDir:    workDir,
		format:     format,
		resumeFrom: resumeID,
		startedAt:  time.Now(),
		status:     StatusRunning,
		cancel:     stop,
		done:       make(chan struct{}),
	}
	a.mu.Lock()
	a.pruneLocked()
	a.sessions[runID] = s
	a.order = append(a.order, runID)
	a.mu.Unlock()
	go a.runSession(runCtx, s, inv, timeout)
	return runID, nil
}

func (a *runtime) runSession(ctx context.Context, s *session, inv invocation, timeout time.Duration) {
	defer s.cancel()
	tool.ReportProgress(ctx, tool.ProgressUpdate{
		Stage:   "external",
		Message: "已启动 " + a.display + " 子进程",
		Detail:  s.workDir,
	})
	var onLine func(string)
	if a.display != "" {
		onLine = func(line string) {
			msg, detail, ok := summarizeExternalLine(a.display, line)
			if !ok {
				return
			}
			tool.ReportProgress(ctx, tool.ProgressUpdate{
				Stage:   "external",
				Message: msg,
				Detail:  detail,
			})
		}
	}
	out := runInvocationWithProgress(ctx, inv, a.cfg, onLine)
	completedAt := time.Now()
	result := a.buildResult(s, out, timeout, completedAt)
	a.mu.Lock()
	s.status = result.Status
	s.exitCode = result.ExitCode
	s.errText = result.Error
	s.completedAt = completedAt
	s.resumable = result.Resumable
	if result.SessionID != s.runID {
		s.externalID = result.SessionID
	}
	s.result = result
	a.mu.Unlock()
	close(s.done)
}

func (a *runtime) buildResult(s *session, out processOutcome, timeout time.Duration, completedAt time.Time) *RunResult {
	parsed := parseOutput(out.stdout, s.format != "text", a.cfg.MaxEvents)

	sessionID := parsed.sessionID
	externalKnown := sessionID != ""
	if !externalKnown && a.canResume && s.resumeFrom != "" {
		sessionID = s.resumeFrom
		externalKnown = true
	}
	if !externalKnown {
		sessionID = s.runID
	}
	resumable := a.canResume && externalKnown

	status := StatusCompleted
	errText := ""
	switch {
	case out.timedOut:
		status = StatusTimedOut
		errText = fmt.Sprintf("%s 执行超时（超过 %s），已终止子进程", a.display, timeout.Round(time.Millisecond))
	case out.cancelled:
		status = StatusCancelled
		errText = fmt.Sprintf("%s 执行已取消，已终止子进程", a.display)
	case out.startErr != nil:
		status = StatusFailed
		errText = fmt.Sprintf("启动 %s 失败: %v", a.display, out.startErr)
	case out.exitCode != 0:
		status = StatusFailed
		detail := strings.TrimSpace(parsed.eventError)
		if detail == "" {
			detail = strings.TrimSpace(strings.ToValidUTF8(out.stderr, "\uFFFD"))
		}
		if detail == "" {
			detail = strings.TrimSpace(parsed.output)
		}
		detail = capErrorDetail(detail, a.cfg.MaxOutputBytes)
		if detail != "" {
			errText = fmt.Sprintf("%s CLI 退出码 %d: %s", a.display, out.exitCode, detail)
		} else {
			errText = fmt.Sprintf("%s CLI 以退出码 %d 结束（CLI 未输出错误信息）", a.display, out.exitCode)
		}
	case parsed.fatalError != "":
		status = StatusFailed
		errText = fmt.Sprintf("%s 执行失败: %s", a.display, capErrorDetail(parsed.fatalError, a.cfg.MaxOutputBytes))
	}

	output := parsed.output
	outputTruncated := false
	if len(output) > a.cfg.MaxOutputBytes {
		var cut bool
		output, cut = truncateUTF8(output, a.cfg.MaxOutputBytes)
		if cut {
			output += fmt.Sprintf("\n…（输出超过 %d 字节，已截断）", a.cfg.MaxOutputBytes)
			outputTruncated = true
		}
	}

	events := parsed.events
	if events == nil {
		events = []map[string]any{}
	}
	stderr := strings.ToValidUTF8(out.stderr, "\uFFFD")
	truncated := out.stdoutTruncated || out.stderrTruncated || outputTruncated || parsed.eventsTruncated

	return &RunResult{
		SessionID:       sessionID,
		RunID:           s.runID,
		Agent:           a.agent,
		Status:          status,
		Resumable:       resumable,
		ResumedFrom:     s.resumeFrom,
		ExitCode:        out.exitCode,
		Output:          output,
		Error:           errText,
		Events:          events,
		Stderr:          stderr,
		WorkingDir:      s.workDir,
		Format:          parsed.format,
		TimedOut:        out.timedOut,
		Cancelled:       out.cancelled,
		Truncated:       truncated,
		OutputTruncated: outputTruncated,
		StdoutTruncated: out.stdoutTruncated,
		StderrTruncated: out.stderrTruncated,
		EventsTruncated: parsed.eventsTruncated,
		UnparsedLines:   parsed.unparsed,
		EventCount:      len(events),
		DurationMS:      out.duration.Milliseconds(),
		StartedAt:       s.startedAt,
		CompletedAt:     completedAt,
	}
}

func capErrorDetail(detail string, maxBytes int) string {
	if maxBytes <= 0 || len(detail) <= maxBytes {
		return detail
	}
	cut, _ := truncateUTF8(detail, maxBytes)
	return cut + "…（已截断）"
}

// Wait blocks until the run reaches a terminal state or ctx is done. The
// session remains tracked afterwards (subject to KeepSessions).
func (a *runtime) Wait(ctx context.Context, sessionID string) (*RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	s := a.lookupLocked(strings.TrimSpace(sessionID))
	a.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("%w: %q", ErrSessionNotFound, sessionID)
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if s.result == nil {
		return nil, fmt.Errorf("外部 Agent 会话 %q 尚未产生结果", sessionID)
	}
	return cloneRunResult(s.result), nil
}

// Run starts a run and waits for it. A cancelled ctx kills the child process
// and Run still returns the terminal RunResult (with Cancelled/TimedOut set)
// so callers can persist session_id and status.
func (a *runtime) Run(ctx context.Context, req Request) (*RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	id, err := a.Start(ctx, req)
	if err != nil {
		return nil, err
	}
	return a.Wait(context.WithoutCancel(ctx), id)
}

// GetStatus reports the tracked session state. The id may be the local run id
// returned by Start or the external session id discovered from CLI events.
func (a *runtime) GetStatus(sessionID string) (SessionStatus, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.lookupLocked(strings.TrimSpace(sessionID))
	if s == nil {
		return SessionStatus{}, false
	}
	displayID := s.externalID
	if displayID == "" {
		displayID = s.runID
	}
	return SessionStatus{
		SessionID:   displayID,
		RunID:       s.runID,
		Agent:       a.agent,
		Status:      s.status,
		Resumable:   s.resumable,
		ExitCode:    s.exitCode,
		WorkingDir:  s.workDir,
		Error:       s.errText,
		StartedAt:   s.startedAt,
		CompletedAt: s.completedAt,
	}, true
}

// Cancel requests termination of a running session. It kills the child
// process tree (taskkill /T on Windows, process group SIGKILL elsewhere).
// It returns false when the session is unknown or already terminal.
func (a *runtime) Cancel(sessionID string) bool {
	a.mu.Lock()
	s := a.lookupLocked(strings.TrimSpace(sessionID))
	if s == nil || s.status != StatusRunning {
		a.mu.Unlock()
		return false
	}
	stop := s.cancel
	a.mu.Unlock()
	stop()
	return true
}

func (a *runtime) lookupLocked(sessionID string) *session {
	if sessionID == "" {
		return nil
	}
	if s, ok := a.sessions[sessionID]; ok {
		return s
	}
	// Resumed Codex sessions reuse the thread id, so prefer the newest run.
	for i := len(a.order) - 1; i >= 0; i-- {
		s := a.sessions[a.order[i]]
		if s != nil && s.externalID == sessionID {
			return s
		}
	}
	return nil
}

func (a *runtime) pruneLocked() {
	for len(a.sessions) >= a.cfg.KeepSessions && len(a.order) > 0 {
		oldest := a.order[0]
		s := a.sessions[oldest]
		if s != nil && s.status == StatusRunning {
			return // never evict a running session
		}
		delete(a.sessions, oldest)
		a.order = a.order[1:]
	}
}

func cloneRunResult(in *RunResult) *RunResult {
	out := *in
	out.Events = append([]map[string]any(nil), in.Events...)
	if out.Events == nil {
		out.Events = []map[string]any{}
	}
	return &out
}

type toolInput struct {
	Prompt     string `json:"prompt"`
	WorkingDir string `json:"working_dir"`
	SessionID  string `json:"session_id"`
	TimeoutMS  int    `json:"timeout_ms"`
	Format     string `json:"format"`
}

// execute implements the Tool.Execute contract shared by Codex and DSH.
func (a *runtime) execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var in toolInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return a.failureResult(fmt.Sprintf("无效的 %s 参数: %v", a.display, err), nil), nil
	}
	req := Request{Prompt: in.Prompt, WorkingDir: in.WorkingDir, Format: in.Format}
	if in.TimeoutMS > 0 {
		req.Timeout = time.Duration(in.TimeoutMS) * time.Millisecond
	}
	var (
		sessionID string
		err       error
	)
	if strings.TrimSpace(in.SessionID) != "" {
		sessionID, err = a.Send(ctx, in.SessionID, req)
	} else {
		sessionID, err = a.Start(ctx, req)
	}
	if err != nil {
		return a.failureResult(err.Error(), nil), nil
	}
	// The run context derives from ctx, so cancelling ctx kills the child.
	// Wait does not need to abort early: it waits for the killed process to be
	// reaped and returns the terminal result (with session_id and flags).
	result, err := a.Wait(context.WithoutCancel(ctx), sessionID)
	if err != nil {
		data := map[string]any{"agent": a.agent, "run_id": sessionID}
		if st, ok := a.GetStatus(sessionID); ok {
			data["session_id"] = st.SessionID
		}
		return a.failureResult(err.Error(), data), nil
	}
	return result.ToolResult(), nil
}

// failureResult keeps the Data shape stable for failures that happen before a
// run produces its own RunResult (invalid input, rejected directory, missing CLI).
func (a *runtime) failureResult(errText string, overrides map[string]any) *types.ToolResult {
	data := map[string]any{
		"session_id":       "",
		"run_id":           "",
		"agent":            a.agent,
		"status":           string(StatusFailed),
		"resumable":        false,
		"exit_code":        -1,
		"events":           []map[string]any{},
		"event_count":      0,
		"format":           "text",
		"working_dir":      "",
		"duration_ms":      int64(0),
		"timed_out":        false,
		"cancelled":        false,
		"truncated":        false,
		"output_truncated": false,
		"stdout_truncated": false,
		"stderr_truncated": false,
		"events_truncated": false,
		"unparsed_lines":   0,
		"stderr":           "",
	}
	for key, value := range overrides {
		data[key] = value
	}
	return &types.ToolResult{
		Success: false,
		Error:   errText,
		Data:    data,
		Metadata: map[string]any{
			"untrusted":    true,
			"content_kind": "external-agent-output",
			"agent":        a.agent,
		},
	}
}

// buildInputSchema is shared by both adapters; only descriptions differ.
func buildInputSchema(a *runtime, resumeDesc string, formatDesc string) map[string]any {
	maxTimeoutMS := a.cfg.DefaultTimeout.Milliseconds()
	if maxTimeoutMS < 100 {
		maxTimeoutMS = 100
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"prompt": map[string]any{
				"type":        "string",
				"minLength":   1,
				"description": "Task or question to delegate to the external agent.",
			},
			"working_dir": map[string]any{
				"type":        "string",
				"description": "Directory inside the authorised workspace where the agent runs. Defaults to the workspace root.",
			},
			"session_id": map[string]any{
				"type":        "string",
				"description": resumeDesc,
			},
			"timeout_ms": map[string]any{
				"type":        "integer",
				"minimum":     100,
				"maximum":     maxTimeoutMS,
				"description": "Optional per-run timeout in milliseconds. Capped by the tool timeout.",
			},
			"format": map[string]any{
				"type":        "string",
				"enum":        []any{"auto", "json", "text"},
				"description": formatDesc,
			},
		},
		"required":             []any{"prompt"},
		"additionalProperties": false,
	}
}

func buildOutputSchema() map[string]any {
	stringProp := map[string]any{"type": "string"}
	intProp := map[string]any{"type": "integer"}
	boolProp := map[string]any{"type": "boolean"}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"success": map[string]any{"type": "boolean"},
			"output": map[string]any{
				"type":        "string",
				"description": "Final assistant message, or plain stdout when the CLI returned plain text.",
			},
			"error":    stringProp,
			"metadata": map[string]any{"type": "object"},
			"data": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session_id":       stringProp,
					"run_id":           stringProp,
					"agent":            stringProp,
					"status":           stringProp,
					"resumable":        boolProp,
					"exit_code":        intProp,
					"events":           map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
					"event_count":      intProp,
					"format":           map[string]any{"type": "string", "description": "\"jsonl\" when parsed events, otherwise \"text\"."},
					"working_dir":      stringProp,
					"duration_ms":      intProp,
					"timed_out":        boolProp,
					"cancelled":        boolProp,
					"truncated":        boolProp,
					"output_truncated": boolProp,
					"stdout_truncated": boolProp,
					"stderr_truncated": boolProp,
					"events_truncated": boolProp,
					"unparsed_lines":   intProp,
					"stderr":           stringProp,
				},
			},
		},
	}
}
