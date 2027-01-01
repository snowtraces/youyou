//go:build windows

package shell

import (
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHideConsoleWindowConfiguresChildProcess(t *testing.T) {
	cmd := exec.Command("powershell.exe", "-NoProfile")
	hideConsoleWindow(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr was not configured")
	}
	if !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("child shell would create a visible console: %+v", cmd.SysProcAttr)
	}
}

func TestConfigureProcessTreeSetsCancelAndWaitDelay(t *testing.T) {
	cmd := exec.Command("powershell.exe", "-NoProfile")
	configureProcessTree(cmd)
	if cmd.Cancel == nil {
		t.Fatal("Cancel was not configured for process tree termination")
	}
	if cmd.WaitDelay != processWaitDelay {
		t.Fatalf("expected WaitDelay=%s, got %s", processWaitDelay, cmd.WaitDelay)
	}
}

func TestPowerShellTimeoutKillsChildProcessTree(t *testing.T) {
	a, _ := newTestAdapter(t)
	script := "$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoLogo','-NoProfile','-Command','Start-Sleep -Seconds 30' -PassThru -WindowStyle Hidden; Write-Output ('CHILD_PID=' + $p.Id); $p.WaitForExit()"
	raw, _ := json.Marshal(map[string]any{"command": script, "timeout_ms": 1500})
	start := time.Now()
	res, err := a.Execute(context.Background(), raw)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.Data["timed_out"] != true {
		t.Fatalf("expected timeout result, got %+v data=%+v", res, res.Data)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("timeout took too long to return: %s", elapsed)
	}
	var childPID int
	for _, line := range strings.Split(res.Output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "CHILD_PID=") {
			id, convErr := strconv.Atoi(strings.TrimPrefix(line, "CHILD_PID="))
			if convErr == nil {
				childPID = id
			}
		}
	}
	if childPID <= 0 {
		t.Fatalf("failed to capture child pid from output: %q", res.Output)
	}
	check := exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-Command", "if (Get-Process -Id "+strconv.Itoa(childPID)+" -ErrorAction SilentlyContinue) { 'ALIVE' } else { 'GONE' }")
	hideConsoleWindow(check)
	out, err := check.Output()
	if err != nil {
		t.Fatalf("failed to check child process status: %v", err)
	}
	if strings.TrimSpace(string(out)) != "GONE" {
		_ = exec.Command("taskkill.exe", "/T", "/F", "/PID", strconv.Itoa(childPID)).Run()
		t.Fatalf("child process %d survived timeout cleanup", childPID)
	}
}
