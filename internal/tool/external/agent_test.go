package external

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/snowtraces/youyou/internal/security"
	toolpkg "github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

func newTestSecurity(t *testing.T) (root, sub string, sec *security.Service) {
	t.Helper()
	root = t.TempDir()
	sub = filepath.Join(root, "nested", "work")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	sec, err := security.NewService(security.Policy{Workspace: root})
	if err != nil {
		t.Fatal(err)
	}
	return root, sub, sec
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func TestToolMetadata(t *testing.T) {
	_, _, sec := newTestSecurity(t)
	codex := NewCodex(sec, Config{})
	dsh := NewDSH(sec, Config{})

	if codex.Name() != "codex.delegate" || dsh.Name() != "dsh.delegate" {
		t.Fatalf("unexpected tool names: %q %q", codex.Name(), dsh.Name())
	}
	if codex.Description() == "" || dsh.Description() == "" {
		t.Fatal("descriptions must not be empty")
	}
	if len(codex.InputSchema()) == 0 || len(dsh.InputSchema()) == 0 {
		t.Fatal("input schemas must not be empty")
	}
	if len(codex.OutputSchema()) == 0 || len(dsh.OutputSchema()) == 0 {
		t.Fatal("output schemas must not be empty")
	}
	if codex.RiskLevel() != types.RiskL1 {
		t.Fatalf("codex must be L1 read-only, got %s", codex.RiskLevel())
	}
	if dsh.RiskLevel() != types.RiskL2 {
		t.Fatalf("dsh must be L2, got %s", dsh.RiskLevel())
	}
	if codex.Timeout() != 15*time.Minute || dsh.Timeout() != 15*time.Minute {
		t.Fatalf("unexpected default timeouts: %s %s", codex.Timeout(), dsh.Timeout())
	}
	if codex.Idempotent() || dsh.Idempotent() {
		t.Fatal("delegated agent runs must not be marked idempotent")
	}
	var _ ExternalAgent = codex
	var _ ExternalAgent = dsh
}

func TestCodexJSONLRun(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "codex-dump.json")
	agent := NewCodex(sec, Config{
		CodexCommand: exe,
		CodexArgs:    []string{"--fake-scenario=jsonl-ok", "--fake-dump=" + dumpPath},
	})
	prompt := "请只读分析这个仓库的结构"
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": prompt, "working_dir": sub,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("expected success, got %+v data=%+v", res, res.Data)
	}
	if res.Output != "JSONL_FINAL:"+prompt {
		t.Fatalf("unexpected final output: %q", res.Output)
	}
	wantDir, err := sec.ResolveAllowedPath(sub, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Data["session_id"] != "thr_test_123" {
		t.Fatalf("session_id should be the Codex thread id: %+v", res.Data)
	}
	if res.Data["exit_code"] != 0 || res.Data["format"] != "jsonl" || res.Data["agent"] != "codex" {
		t.Fatalf("unexpected data fields: %+v", res.Data)
	}
	if res.Data["resumable"] != true || res.Data["timed_out"] != false || res.Data["cancelled"] != false {
		t.Fatalf("unexpected status flags: %+v", res.Data)
	}
	if !samePath(res.Data["working_dir"].(string), wantDir) {
		t.Fatalf("working_dir = %v, want %s", res.Data["working_dir"], wantDir)
	}
	events, ok := res.Data["events"].([]map[string]any)
	if !ok || len(events) != 5 {
		t.Fatalf("expected 5 parsed events, got %#v", res.Data["events"])
	}
	if events[0]["type"] != "thread.started" {
		t.Fatalf("unexpected first event: %#v", events[0])
	}
	if res.Data["event_count"] != 5 || res.Data["unparsed_lines"] != 1 {
		t.Fatalf("unexpected event metadata: %+v", res.Data)
	}
	if res.Data["truncated"] != false {
		t.Fatalf("small output must not be marked truncated: %+v", res.Data)
	}
	if res.Metadata["untrusted"] != true || res.Metadata["content_kind"] != "external-agent-output" {
		t.Fatalf("output must be marked untrusted: %+v", res.Metadata)
	}

	dump := readHelperDump(t, dumpPath)
	if dump.Stdin != prompt {
		t.Fatalf("codex prompt must be delivered on stdin, got %q", dump.Stdin)
	}
	if !samePath(dump.WorkDir, wantDir) {
		t.Fatalf("child working directory = %s, want %s", dump.WorkDir, wantDir)
	}
	wantArgs := []string{
		"exec", "--json", "--sandbox", "read-only", "--skip-git-repo-check", "--color", "never",
		"-c", `sandbox_mode="read-only"`, "--cd", wantDir,
		"--fake-scenario=jsonl-ok", "--fake-dump=" + dumpPath, "-",
	}
	if len(dump.Args) != len(wantArgs) {
		t.Fatalf("unexpected codex argv:\n got: %#v\nwant: %#v", dump.Args, wantArgs)
	}
	for i := range wantArgs {
		if i == 10 { // --cd value: compare paths tolerantly
			if !samePath(dump.Args[i], wantArgs[i]) {
				t.Fatalf("argv[%d] = %q, want %q", i, dump.Args[i], wantArgs[i])
			}
			continue
		}
		if dump.Args[i] != wantArgs[i] {
			t.Fatalf("argv[%d] = %q, want %q\nfull: %#v", i, dump.Args[i], wantArgs[i], dump.Args)
		}
	}

	// The external thread id, the local run id and Wait must all resolve.
	status, ok := agent.GetStatus("thr_test_123")
	if !ok || status.Status != StatusCompleted || !status.Resumable || status.ExitCode != 0 || status.Agent != "codex" {
		t.Fatalf("unexpected session status: %+v (found=%v)", status, ok)
	}
	if _, ok := agent.GetStatus(res.Data["run_id"].(string)); !ok {
		t.Fatal("local run id must also resolve")
	}
	again, err := agent.Wait(context.Background(), "thr_test_123")
	if err != nil {
		t.Fatal(err)
	}
	if again.SessionID != "thr_test_123" || again.Output != res.Output || again.RunID != res.Data["run_id"] {
		t.Fatalf("Wait returned a different result: %+v", again)
	}
	if _, err := agent.Wait(context.Background(), "missing-session"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
	if _, ok := agent.GetStatus("missing-session"); ok {
		t.Fatal("unknown session must not be reported")
	}
}

func TestCodexResumeThroughSendAndToolInput(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "resume-dump.json")
	agent := NewCodex(sec, Config{
		CodexCommand: exe,
		CodexArgs:    []string{"--fake-scenario=jsonl-ok", "--fake-dump=" + dumpPath},
	})

	id, err := agent.Send(context.Background(), "thr_previous", Request{Prompt: "继续分析", WorkingDir: sub, Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := agent.Wait(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCompleted || !result.Resumable || result.ResumedFrom != "thr_previous" {
		t.Fatalf("unexpected resume result: %+v", result)
	}
	if result.Output != "JSONL_FINAL:继续分析" {
		t.Fatalf("unexpected resume output: %q", result.Output)
	}
	dump := readHelperDump(t, dumpPath)
	wantArgs := []string{
		"exec", "resume", "--json", "--skip-git-repo-check", "-c", `sandbox_mode="read-only"`,
		"--fake-scenario=jsonl-ok", "--fake-dump=" + dumpPath, "thr_previous", "-",
	}
	if len(dump.Args) != len(wantArgs) {
		t.Fatalf("unexpected resume argv:\n got: %#v\nwant: %#v", dump.Args, wantArgs)
	}
	for i := range wantArgs {
		if dump.Args[i] != wantArgs[i] {
			t.Fatalf("resume argv[%d] = %q, want %q\nfull: %#v", i, dump.Args[i], wantArgs[i], dump.Args)
		}
	}
	if dump.Stdin != "继续分析" {
		t.Fatalf("resume prompt must be delivered on stdin, got %q", dump.Stdin)
	}

	// The same path must be reachable through the Tool input schema.
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": "继续分析", "working_dir": sub, "session_id": "thr_previous",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || res.Output != "JSONL_FINAL:继续分析" {
		t.Fatalf("resume tool call failed: %+v", res)
	}
	if res.Data["resumed_from"] != "thr_previous" || res.Data["session_id"] != "thr_test_123" {
		t.Fatalf("unexpected resume data: %+v", res.Data)
	}
	dump = readHelperDump(t, dumpPath)
	if !containsSequence(dump.Args, "exec", "resume", "--json", "--skip-git-repo-check", "-c", `sandbox_mode="read-only"`) {
		t.Fatalf("resume argv lost safe flags: %#v", dump.Args)
	}
	if !containsSequence(dump.Args, "thr_previous", "-") {
		t.Fatalf("resume argv must end with session id and stdin marker: %#v", dump.Args)
	}

	// A session id that looks like a flag must be rejected before spawning.
	if _, err := agent.Send(context.Background(), "--help", Request{Prompt: "x"}); err == nil {
		t.Fatal("flag-like session id must be rejected")
	}
}

func TestCodexPlainTextFormat(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "text-dump.json")
	agent := NewCodex(sec, Config{
		CodexCommand: exe,
		CodexArgs:    []string{"--fake-scenario=text-ok", "--fake-dump=" + dumpPath},
	})
	prompt := "hello plain"
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": prompt, "working_dir": sub, "format": "text",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || res.Output != "PLAIN_OK:"+prompt {
		t.Fatalf("unexpected plain result: %+v", res)
	}
	if res.Data["format"] != "text" || res.Data["resumable"] != false {
		t.Fatalf("plain output has no thread id and must not be resumable: %+v", res.Data)
	}
	if res.Data["session_id"] == "" || res.Data["session_id"] != res.Data["run_id"] {
		t.Fatalf("plain output should expose a local session id: %+v", res.Data)
	}
	events, ok := res.Data["events"].([]map[string]any)
	if !ok || len(events) != 0 {
		t.Fatalf("plain output must expose an empty events array: %#v", res.Data["events"])
	}
	dump := readHelperDump(t, dumpPath)
	if containsToken(dump.Args, "--json") {
		t.Fatalf("format=text must not pass --json: %#v", dump.Args)
	}
	if !containsSequence(dump.Args, "--sandbox", "read-only", "--skip-git-repo-check") {
		t.Fatalf("format=text must keep read-only flags: %#v", dump.Args)
	}
	if dump.Stdin != prompt {
		t.Fatalf("prompt stdin mismatch: %q", dump.Stdin)
	}
}

