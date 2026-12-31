package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	// maxCommandStdout bounds what is read from a recognition command. A
	// transcript is tiny; larger output is treated as a misbehaving command.
	maxCommandStdout = 4 << 20
	// maxCommandStderr bounds captured diagnostics that may end up in errors.
	maxCommandStderr = 64 << 10
	// maxStderrSummary caps how much stderr is embedded in an error message.
	maxStderrSummary = 512
)

// commandProvider runs a local executable for each transcription.
//
// The WAV bytes are written to a fresh temporary file, every "{audio}" token in
// the argument template is replaced with that path, and the command's stdout is
// used as the transcript. No shell is involved, so arguments are not subject to
// shell quoting or expansion. The temporary file is removed when Transcribe
// returns, including on timeout, cancellation and failure.
type commandProvider struct {
	command string
	args    []string
	timeout time.Duration
}

func (p *commandProvider) Transcribe(ctx context.Context, wav []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(wav) == 0 {
		return "", fmt.Errorf("%w: 录音数据为空", ErrInvalidWAV)
	}
	if len(wav) > MaxWAVBytes {
		return "", fmt.Errorf("%w: 录音超过 %d 字节上限", ErrInvalidWAV, MaxWAVBytes)
	}

	tmp, err := os.CreateTemp("", "youyou-voice-*.wav")
	if err != nil {
		return "", fmt.Errorf("创建临时 WAV 失败: %w", err)
	}
	tmpPath := tmp.Name()
	// os.Remove is best effort on Windows if another process still holds the
	// file; normal completion and cancellation both release it first.
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(wav); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("写入临时 WAV 失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("关闭临时 WAV 失败: %w", err)
	}

	args := make([]string, len(p.args))
	for i, arg := range p.args {
		args[i] = strings.ReplaceAll(arg, audioPlaceholder, tmpPath)
	}

	runCtx := ctx
	if p.timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, p.timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, p.command, args...)
	configureCommand(cmd)
	stdout := &cappedBuffer{limit: maxCommandStdout}
	stderr := &cappedBuffer{limit: maxCommandStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	runErr := cmd.Run()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if runErr != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("%w（识别命令超过 %s 未完成）", ErrTimeout, p.timeout)
		}
		if summary := summarizeStderr(stderr.String()); summary != "" {
			return "", fmt.Errorf("运行识别命令失败: %w（stderr: %s）", runErr, summary)
		}
		return "", fmt.Errorf("运行识别命令失败: %w", runErr)
	}
	if stdout.truncated {
		return "", fmt.Errorf("%w（%d 字节）", ErrOutputTooLarge, maxCommandStdout)
	}
	text := trimTranscript(stdout.String())
	if text == "" {
		if summary := summarizeStderr(stderr.String()); summary != "" {
			return "", fmt.Errorf("%w（stderr: %s）", ErrNoOutput, summary)
		}
		return "", ErrNoOutput
	}
	return text, nil
}

// trimTranscript removes surrounding whitespace and a leading UTF-8 BOM that
// some Windows command-line tools emit.
func trimTranscript(raw string) string {
	text := strings.TrimSpace(raw)
	text = strings.TrimPrefix(text, "\uFEFF")
	return strings.TrimSpace(text)
}

func summarizeStderr(raw string) string {
	text := strings.Join(strings.Fields(raw), " ")
	runes := []rune(text)
	if len(runes) > maxStderrSummary {
		return string(runes[:maxStderrSummary]) + "…"
	}
	return text
}

// cappedBuffer keeps at most limit bytes but always reports the full write as
// successful, so a verbose child process is drained instead of blocked on a
// full pipe.
type cappedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	total := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		if total > 0 {
			b.truncated = true
		}
		return total, nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return total, nil
	}
	_, _ = b.buf.Write(p)
	return total, nil
}

func (b *cappedBuffer) String() string {
	return b.buf.String()
}
