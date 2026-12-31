package external

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const helperEnv = "YOUYOU_EXTERNAL_TEST_HELPER"

// TestMain lets the test binary double as a fake Codex/DSH CLI. The helper is
// only activated by an environment variable set in tests, so no real model or
// network request is ever made.
func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "run" {
		os.Exit(helperMain(os.Args[1:]))
	}
	os.Exit(m.Run())
}

type helperDump struct {
	Args    []string `json:"args"`
	Stdin   string   `json:"stdin"`
	WorkDir string   `json:"work_dir"`
	PID     int      `json:"pid"`
}

func helperMain(args []string) int {
	scenario := "text-ok"
	dumpPath := ""
	pidFile := ""
	for _, arg := range args {
		switch {
		case strings.HasPrefix(arg, "--fake-scenario="):
			scenario = strings.TrimPrefix(arg, "--fake-scenario=")
		case strings.HasPrefix(arg, "--fake-dump="):
			dumpPath = strings.TrimPrefix(arg, "--fake-dump=")
		case strings.HasPrefix(arg, "--fake-pid="):
			pidFile = strings.TrimPrefix(arg, "--fake-pid=")
		}
	}
	stdinBytes, _ := io.ReadAll(os.Stdin)
	prompt := strings.TrimSpace(string(stdinBytes))
	if prompt == "" {
		prompt = helperPromptFromArgs(args)
	}
	if dumpPath != "" {
		wd, _ := os.Getwd()
		payload, _ := json.Marshal(helperDump{
			Args: args, Stdin: string(stdinBytes), WorkDir: wd, PID: os.Getpid(),
		})
		_ = os.WriteFile(dumpPath, payload, 0o600)
	}
	switch scenario {
	case "jsonl-ok":
		fmt.Println("warning: this line is not JSON")
		fmt.Println(`{"type":"thread.started","thread_id":"thr_test_123"}`)
		fmt.Println(`{"type":"turn.started"}`)
		fmt.Println(`{"type":"item.completed","item":{"id":"item_1","type":"reasoning","text":"internal thinking"}}`)
		msg, _ := json.Marshal(map[string]any{
			"type": "item.completed",
			"item": map[string]any{"id": "item_2", "type": "agent_message", "text": "JSONL_FINAL:" + prompt},
		})
		fmt.Println(string(msg))
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":1}}`)
		return 0
	case "text-ok":
		fmt.Printf("PLAIN_OK:%s\n", prompt)
		return 0
	case "nonzero":
		fmt.Println("partial-out")
		fmt.Fprintln(os.Stderr, "模拟失败: 权限不足")
		return 7
	case "nonzero-json":
		fmt.Println(`{"type":"thread.started","thread_id":"thr_fail_1"}`)
		fmt.Println(`{"type":"turn.failed","error":{"message":"模型拒绝: 模拟错误"}}`)
		fmt.Fprintln(os.Stderr, "stderr detail")
		return 3
	case "fatal-zero":
		fmt.Println(`{"type":"thread.started","thread_id":"thr_fatal_0"}`)
		fmt.Println(`{"type":"turn.failed","error":{"message":"exit 0 但轮次失败"}}`)
		return 0
	case "sleep":
		fmt.Println("SLEEP_STARTED")
		time.Sleep(30 * time.Second)
		return 0
	case "tree":
		child := exec.Command(os.Args[0], "--fake-scenario=grandchild", "--fake-pid="+pidFile)
		if err := child.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 9
		}
		fmt.Println("TREE_STARTED")
		_ = child.Wait()
		return 0
	case "grandchild":
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
		time.Sleep(60 * time.Second)
		return 0
	case "big":
		fmt.Print(strings.Repeat("A", 5000))
		fmt.Fprint(os.Stderr, strings.Repeat("E", 500))
		return 0
	case "jsonl-big":
		fmt.Println(`{"type":"thread.started","thread_id":"thr_big_1"}`)
		for i := 0; i < 8; i++ {
			fmt.Printf("{\"type\":\"item.completed\",\"item\":{\"id\":\"r%d\",\"type\":\"reasoning\",\"text\":\"thinking\"}}\n", i)
		}
		msg, _ := json.Marshal(map[string]any{
			"type": "item.completed",
			"item": map[string]any{"id": "final", "type": "agent_message", "text": "BEGIN-" + strings.Repeat("Z", 600) + "-END"},
		})
		fmt.Println(string(msg))
		fmt.Println(`{"type":"turn.completed"}`)
		return 0
	case "longtext":
		fmt.Print(strings.Repeat("中文输出", 100))
		return 0
	}
	fmt.Fprintf(os.Stderr, "unknown fake scenario %q\n", scenario)
	return 2
}

// helperPromptFromArgs returns the DSH prompt (the single argument after
// "--"), falling back to the last argument for simple invocations.
func helperPromptFromArgs(args []string) string {
	for i := len(args) - 1; i >= 0; i-- {
		if args[i] == "--" && i+1 < len(args) {
			return args[i+1]
		}
	}
	if len(args) > 0 {
		return args[len(args)-1]
	}
	return ""
}

// helperExe returns the absolute path of the test binary used as fake CLI.
func helperExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnv, "run")
	return exe
}

func readHelperDump(t *testing.T, path string) helperDump {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read helper dump %s: %v", path, err)
	}
	var dump helperDump
	if err := json.Unmarshal(raw, &dump); err != nil {
		t.Fatalf("decode helper dump: %v", err)
	}
	return dump
}