func TestDSHPlainTextRun(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "dsh-dump.json")
	agent := NewDSH(sec, Config{
		DSHCommand: exe,
		DSHArgs:    []string{"--fake-scenario=text-ok", "--fake-dump=" + dumpPath},
	})
	prompt := "--help & 100% \"quoted\" 中文\n第二行"
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": prompt, "working_dir": sub,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("expected success, got %+v data=%+v", res, res.Data)
	}
	if res.Output != "PLAIN_OK:"+prompt {
		t.Fatalf("unexpected DSH output: %q", res.Output)
	}
	if res.Data["agent"] != "dsh" || res.Data["exit_code"] != 0 || res.Data["format"] != "text" {
		t.Fatalf("unexpected DSH data: %+v", res.Data)
	}
	if res.Data["resumable"] != false || res.Data["session_id"] == "" {
		t.Fatalf("DSH headless sessions are local and not resumable: %+v", res.Data)
	}
	if events, ok := res.Data["events"].([]map[string]any); !ok || len(events) != 0 {
		t.Fatalf("plain DSH output must expose empty events: %#v", res.Data["events"])
	}
	dump := readHelperDump(t, dumpPath)
	wantDir, _ := sec.ResolveAllowedPath(sub, true)
	if !samePath(dump.WorkDir, wantDir) {
		t.Fatalf("default working dir = %s, want workspace %s", dump.WorkDir, wantDir)
	}
	if dump.Stdin != "" {
		t.Fatalf("DSH prompt must be passed as an argument, not stdin: %q", dump.Stdin)
	}
	if !containsSequence(dump.Args, "--profile", "headless", "--fake-scenario=text-ok", "--fake-dump="+dumpPath, "--", prompt) {
		t.Fatalf("unexpected DSH argv: %#v", dump.Args)
	}
	status, ok := agent.GetStatus(res.Data["session_id"].(string))
	if !ok || status.Status != StatusCompleted || status.Agent != "dsh" || status.Resumable {
		t.Fatalf("unexpected DSH status: %+v found=%v", status, ok)
	}
	if _, err := agent.Send(context.Background(), "anything", Request{Prompt: "x"}); !errors.Is(err, ErrResumeUnsupported) {
		t.Fatalf("DSH Send must return ErrResumeUnsupported, got %v", err)
	}
	res, err = agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "x", "session_id": "anything"}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || !strings.Contains(res.Error, "不支持") {
		t.Fatalf("DSH must clearly reject session_id: %+v", res)
	}
}

