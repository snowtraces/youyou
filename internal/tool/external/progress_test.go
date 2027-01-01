package external

import (
	"bytes"
	"strings"
	"testing"
)

func TestSummarizeExternalLine(t *testing.T) {
	tests := []struct {
		name       string
		line       string
		wantOK     bool
		wantMsg    string
		wantDetail string
	}{
		{
			name:   "empty line skipped",
			line:   "   \r\n",
			wantOK: false,
		},
		{
			name:   "high frequency delta skipped",
			line:   `{"type":"agent_message_delta","delta":"hi"}`,
			wantOK: false,
		},
		{
			name:       "thread started",
			line:       `{"type":"thread.started","thread_id":"thr_123"}`,
			wantOK:     true,
			wantMsg:    "Codex 已建立会话",
			wantDetail: "thr_123",
		},
		{
			name:       "command execution completed",
			line:       `{"type":"item.completed","item":{"type":"command_execution","command":"go test ./..."}}`,
			wantOK:     true,
			wantMsg:    "Codex 命令执行完成",
			wantDetail: "go test ./...",
		},
		{
			name:    "reasoning",
			line:    `{"type":"item.started","item":{"type":"reasoning"}}`,
			wantOK:  true,
			wantMsg: "Codex 正在分析",
		},
		{
			name:       "plain text fallback",
			line:       "Analyzing repository structure...",
			wantOK:     true,
			wantMsg:    "Codex 输出进展",
			wantDetail: "Analyzing repository structure...",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msg, detail, ok := summarizeExternalLine("Codex", tc.line)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (msg=%q, detail=%q)", ok, tc.wantOK, msg, detail)
			}
			if !ok {
				return
			}
			if msg != tc.wantMsg || detail != tc.wantDetail {
				t.Fatalf("got (%q, %q), want (%q, %q)", msg, detail, tc.wantMsg, tc.wantDetail)
			}
		})
	}
}

func TestLineCallbackWriter(t *testing.T) {
	dst := &limitedBuffer{limit: 1024}
	var lines []string
	lw := &lineCallbackWriter{
		dst:          dst,
		maxLineBytes: 16,
		onLine: func(line string) {
			lines = append(lines, line)
		},
	}
	_, _ = lw.Write([]byte("one\r\ntw"))
	_, _ = lw.Write([]byte("o\n"))
	// Oversized line is skipped from callbacks but kept in dst.
	_, _ = lw.Write([]byte(strings.Repeat("x", 32) + "\n"))
	_, _ = lw.Write([]byte("tail"))
	lw.Flush()

	if len(lines) != 3 || lines[0] != "one" || lines[1] != "two" || lines[2] != "tail" {
		t.Fatalf("unexpected lines: %#v", lines)
	}
	if !bytes.Contains([]byte(dst.String()), []byte(strings.Repeat("x", 32))) {
		t.Fatal("expected oversized line to still be retained in destination buffer")
	}
}
