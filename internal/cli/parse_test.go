package cli

import (
	"strings"
	"testing"
)

func TestParseModes(t *testing.T) {
	cases := []struct {
		args     []string
		mode     Mode
		wantArgs int
	}{
		{nil, ModeDesktop, 0},
		{[]string{"desktop"}, ModeDesktop, 0},
		{[]string{"agent"}, ModeAgent, 0},
		{[]string{"agent", "--help"}, ModeHelp, 0},
		{[]string{"backup", "D:/tmp/a.db"}, ModeBackup, 1},
		{[]string{"restore", "D:/tmp/a.db"}, ModeRestore, 1},
		{[]string{"integrity"}, ModeIntegrity, 0},
		{[]string{"help"}, ModeHelp, 0},
		{[]string{"--version"}, ModeVersion, 0},
	}
	for _, tc := range cases {
		got, err := Parse(tc.args)
		if err != nil {
			t.Errorf("Parse(%v) error: %v", tc.args, err)
			continue
		}
		if got.Mode != tc.mode || len(got.Args) != tc.wantArgs {
			t.Errorf("Parse(%v) = mode %s args %v, want %s/%d", tc.args, got.Mode, got.Args, tc.mode, tc.wantArgs)
		}
	}
	for _, args := range [][]string{{"unknown"}, {"desktop", "extra"}, {"agent", "extra"}} {
		if _, err := Parse(args); err == nil {
			t.Errorf("Parse(%v) unexpectedly succeeded", args)
		}
	}
	usage := Usage("YOUYOU.exe")
	for _, text := range []string{"desktop", "agent", "backup", "restore", "integrity"} {
		if !strings.Contains(usage, text) {
			t.Errorf("usage missing %q", text)
		}
	}
	if !strings.Contains(usage, "YOUYOU_WORKSPACE") || !strings.Contains(usage, "~/.youyou/workspace") ||
		strings.Contains(usage, "默认进程启动目录") {
		t.Fatalf("usage has stale YOUYOU_WORKSPACE description:\n%s", usage)
	}
}
