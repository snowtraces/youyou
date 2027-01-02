// Package shell provides PowerShell and command-shell execution adapters.
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

type Adapter struct {
	name        string
	description string
	shell       string
	security    *security.Service
}

type input struct {
	Command    string            `json:"command"`
	WorkingDir string            `json:"working_dir"`
	Env        map[string]string `json:"env"`
	TimeoutMS  int               `json:"timeout_ms"`
	Shell      string            `json:"shell"`
}

func NewPowerShell(sec *security.Service) *Adapter {
	return &Adapter{
		name:        tool.PowerShellRun,
		description: "Run a PowerShell command as the current non-elevated Windows user. Returns stdout, stderr, exit code and duration. High-risk commands are elevated to L3/L4 by the security policy.",
		shell:       "powershell",
		security:    sec,
	}
}

func NewShell(sec *security.Service) *Adapter {
	return &Adapter{
		name:        tool.ShellRun,
		description: "Run a command in the selected shell (PowerShell by default, or cmd). Working directory is confined to authorised directories; returns stdout, stderr and exit code.",
		shell:       "powershell",
		security:    sec,
	}
}

func (a *Adapter) Name() string               { return a.name }
func (a *Adapter) Description() string        { return a.description }
func (a *Adapter) RiskLevel() types.RiskLevel { return types.RiskL2 }
func (a *Adapter) Timeout() time.Duration     { return 10 * time.Minute }

func (a *Adapter) InputSchema() map[string]any {
	properties := map[string]any{
		"command":     map[string]any{"type": "string", "minLength": 1, "maxLength": 20000},
		"working_dir": map[string]any{"type": "string", "description": "Optional directory inside an authorised root. Defaults to the workspace."},
		"env":         map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		"timeout_ms":  map[string]any{"type": "integer", "minimum": 100, "maximum": 600000, "description": "Optional timeout in milliseconds. Always set a reasonable value (e.g. 30000-60000) for commands that may block."},
	}
	if a.name == tool.ShellRun {
		properties["shell"] = map[string]any{"type": "string", "enum": []any{"powershell", "cmd"}}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           properties,
		"required":             []any{"command"},
		"additionalProperties": false,
	}
}

func (a *Adapter) OutputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"exit_code": map[string]any{"type": "integer"},
			"stdout":    map[string]any{"type": "string"},
			"stderr":    map[string]any{"type": "string"},
			"timed_out": map[string]any{"type": "boolean"},
			"truncated": map[string]any{"type": "boolean"},
		},
	}
}

