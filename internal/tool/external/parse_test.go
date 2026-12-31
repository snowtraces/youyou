package external

import (
	"reflect"
	"strings"
	"testing"
)

func containsSequence(args []string, seq ...string) bool {
	if len(seq) == 0 {
		return true
	}
	for i := 0; i+len(seq) <= len(args); i++ {
		match := true
		for j := range seq {
			if args[i+j] != seq[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func containsToken(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func TestBuildCodexArgsDefaultIsReadOnlyJSONL(t *testing.T) {
	args := buildCodexArgs("json", `D:\work dir\repo`, "", nil)
	want := []string{
		"exec", "--json", "--sandbox", "read-only", "--skip-git-repo-check",
		"--color", "never", "-c", `sandbox_mode="read-only"`, "--cd", `D:\work dir\repo`, "-",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("unexpected default codex args:\n got: %#v\nwant: %#v", args, want)
	}
	for _, forbidden := range []string{"workspace-write", "danger-full-access", "dangerously-bypass-approvals-and-sandbox"} {
		for _, arg := range args {
			if strings.Contains(arg, forbidden) {
				t.Fatalf("default args must not contain %q: %#v", forbidden, args)
			}
		}
	}
}

func TestBuildCodexArgsTextAndExtraArgs(t *testing.T) {
	args := buildCodexArgs("text", "/work", "", []string{"-m", "gpt-test"})
	if containsToken(args, "--json") {
		t.Fatalf("text format must not request --json: %#v", args)
	}
	if !containsSequence(args, "-m", "gpt-test", "-") {
		t.Fatalf("extra args must appear before the stdin prompt marker: %#v", args)
	}
	if !containsSequence(args, "--sandbox", "read-only") {
		t.Fatalf("read-only sandbox flag missing: %#v", args)
	}
	if containsSequence(args, "--sandbox", "workspace-write") {
		t.Fatalf("read-only sandbox must not be overridden: %#v", args)
	}
	if args[len(args)-1] != "-" {
		t.Fatalf("prompt must be read from stdin via trailing '-': %#v", args)
	}
}

func TestBuildCodexArgsResume(t *testing.T) {
	args := buildCodexArgs("json", "/work", "thr_abc", []string{"-m", "gpt-test"})
	wantPrefix := []string{"exec", "resume", "--json", "--skip-git-repo-check", "-c", `sandbox_mode="read-only"`, "-m", "gpt-test", "thr_abc", "-"}
	if !reflect.DeepEqual(args, wantPrefix) {
		t.Fatalf("unexpected resume args:\n got: %#v\nwant: %#v", args, wantPrefix)
	}
	if containsToken(args, "--sandbox") {
		t.Fatalf("resume subcommand does not document --sandbox; read-only must be pinned via -c: %#v", args)
	}
	if containsToken(args, "--cd") {
		t.Fatalf("resume subcommand does not document --cd; the working directory is set on the process: %#v", args)
	}
}

func TestBuildDSHArgs(t *testing.T) {
	args := buildDSHArgs("--help", []string{"--patch", "extra.yml"})
	want := []string{"--profile", "headless", "--patch", "extra.yml", "--", "--help"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("unexpected dsh args:\n got: %#v\nwant: %#v", args, want)
	}
	plain := buildDSHArgs("分析这个仓库", nil)
	wantPlain := []string{"--profile", "headless", "--", "分析这个仓库"}
	if !reflect.DeepEqual(plain, wantPlain) {
		t.Fatalf("unexpected dsh args: %#v", plain)
	}
}

func TestQuoteCmdArg(t *testing.T) {
	cases := map[string]string{
		"":              `""`,
		"plain":         `"plain"`,
		"a b":           `"a b"`,
		`a&b|c<d>e^f`:   `"a&b|c<d>e^f"`,
		`he said "hi"`:  `"he said \"hi\""`,
		`tail\`:         `"tail\\"`,
		`back\slash\\x`: `"back\slash\\x"`,
	}
	for in, want := range cases {
		if got := quoteCmdArg(in); got != want {
			t.Errorf("quoteCmdArg(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestParseOutputJSONLTolerant(t *testing.T) {
	stdout := strings.Join([]string{
		"warning: this line is not JSON",
		`{"type":"thread.started","thread_id":"thr_123"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"id":"item_1","type":"reasoning","text":"thinking"}}`,
		`{"type":"item.completed","item":{"id":"item_2","type":"agent_message","text":"最终回答"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":42}}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":"truncated line`,
	}, "\n")
	out := parseOutput(stdout, true, 100)
	if out.format != "jsonl" {
		t.Fatalf("expected jsonl format, got %q", out.format)
	}
	if out.output != "最终回答" {
		t.Fatalf("unexpected final output: %q", out.output)
	}
	if out.sessionID != "thr_123" {
		t.Fatalf("thread id not extracted: %q", out.sessionID)
	}
	if out.totalEvents != 5 || len(out.events) != 5 {
		t.Fatalf("unexpected event counts: total=%d kept=%d", out.totalEvents, len(out.events))
	}
	if out.unparsed != 2 {
		t.Fatalf("expected 2 unparsed lines (noise + truncated JSON), got %d", out.unparsed)
	}
	if out.eventsTruncated || out.fatalError != "" || out.eventError != "" {
		t.Fatalf("unexpected flags: %+v", out)
	}
}

func TestParseOutputEventsTruncatedButFinalTextExtracted(t *testing.T) {
	stdout := `{"type":"thread.started","thread_id":"thr_cap"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"最后的消息"}}
{"type":"turn.completed"}`
	out := parseOutput(stdout, true, 2)
	if len(out.events) != 2 || out.totalEvents != 4 || !out.eventsTruncated {
		t.Fatalf("events cap not applied: len=%d total=%d truncated=%v", len(out.events), out.totalEvents, out.eventsTruncated)
	}
	if out.output != "最后的消息" || out.sessionID != "thr_cap" {
		t.Fatalf("final text/session must still be extracted from events beyond the cap: %+v", out)
	}
}

func TestParseOutputPlainTextFallback(t *testing.T) {
	cases := []string{
		"hello\nworld\n",
		`{"answer":"plain json without type"}`,
		"not json at all",
	}
	for _, stdout := range cases {
		out := parseOutput(stdout, true, 100)
		if out.format != "text" {
			t.Errorf("expected text fallback for %q, got %q", stdout, out.format)
		}
		if len(out.events) != 0 {
			t.Errorf("expected no events for %q, got %#v", stdout, out.events)
		}
		if out.output != strings.TrimRight(stdout, "\r\n") {
			t.Errorf("plain output changed: got %q for %q", out.output, stdout)
		}
	}
	out := parseOutput("line1\r\nline2\r\n", false, 100)
	if out.output != "line1\r\nline2" || out.format != "text" {
		t.Fatalf("forced text mode failed: %+v", out)
	}
}

func TestParseOutputFatalAndNonFatalErrors(t *testing.T) {
	fatal := parseOutput("{\"type\":\"thread.started\",\"thread_id\":\"thr_err\"}\n{\"type\":\"turn.failed\",\"error\":{\"message\":\"模型额度不足\"}}\n", true, 100)
	if fatal.fatalError != "模型额度不足" || fatal.eventError != "模型额度不足" {
		t.Fatalf("fatal error not extracted: %+v", fatal)
	}
	if fatal.sessionID != "thr_err" || fatal.output != "" {
		t.Fatalf("unexpected fatal parse result: %+v", fatal)
	}

	nonFatal := parseOutput("{\"type\":\"error\",\"message\":\"临时错误\"}\n{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"仍完成\"}}\n", true, 100)
	if nonFatal.fatalError != "" {
		t.Fatalf("a standalone error event must not be fatal: %+v", nonFatal)
	}
	if nonFatal.eventError != "临时错误" || nonFatal.output != "仍完成" {
		t.Fatalf("error/message extraction failed: %+v", nonFatal)
	}
}

func TestParseOutputDeltasAndSessionVariants(t *testing.T) {
	deltas := parseOutput("{\"type\":\"thread.started\",\"thread_id\":\"t1\"}\n{\"type\":\"agent_message_delta\",\"delta\":\"你\"}\n{\"type\":\"agent_message_delta\",\"delta\":\"好\"}\n{\"type\":\"turn.completed\"}\n", true, 100)
	if deltas.output != "你好" {
		t.Fatalf("delta accumulation failed: %q", deltas.output)
	}

	dshEvent := `{"method":"session/started","params":{"session":{"id":"session-abc"}}}` + "\n" +
		`{"type":"assistant/message","sessionId":"session-abc","data":{"message":{"content":[{"type":"text","text":"DSH "},{"type":"text","text":"事件"}]}}}` + "\n"
	event := parseOutput(dshEvent, true, 100)
	if event.output != "DSH 事件" {
		t.Fatalf("structured message text not extracted: %q", event.output)
	}
	if event.sessionID != "session-abc" {
		t.Fatalf("session id not extracted from params/session: %q", event.sessionID)
	}
}

func TestTruncateUTF8Boundary(t *testing.T) {
	got, truncated := truncateUTF8("你好世界", 7)
	if got != "你好" || !truncated {
		t.Fatalf("truncateUTF8 mid-rune = %q, %v; want 你好, true", got, truncated)
	}
	got, truncated = truncateUTF8("abcdef", 6)
	if got != "abcdef" || truncated {
		t.Fatalf("short string must not be truncated: %q, %v", got, truncated)
	}
	got, truncated = truncateUTF8("abc", 2)
	if got != "ab" || !truncated {
		t.Fatalf("ascii truncate failed: %q, %v", got, truncated)
	}
}