func TestDSHJSONLOutput(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "dsh-jsonl.json")
	agent := NewDSH(sec, Config{
		DSHCommand: exe,
		DSHArgs:    []string{"--fake-scenario=jsonl-ok", "--fake-dump=" + dumpPath},
	})
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": "dsh jsonl", "working_dir": sub, "format": "auto",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || res.Output != "JSONL_FINAL:dsh jsonl" {
		t.Fatalf("unexpected DSH JSONL result: %+v", res)
	}
	if res.Data["format"] != "jsonl" || res.Data["session_id"] != "thr_test_123" || res.Data["resumable"] != false {
		t.Fatalf("unexpected DSH JSONL data: %+v", res.Data)
	}
	events, ok := res.Data["events"].([]map[string]any)
	if !ok || len(events) != 5 {
		t.Fatalf("expected 5 events, got %#v", res.Data["events"])
	}
	if res.Data["event_count"] != 5 || res.Data["unparsed_lines"] != 1 {
		t.Fatalf("unexpected event metadata: %+v", res.Data)
	}
}

func TestNonZeroExitGivesClearError(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)

	t.Run("codex plain fallback", func(t *testing.T) {
		agent := NewCodex(sec, Config{CodexCommand: exe, CodexArgs: []string{"--fake-scenario=nonzero"}})
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "fail", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Success {
			t.Fatalf("non-zero exit must fail: %+v", res)
		}
		if !strings.Contains(res.Error, "退出码 7") || !strings.Contains(res.Error, "模拟失败: 权限不足") {
			t.Fatalf("error should include exit code and stderr: %q", res.Error)
		}
		if res.Output != "partial-out" {
			t.Fatalf("plain partial stdout should be kept as output: %q", res.Output)
		}
		if res.Data["exit_code"] != 7 || res.Data["format"] != "text" {
			t.Fatalf("unexpected failure data: %+v", res.Data)
		}
		if !strings.Contains(res.Data["stderr"].(string), "模拟失败") {
			t.Fatalf("stderr must be captured in Data: %+v", res.Data)
		}
		if res.Data["session_id"] == "" {
			t.Fatalf("failure must still expose a session id: %+v", res.Data)
		}
		status, ok := agent.GetStatus(res.Data["session_id"].(string))
		if !ok || status.Status != StatusFailed || status.ExitCode != 7 {
			t.Fatalf("unexpected failed session: %+v found=%v", status, ok)
		}
	})

	t.Run("codex jsonl event error", func(t *testing.T) {
		agent := NewCodex(sec, Config{CodexCommand: exe, CodexArgs: []string{"--fake-scenario=nonzero-json"}})
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "fail", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Success {
			t.Fatalf("non-zero exit must fail: %+v", res)
		}
		if !strings.Contains(res.Error, "退出码 3") || !strings.Contains(res.Error, "模型拒绝: 模拟错误") {
			t.Fatalf("error should use the turn.failed event message: %q", res.Error)
		}
		if res.Data["session_id"] != "thr_fail_1" || res.Data["format"] != "jsonl" || res.Data["exit_code"] != 3 {
			t.Fatalf("unexpected failure data: %+v", res.Data)
		}
		events, ok := res.Data["events"].([]map[string]any)
		if !ok || len(events) != 2 {
			t.Fatalf("expected 2 parsed events, got %#v", res.Data["events"])
		}
	})

	t.Run("dsh", func(t *testing.T) {
		agent := NewDSH(sec, Config{DSHCommand: exe, DSHArgs: []string{"--fake-scenario=nonzero"}})
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "fail", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Success || !strings.Contains(res.Error, "DSH CLI 退出码 7") || !strings.Contains(res.Error, "模拟失败: 权限不足") {
			t.Fatalf("unexpected DSH failure: %+v", res)
		}
		if res.Data["exit_code"] != 7 {
			t.Fatalf("unexpected DSH exit code: %+v", res.Data)
		}
	})
}

