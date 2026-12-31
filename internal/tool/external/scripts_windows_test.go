package external

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestNpmShimResolution(t *testing.T) {
	dir := t.TempDir()
	shimDir := filepath.Join(dir, "nodejs")
	jsDir := filepath.Join(shimDir, "node_modules", "@scope", "cli")
	if err := os.MkdirAll(jsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nodeExe := filepath.Join(shimDir, "node.exe")
	entry := filepath.Join(jsDir, "bin.js")
	for _, path := range []string{nodeExe, entry} {
		if err := os.WriteFile(path, []byte("dummy"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shim := filepath.Join(shimDir, "fake.cmd")
	shimContent := "@ECHO off\r\n" +
		"GOTO start\r\n" +
		"SET dp0=%~dp0\r\n" +
		"IF EXIST \"%dp0%\\node.exe\" (\r\n  SET \"_prog=%dp0%\\node.exe\"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n)\r\n" +
		"endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\"  \"%dp0%\\node_modules\\@scope\\cli\\bin.js\" %*\r\n"
	if err := os.WriteFile(shim, []byte(shimContent), 0o644); err != nil {
		t.Fatal(err)
	}
	inv, ok := resolveNpmShimInvocation(shim, []string{"--profile", "headless", "--", "hello world"})
	if !ok {
		t.Fatal("npm-style shim was not recognised")
	}
	if !samePath(inv.exe, nodeExe) {
		t.Fatalf("resolved node = %s, want %s", inv.exe, nodeExe)
	}
	wantArgs := []string{entry, "--profile", "headless", "--", "hello world"}
	if len(inv.args) != len(wantArgs) {
		t.Fatalf("unexpected args: %#v", inv.args)
	}
	for i := range wantArgs {
		if !samePath(inv.args[i], wantArgs[i]) && inv.args[i] != wantArgs[i] {
			t.Fatalf("args[%d] = %q, want %q", i, inv.args[i], wantArgs[i])
		}
	}

	// A hand-written batch file must not be unwrapped.
	plain := filepath.Join(dir, "plain.cmd")
	if err := os.WriteFile(plain, []byte("@echo off\r\necho hello %*\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolveNpmShimInvocation(plain, []string{"x"}); ok {
		t.Fatal("a non-npm batch file must not be treated as a node shim")
	}

	// buildInvocation for a plain .cmd must go through cmd.exe, never direct.
	inv, err := buildInvocation(plain, []string{"hello world"}, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(filepath.Base(inv.exe), "cmd.exe") || inv.cmdLine == "" {
		t.Fatalf("plain .cmd must be wrapped by cmd.exe with an explicit command line: %+v", inv)
	}
	if !strings.Contains(inv.cmdLine, "/D /V:OFF /S /C") || !strings.Contains(inv.cmdLine, `"`+plain+`"`) {
		t.Fatalf("unexpected cmd.exe command line: %s", inv.cmdLine)
	}

	// A .ps1 must be wrapped by PowerShell -File.
	ps := filepath.Join(dir, "fake.ps1")
	if err := os.WriteFile(ps, []byte("Write-Output hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	inv, err = buildInvocation(ps, []string{"a", "b"}, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToLower(filepath.Base(inv.exe)), "powershell") && !strings.EqualFold(filepath.Base(inv.exe), "pwsh.exe") {
		t.Fatalf(".ps1 must run through PowerShell, got %s", inv.exe)
	}
	if !containsSequence(inv.args, "-File", ps, "a", "b") {
		t.Fatalf("unexpected PowerShell argv: %#v", inv.args)
	}
}

func TestWindowsCMDFakeCLI(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	scriptDir := filepath.Join(t.TempDir(), "cmd scripts with space")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(scriptDir, "fake-dsh.cmd")
	content := "@echo off\r\nchcp 65001 >nul\r\necho CMD_OK:%*\r\n"
	if err := os.WriteFile(script, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	agent := NewDSH(sec, Config{DSHCommand: script})
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": "hello & cmd", "working_dir": sub, "format": "text",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("cmd fallback failed: %+v data=%+v", res, res.Data)
	}
	// cmd.exe keeps the quotes from the command line when expanding %*, which
	// also proves the args arrived as one quoted token each.
	want := `CMD_OK:"--profile" "headless" "--" "hello & cmd"`
	if strings.TrimSpace(res.Output) != want {
		t.Fatalf("cmd script output = %q, want %q", res.Output, want)
	}

	// cmd.exe expands %VAR% even inside quotes, so such prompts must be
	// rejected before spawning anything rather than being passed through.
	res, err = agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": "100% & echo injected", "working_dir": sub,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || !strings.Contains(res.Error, ".cmd/.bat") {
		t.Fatalf("unsafe prompt for cmd fallback must be rejected clearly: %+v", res)
	}
}

func TestWindowsPowerShellFakeCLI(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	scriptDir := filepath.Join(t.TempDir(), "ps scripts with space")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(scriptDir, "fake-dsh.ps1")
	content := "$ErrorActionPreference = 'Stop'\r\n" +
		"$OutputEncoding = [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\r\n" +
		"Write-Output ('PS_OK:' + $args[-1])\r\n"
	if err := os.WriteFile(script, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	agent := NewDSH(sec, Config{DSHCommand: script})
	prompt := "检查 \"引号\" & 100% ^ 中文 --help\n第二行"
	res, err := agent.Execute(context.Background(), mustJSON(t, map[string]any{
		"prompt": prompt, "working_dir": sub, "format": "text",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success {
		t.Fatalf("PowerShell fallback failed: %+v data=%+v", res, res.Data)
	}
	if res.Output != "PS_OK:"+prompt {
		t.Fatalf("PowerShell script did not receive the prompt intact:\n got: %q\nwant: %q", res.Output, "PS_OK:"+prompt)
	}
}

func processAliveWindows(pid uint32) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

func TestCancelKillsProcessTree(t *testing.T) {
	_, sub, sec := newTestSecurity(t)
	exe := helperExe(t)
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	agent := NewCodex(sec, Config{
		CodexCommand:   exe,
		CodexArgs:      []string{"--fake-scenario=tree", "--fake-pid=" + pidFile},
		DefaultTimeout: 20 * time.Second,
	})
	id, err := agent.Start(context.Background(), Request{Prompt: "tree", WorkingDir: sub})
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidFile); err == nil {
			if parsed, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && parsed > 0 {
				pid = parsed
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pid == 0 {
		_ = agent.Cancel(id)
		t.Fatal("grandchild helper never wrote its pid file")
	}
	cleanup := func() {
		_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
	}
	defer cleanup()
	if !processAliveWindows(uint32(pid)) {
		t.Fatalf("grandchild pid %d exited before cancellation", pid)
	}
	if !agent.Cancel(id) {
		t.Fatal("Cancel should report that the running session was signalled")
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := agent.Wait(waitCtx, id)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != StatusCancelled {
		t.Fatalf("unexpected status after Cancel: %+v", result)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !processAliveWindows(uint32(pid)) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d survived process-tree cancellation", pid)
}
