//go:build windows

package settings

import (
	"context"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

func detectSystemProxies() []types.DetectedProxy {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const key = `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	enableOut, err := queryRegValue(ctx, key, "ProxyEnable")
	if err != nil || !strings.Contains(strings.ToLower(enableOut), "0x1") {
		return nil
	}
	serverOut, err := queryRegValue(ctx, key, "ProxyServer")
	if err != nil {
		return nil
	}
	return parseWindowsProxyServer(extractRegSZ(serverOut, "ProxyServer"))
}

func queryRegValue(ctx context.Context, key, value string) (string, error) {
	cmd := exec.CommandContext(ctx, "reg", "query", key, "/v", value)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func extractRegSZ(output, valueName string) string {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(trimmed), strings.ToLower(valueName)) {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) >= 3 {
			return strings.Join(fields[2:], " ")
		}
	}
	return ""
}

func detectProcessProxies() []types.DetectedProxy {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	const script = `$procs = @{}; Get-Process | ForEach-Object { $procs[[int]$_.Id] = $_.ProcessName }; ` +
		`Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | ` +
		`Where-Object { $_.LocalAddress -in @('127.0.0.1','::1','0.0.0.0','::') } | ` +
		`ForEach-Object { $n = $procs[[int]$_.OwningProcess]; if ($n) { "$n|$($_.OwningProcess)|$($_.LocalPort)" } }`
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseProcessListeners(string(out))
}