func TestFatalEventWithZeroExitIsFailure(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	out := parseOutput("{\"type\":\"turn.failed\",\"error\":{\"message\":\"boom\"}}\n", true, 10)
	if out.fatalError != "boom" {
		t.Fatalf("fatal error not extracted: %+v", out)
	}
	agent := NewDSH(sec, Config{DSHCommand: exe, DSHArgs: []string{"--fake-scenario=fatal-zero"}})
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "x", "working_dir": sub}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.Data["exit_code"] != 0 || res.Data["session_id"] != "thr_fatal_0" {
		t.Fatalf("fatal event with exit 0 must fail: %+v data=%+v", res, res.Data)
	}
	if !strings.Contains(res.Error, "exit 0 但轮次失败") || res.Data["status"] != string(StatusFailed) {
		t.Fatalf("unexpected fatal result: %+v data=%+v", res, res.Data)
	}
}

func TestTimeoutViaInputAndDefaultTimeout(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	t.Setenv(helperEnv, "run")

	t.Run("timeout_ms", func(t *testing.T) {
		agent := NewCodex(sec, Config{
			CodexCommand: exe,
			CodexArgs:    []string{"--fake-scenario=sleep"},
		})
		started := time.Now()
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
			"prompt": "sleep", "working_dir": sub, "timeout_ms": 300,
		}))
		elapsed := time.Since(started)
		if err != nil {
			t.Fatal(err)
		}
		if res.Success || res.Data["timed_out"] != true || res.Data["cancelled"] != false {
			t.Fatalf("expected timeout result, got %+v data=%+v", res, res.Data)
		}
		if !strings.Contains(res.Error, "超时") || !strings.Contains(res.Error, "Codex") {
			t.Fatalf("timeout error is not clear: %q", res.Error)
		}
		if elapsed > 8*time.Second {
			t.Fatalf("timed-out child took too long to die: %s", elapsed)
		}
		if res.Data["session_id"] == "" {
			t.Fatalf("timeout must keep session id: %+v", res.Data)
		}
		status, ok := agent.GetStatus(res.Data["session_id"].(string))
		if !ok || status.Status != StatusTimedOut {
			t.Fatalf("unexpected timeout status: %+v found=%v", status, ok)
		}
	})

	t.Run("default timeout", func(t *testing.T) {
		agent := NewDSH(sec, Config{
			DSHCommand:     exe,
			DSHArgs:        []string{"--fake-scenario=sleep"},
			DefaultTimeout: 400 * time.Millisecond,
		})
		started := time.Now()
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "sleep", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Success || res.Data["timed_out"] != true {
			t.Fatalf("default timeout not applied: %+v data=%+v", res, res.Data)
		}
		if elapsed := time.Since(started); elapsed > 8*time.Second {
			t.Fatalf("timed-out child took too long to die: %s", elapsed)
		}
		if !strings.Contains(res.Error, "400ms") {
			t.Fatalf("timeout error should mention the effective timeout: %q", res.Error)
		}
	})
}

