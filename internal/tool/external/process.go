package external

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// invocation is a fully resolved child process. cmdLine is only used on
// Windows for cmd.exe script fallbacks where Go's argv escaping is not enough.
type invocation struct {
	exe     string
	args    []string
	cmdLine string
	stdin   string
	workDir string
}

type processOutcome struct {
	stdout          string
	stderr          string
	stdoutTruncated bool
	stderrTruncated bool
	exitCode        int
	startErr        error
	timedOut        bool
	cancelled       bool
	duration        time.Duration
}

// runInvocation executes the child process bound to ctx. Cancellation kills
// the whole process tree (see killProcessTree) and WaitDelay guards against
// grandchildren that keep stdout/stderr pipes open.
func runInvocation(ctx context.Context, inv invocation, cfg Config) processOutcome {
	return runInvocationWithProgress(ctx, inv, cfg, nil)
}

func runInvocationWithProgress(ctx context.Context, inv invocation, cfg Config, onStdoutLine func(string)) processOutcome {
	stdout := &limitedBuffer{limit: cfg.MaxStdoutBytes}
	stderr := &limitedBuffer{limit: cfg.MaxStderrBytes}
	cmd := exec.CommandContext(ctx, inv.exe, inv.args...)
	cmd.Dir = inv.workDir
	if inv.stdin != "" {
		cmd.Stdin = strings.NewReader(inv.stdin)
	}
	var lw *lineCallbackWriter
	if onStdoutLine != nil {
		lw = &lineCallbackWriter{dst: stdout, onLine: onStdoutLine, maxLineBytes: 256 << 10}
		cmd.Stdout = lw
	} else {
		cmd.Stdout = stdout
	}
	cmd.Stderr = stderr
	applyCommandLine(cmd, inv.cmdLine)
	prepareProcess(cmd)
	cmd.Cancel = func() error { return killProcessTree(cmd) }
	cmd.WaitDelay = 3 * time.Second

	started := time.Now()
	runErr := cmd.Run()
	if lw != nil {
		lw.Flush()
	}
	out := processOutcome{
		stdout:          stdout.String(),
		stderr:          stderr.String(),
		stdoutTruncated: stdout.truncated,
		stderrTruncated: stderr.truncated,
		duration:        time.Since(started),
	}
	if runErr == nil {
		return out
	}
	out.exitCode = -1
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			out.timedOut = true
		} else {
			out.cancelled = true
		}
	}
	var exitErr *exec.ExitError
	switch {
	case errors.As(runErr, &exitErr):
		out.exitCode = exitErr.ExitCode()
	case errors.Is(runErr, exec.ErrWaitDelay) && cmd.ProcessState != nil:
		// The process already exited; WaitDelay only closed lingering
		// inherited stdout/stderr pipes.
		out.exitCode = cmd.ProcessState.ExitCode()
	case !out.timedOut && !out.cancelled:
		out.startErr = runErr
	}
	return out
}

// limitedBuffer retains at most limit bytes while always reporting the full
// write so the child process never blocks on a full pipe.
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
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
	return original, nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// lineCallbackWriter mirrors writes to dst and invokes onLine for each
// newline-terminated line so live progress updates can be emitted without
// waiting for the child process to exit. Oversized single lines are dropped
// from the line buffer (never from dst) to keep memory bounded.
type lineCallbackWriter struct {
	dst          *limitedBuffer
	onLine       func(string)
	maxLineBytes int
	line         bytes.Buffer
	skip         bool
}

func (w *lineCallbackWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		if idx < 0 {
			w.appendFragment(p)
			break
		}
		w.appendFragment(p[:idx])
		w.emitLine()
		p = p[idx+1:]
	}
	return n, err
}

func (w *lineCallbackWriter) Flush() {
	if w.line.Len() > 0 && !w.skip {
		w.emitLine()
	}
	w.line.Reset()
	w.skip = false
}

func (w *lineCallbackWriter) appendFragment(frag []byte) {
	if w.skip || len(frag) == 0 {
		return
	}
	if w.maxLineBytes > 0 && w.line.Len()+len(frag) > w.maxLineBytes {
		w.line.Reset()
		w.skip = true
		return
	}
	_, _ = w.line.Write(frag)
}

func (w *lineCallbackWriter) emitLine() {
	if !w.skip {
		line := strings.TrimSuffix(w.line.String(), "\r")
		if w.onLine != nil {
			w.onLine(line)
		}
	}
	w.line.Reset()
	w.skip = false
}
