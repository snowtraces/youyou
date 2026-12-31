package shell

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/security"
)

func newTestAdapter(t *testing.T) (*Adapter, string) {
	t.Helper()
	root := t.TempDir()
	sec, err := security.NewService(security.Policy{Workspace: root})
	if err != nil {
		t.Fatal(err)
	}
	return NewPowerShell(sec), root
}

func TestPowerShellCapturesOutputAndExitCode(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell adapter targets Windows")
	}
	a, root := newTestAdapter(t)
	raw, _ := json.Marshal(map[string]any{"command": "Write-Output 'hello-youyou'; Get-Location | Select-Object -ExpandProperty Path"})
	res, err := a.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Success || !strings.Contains(res.Output, "hello-youyou") {
		t.Fatalf("unexpected success result: %+v", res)
	}
	expectedDir, err := filepath.EvalSymlinks(root)
	if err != nil {
		expectedDir = root
	}
	if !strings.Contains(strings.ToLower(res.Output), strings.ToLower(strings.TrimSpace(expectedDir))) {
		t.Fatalf("working directory not reflected in output: %q", res.Output)
	}
	raw, _ = json.Marshal(map[string]any{"command": "[Console]::Error.WriteLine('boom'); exit 7"})
	res, err = a.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.Data["exit_code"] != 7 {
		t.Fatalf("expected failure with exit code 7, got %+v data=%+v", res, res.Data)
	}
	if !strings.Contains(res.Error, "boom") {
		t.Fatalf("stderr not captured in error: %q", res.Error)
	}
}

func TestPowerShellRespectsTimeoutAndCancellation(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell adapter targets Windows")
	}
	a, _ := newTestAdapter(t)
	raw, _ := json.Marshal(map[string]any{"command": "Start-Sleep -Seconds 5", "timeout_ms": 150})
	res, err := a.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.Data["timed_out"] != true {
		t.Fatalf("expected timeout result, got %+v data=%+v", res, res.Data)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err = a.Execute(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || res.Data["cancelled"] != true {
		t.Fatalf("expected cancellation result, got %+v data=%+v", res, res.Data)
	}
}

func TestPowerShellRejectsWorkingDirectoryOutsideWorkspace(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell adapter targets Windows")
	}
	a, root := newTestAdapter(t)
	outside := filepath.Dir(root)
	raw, _ := json.Marshal(map[string]any{"command": "Get-Location", "working_dir": outside})
	res, err := a.Execute(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if res.Success || !strings.Contains(res.Error, "超出") {
		t.Fatalf("outside working directory should be rejected, got %+v", res)
	}
}