func TestContextCancellationKillsProcess(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	agent := NewCodex(sec, Config{CodexCommand: exe, CodexArgs: []string{"--fake-scenario=sleep"}})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	res, err := agent.Execute(ctx, mustJSON(t, map[string]any{"prompt": "sleep", "working_dir": sub}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.Data["cancelled"] != true || res.Data["timed_out"] != false {
		t.Fatalf("expected cancelled result, got %+v data=%+v", res, res.Data)
	}
	if !strings.Contains(res.Error, "取消") {
		t.Fatalf("cancellation error is not clear: %q", res.Error)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("cancelled child took too long to die: %s", elapsed)
	}
	status, ok := agent.GetStatus(res.Data["session_id"].(string))
	if !ok || status.Status != StatusCancelled {
		t.Fatalf("unexpected cancelled status: %+v found=%v", status, ok)
	}
}

func TestAgentAPICancelAndStatus(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	agent := NewDSH(sec, Config{
		DSHCommand:     exe,
		DSHArgs:        []string{"--fake-scenario=sleep"},
		DefaultTimeout: 20 * time.Second,
	})
	ctx, cancelCtx := context.WithCancel(context.Background())
	defer cancelCtx()

	id, err := agent.Start(ctx, Request{Prompt: "sleep", WorkingDir: sub})
	if err != nil {
		t.Fatal(err)
	}
	status, ok := agent.GetStatus(id)
	if !ok || status.Status != StatusRunning || status.Agent != "dsh" {
		t.Fatalf("session should be running right after Start: %+v found=%v", status, ok)
	}
	time.Sleep(250 * time.Millisecond)
	if !agent.Cancel(id) {
		t.Fatal("Cancel should return true for a running session")
	}
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelWait()
	result, err := agent.Wait(waitCtx, id)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCancelled || !result.Cancelled || result.Error == "" {
		t.Fatalf("unexpected cancelled result: %+v", result)
	}
	if agent.Cancel(id) {
		t.Fatal("Cancel must return false for a terminal session")
	}
	status, ok = agent.GetStatus(id)
	if !ok || status.Status != StatusCancelled {
		t.Fatalf("unexpected terminal status: %+v found=%v", status, ok)
	}
	if _, err := agent.Wait(context.Background(), "nope"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound, got %v", err)
	}
}

func TestWorkingDirectoryConfinement(t *testing.T) {
	root, _, sec := newTestSecurity(t)
	outside := t.TempDir()
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "never.json")
	agent := NewCodex(sec, Config{
		CodexCommand: exe,
		CodexArgs:    []string{"--fake-scenario=text-ok", "--fake-dump=" + dumpPath},
	})
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": "hi", "working_dir": outside,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || !strings.Contains(res.Error, "超出") {
		t.Fatalf("outside working directory must be rejected: %+v", res)
	}
	if _, statErr := os.Stat(dumpPath); !os.IsNotExist(statErr) {
		t.Fatal("rejected working directory must not launch the child process")
	}
	if _, err := agent.Start(context.Background(), Request{Prompt: "hi", WorkingDir: outside}); err == nil {
		t.Fatal("Start must also enforce the authorised directory")
	}

	missing := filepath.Join(root, "missing-dir")
	res, err = agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "hi", "working_dir": missing}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || !strings.Contains(res.Error, "工作目录不可用") {
		t.Fatalf("missing directory must be rejected: %+v", res)
	}

	// An empty working_dir defaults to the workspace root.
	res, err = agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "hi"}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("default workspace run failed: %+v", res)
	}
	dump := readHelperDump(t, dumpPath)
	wantRoot, _ := sec.ResolveAllowedPath(root, true)
	if !samePath(dump.WorkDir, wantRoot) {
		t.Fatalf("default child dir = %s, want workspace %s", dump.WorkDir, wantRoot)
	}
}

