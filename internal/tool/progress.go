package tool

import (
	"context"
	"strings"
)

// ProgressUpdate describes an in-flight execution milestone reported by a tool
// or planner stage while work is still running (network requests, retries,
// fallback engines, script output, etc.).
type ProgressUpdate struct {
	Stage       string `json:"stage,omitempty"`
	Message     string `json:"message"`
	Detail      string `json:"detail,omitempty"`
	Attempt     int    `json:"attempt,omitempty"`
	MaxAttempts int    `json:"max_attempts,omitempty"`
}

type ProgressFunc func(ProgressUpdate)

type progressContextKey struct{}

// WithProgress attaches a live progress reporter to ctx. Passing nil returns
// ctx unchanged.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressContextKey{}, fn)
}

// ReportProgress delivers a live progress update to any reporter attached to
// ctx. Empty messages are ignored so callers can emit updates safely.
func ReportProgress(ctx context.Context, update ProgressUpdate) {
	if ctx == nil {
		return
	}
	update.Message = strings.TrimSpace(update.Message)
	update.Stage = strings.TrimSpace(update.Stage)
	update.Detail = strings.TrimSpace(update.Detail)
	if update.Message == "" {
		return
	}
	fn, ok := ctx.Value(progressContextKey{}).(ProgressFunc)
	if !ok || fn == nil {
		return
	}
	fn(update)
}