func (a *Adapter) Execute(ctx context.Context, raw json.RawMessage) (*types.ToolResult, error) {
	var in input
	if err := json.Unmarshal(raw, &in); err != nil {
		return &types.ToolResult{Success: false, Error: "无效的 Shell 参数: " + err.Error()}, nil
	}
	workDir, err := a.security.ResolveAllowedPathFor(ctx, in.WorkingDir, true)
	if err != nil {
		return &types.ToolResult{Success: false, Error: err.Error()}, nil
	}
	info, err := os.Stat(workDir)
	if err != nil || !info.IsDir() {
		return &types.ToolResult{Success: false, Error: "工作目录不存在或不是目录: " + workDir}, nil
	}
	if in.TimeoutMS > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(in.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	selected := a.shell
	if a.name == tool.ShellRun && in.Shell != "" {
		selected = in.Shell
	}
	var cmd *exec.Cmd
	switch selected {
	case "cmd":
		if runtime.GOOS != "windows" {
			return &types.ToolResult{Success: false, Error: "cmd.exe 仅在 Windows 上可用"}, nil
		}
		cmd = exec.CommandContext(ctx, "cmd.exe", "/D", "/S", "/C", in.Command)
	case "powershell":
		exe, err := findPowerShell()
		if err != nil {
			return &types.ToolResult{Success: false, Error: err.Error()}, nil
		}
		script := "$ProgressPreference='SilentlyContinue'\n" +
			"$OutputEncoding = [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n" +
			"$ErrorActionPreference='Stop'\n" +
			in.Command + "\n" +
			"if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }\n"
		cmd = exec.CommandContext(ctx, exe, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	default:
		return &types.ToolResult{Success: false, Error: "不支持的 Shell: " + selected}, nil
	}
	// Never flash a console window when the desktop app runs a hidden child
	// shell, and kill the entire child process tree on timeout/cancellation.
	// stdout/stderr are still captured through the pipes below.
	configureProcessTree(cmd)
	cmd.Dir = workDir
	cmd.Env = mergedEnvironment(in.Env)
	cmd.Stdin = nil
	stdout := &limitedBuffer{limit: 512 * 1024, onLine: func(line string) {
		tool.ReportProgress(ctx, tool.ProgressUpdate{
			Stage:   a.name,
			Message: "脚本输出：" + line,
		})
	}}
	stderr := &limitedBuffer{limit: 512 * 1024, onLine: func(line string) {
		tool.ReportProgress(ctx, tool.ProgressUpdate{
			Stage:   a.name,
			Message: "脚本错误输出：" + line,
		})
	}}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	tool.ReportProgress(ctx, tool.ProgressUpdate{
		Stage:   a.name,
		Message: fmt.Sprintf("正在启动 %s 脚本", selected),
		Detail:  strings.TrimSpace(in.Command),
	})
	preparedAt := time.Now()
	runErr := cmd.Run()
	duration := time.Since(preparedAt)
	exitCode := 0
	timedOut := false
	cancelled := false
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				timedOut = true
			} else {
				cancelled = true
			}
		}
	}
	success := runErr == nil && !timedOut && !cancelled
	errorText := ""
	if timedOut {
		errorText = "命令执行超时"
	} else if cancelled {
		errorText = "命令执行已取消"
	} else if runErr != nil {
		errorText = strings.TrimSpace(stderr.String())
		if errorText == "" {
			errorText = runErr.Error()
		}
	}
	output := strings.TrimRight(stdout.Format(), "\r\n")
	if output == "" {
		output = strings.TrimRight(stderr.Format(), "\r\n")
	}
	data := map[string]any{
		"exit_code":   exitCode,
		"stdout":      stdout.String(),
		"stderr":      stderr.String(),
		"timed_out":   timedOut,
		"cancelled":   cancelled,
		"truncated":   stdout.truncated || stderr.truncated,
		"duration_ms": duration.Milliseconds(),
		"command":     in.Command,
		"working_dir": workDir,
	}
	return &types.ToolResult{
		Success: success,
		Output:  output,
		Error:   errorText,
		Data:    data,
		Metadata: map[string]any{
			"exit_code":    exitCode,
			"stderr":       stderr.String(),
			"timed_out":    timedOut,
			"duration_ms":  duration.Milliseconds(),
			"untrusted":    true,
			"content_kind": "shell-output",
		},
	}, nil
}

func findPowerShell() (string, error) {
	if path, err := exec.LookPath("powershell.exe"); err == nil {
		return path, nil
	}
	if path, err := exec.LookPath("pwsh"); err == nil {
		return path, nil
	}
	return "", errors.New("未找到 PowerShell（powershell.exe 或 pwsh）")
}

func mergedEnvironment(overrides map[string]string) []string {
	env := os.Environ()
	for key, value := range overrides {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, '\x00') {
			continue
		}
		prefix := strings.ToUpper(key) + "="
		replaced := false
		for i, existing := range env {
			if strings.HasPrefix(strings.ToUpper(existing), prefix) {
				env[i] = key + "=" + value
				replaced = true
				break
			}
		}
		if !replaced {
			env = append(env, key+"="+value)
		}
	}
	return env
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
	onLine    func(string)
	pending   string
	lastEmit  time.Time
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	original := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	if b.onLine != nil {
		b.pending += string(p)
		for {
			idx := strings.IndexByte(b.pending, '\n')
			if idx < 0 {
				break
			}
			line := strings.TrimSpace(b.pending[:idx])
			b.pending = b.pending[idx+1:]
			if line == "" {
				continue
			}
			now := time.Now()
			if now.Sub(b.lastEmit) >= 800*time.Millisecond {
				b.lastEmit = now
				b.onLine(line)
			}
		}
		if len(b.pending) > 4096 {
			b.pending = b.pending[len(b.pending)-1024:]
		}
	}
	return original, nil
}

func (b *limitedBuffer) String() string {
	raw := b.buf.Bytes()
	if utf8.Valid(raw) {
		return string(raw)
	}
	if runtime.GOOS == "windows" {
		if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(raw); err == nil && utf8.Valid(decoded) {
			return string(decoded)
		}
	}
	return string(raw)
}

func (b *limitedBuffer) Format() string {
	text := b.String()
	if b.truncated {
		return fmt.Sprintf("%s\n…（输出超过 %d 字节，已截断）", text, b.limit)
	}
	return text
}