func TestOutputTruncation(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)

	t.Run("plain stdout and stderr caps", func(t *testing.T) {
		agent := NewCodex(sec, Config{
			CodexCommand:   exe,
			CodexArgs:      []string{"--fake-scenario=big"},
			MaxOutputBytes: 64,
			MaxStdoutBytes: 128,
			MaxStderrBytes: 32,
		})
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
			"prompt": "big", "working_dir": sub, "format": "text",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if !res.Success {
			t.Fatalf("truncation must not fail a successful run: %+v", res)
		}
		if !strings.HasPrefix(res.Output, strings.Repeat("A", 64)) || !strings.Contains(res.Output, "已截断") {
			t.Fatalf("output not truncated as expected: %q", res.Output)
		}
		if res.Data["output_truncated"] != true || res.Data["stdout_truncated"] != true ||
			res.Data["stderr_truncated"] != true || res.Data["truncated"] != true {
			t.Fatalf("truncation flags missing: %+v", res.Data)
		}
		if got := len(res.Data["stderr"].(string)); got != 32 {
			t.Fatalf("stderr cap not applied: len=%d", got)
		}
	})

	t.Run("jsonl events and final text caps", func(t *testing.T) {
		agent := NewCodex(sec, Config{
			CodexCommand:   exe,
			CodexArgs:      []string{"--fake-scenario=jsonl-big"},
			MaxOutputBytes: 128,
			MaxStdoutBytes: 8192,
			MaxStderrBytes: 64,
			MaxEvents:      3,
		})
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "big", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if !res.Success {
			t.Fatalf("expected success, got %+v", res)
		}
		if !strings.HasPrefix(res.Output, "BEGIN-") || strings.Contains(res.Output, "-END") || !strings.Contains(res.Output, "已截断") {
			t.Fatalf("final text was not truncated: %q", res.Output)
		}
		if len(res.Output) > 128+len("\n…（输出超过 128 字节，已截断）") {
			t.Fatalf("output exceeds the configured cap plus marker: %d", len(res.Output))
		}
		if res.Data["output_truncated"] != true || res.Data["stdout_truncated"] != false ||
			res.Data["events_truncated"] != true || res.Data["truncated"] != true {
			t.Fatalf("unexpected truncation flags: %+v", res.Data)
		}
		events, ok := res.Data["events"].([]map[string]any)
		if !ok || len(events) != 3 || res.Data["event_count"] != 3 {
			t.Fatalf("event cap not applied: %#v", res.Data["events"])
		}
		if res.Data["session_id"] != "thr_big_1" {
			t.Fatalf("session id must still be extracted: %+v", res.Data)
		}
	})

	t.Run("utf8 boundary", func(t *testing.T) {
		agent := NewDSH(sec, Config{
			DSHCommand:     exe,
			DSHArgs:        []string{"--fake-scenario=longtext"},
			MaxOutputBytes: 10,
			MaxStdoutBytes: 4096,
		})
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "long", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if !res.Success || res.Data["output_truncated"] != true {
			t.Fatalf("expected truncated success: %+v", res)
		}
		prefix := strings.TrimSuffix(res.Output, "\n…（输出超过 10 字节，已截断）")
		if prefix != "中文输" {
			t.Fatalf("chinese prefix cut incorrectly: %q", prefix)
		}
		if !utf8.ValidString(res.Output) || strings.ContainsRune(res.Output, utf8.RuneError) {
			t.Fatalf("truncated output is not valid UTF-8: %q", res.Output)
		}
	})
}

func TestSessionRetentionPrunesOldestFinished(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	agent := NewDSH(sec, Config{
		DSHCommand:   exe,
		DSHArgs:      []string{"--fake-scenario=text-ok"},
		KeepSessions: 2,
	})
	ids := make([]string, 0, 3)
	for i := 0; i < 3; i++ {
		res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{"prompt": "hi", "working_dir": sub}))
		if err != nil {
			t.Fatal(err)
		}
		if !res.Success {
			t.Fatalf("run %d failed: %+v", i, res)
		}
		ids = append(ids, res.Data["session_id"].(string))
	}
	if _, ok := agent.GetStatus(ids[0]); ok {
		t.Fatal("oldest finished session should have been evicted")
	}
	for _, id := range ids[1:] {
		if _, ok := agent.GetStatus(id); !ok {
			t.Fatalf("recent session %s should still be tracked", id)
		}
	}
}

func TestRegistryIntegration(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	dumpPath := filepath.Join(t.TempDir(), "registry-dump.json")
	registry := toolpkg.NewRegistry()
	codex := NewCodex(sec, Config{
		CodexCommand: exe,
		CodexArgs:    []string{"--fake-scenario=jsonl-ok", "--fake-dump=" + dumpPath},
	})
	dsh := NewDSH(sec, Config{DSHCommand: exe, DSHArgs: []string{"--fake-scenario=text-ok"}})
	if err := registry.Register(codex); err != nil {
		t.Fatalf("register codex.delegate: %v", err)
	}
	if err := registry.Register(dsh); err != nil {
		t.Fatalf("register dsh.delegate: %v", err)
	}
	names := map[string]bool{}
	for _, def := range registry.List() {
		names[def.Name] = true
		if def.Description == "" || len(def.InputSchema) == 0 || def.TimeoutSeconds != 900 {
			t.Fatalf("unexpected tool definition for %s: %+v", def.Name, def)
		}
	}
	if !names["codex.delegate"] || !names["dsh.delegate"] {
		t.Fatalf("missing registered tools: %+v", names)
	}
	if registry.Idempotent("codex.delegate") || registry.Idempotent("dsh.delegate") {
		t.Fatal("external agents must not be idempotent")
	}

	valid := mustJSON(t, map[string]any{"prompt": "分析", "working_dir": sub, "timeout_ms": 5000, "format": "json"})
	if _, err := registry.Validate("codex.delegate", valid); err != nil {
		t.Fatalf("valid codex input rejected: %v", err)
	}
	if _, err := registry.Validate("codex.delegate", mustJSON(t, map[string]any{"prompt": "x", "extra": 1})); err == nil {
		t.Fatal("unknown property should fail validation")
	}
	if _, err := registry.Validate("codex.delegate", mustJSON(t, map[string]any{"prompt": "x", "timeout_ms": 1})); err == nil {
		t.Fatal("timeout_ms below minimum should fail validation")
	}
	if _, err := registry.Validate("dsh.delegate", mustJSON(t, map[string]any{"prompt": ""})); err == nil {
		t.Fatal("empty prompt should fail validation")
	}
	res, err := registry.Execute(context.Background(), "codex.delegate", valid)
	if err != nil {
		t.Fatalf("registry execute: %v", err)
	}
	if !res.Success || res.Output != "JSONL_FINAL:分析" {
		t.Fatalf("unexpected registry result: %+v data=%+v", res, res.Data)
	}
	if res.Data["session_id"] != "thr_test_123" {
		t.Fatalf("registry result lost session id: %+v", res.Data)
	}
}
