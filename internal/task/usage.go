package task

import (
	"context"
	"strings"

	"github.com/snowtraces/youyou/internal/model"
)

// UsageUpdate reports token usage for one LLM call inside a task lifecycle stage.
type UsageUpdate struct {
	Stage            string
	Model            string
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

type UsageFunc func(UsageUpdate)

type usageContextKey struct{}

// WithUsage attaches a token usage reporter to ctx. Passing nil returns ctx unchanged.
func WithUsage(ctx context.Context, fn UsageFunc) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, usageContextKey{}, fn)
}

// ReportUsage emits token usage metrics to any usage reporter on ctx.
// Nil usage or all-zero counts are ignored.
func ReportUsage(ctx context.Context, stage, modelName string, usage *model.Usage) {
	if ctx == nil || usage == nil {
		return
	}
	total := usage.TotalTokens
	if total <= 0 {
		total = usage.PromptTokens + usage.CompletionTokens
	}
	if usage.PromptTokens <= 0 && usage.CompletionTokens <= 0 && total <= 0 {
		return
	}
	fn, ok := ctx.Value(usageContextKey{}).(UsageFunc)
	if !ok || fn == nil {
		return
	}
	fn(UsageUpdate{
		Stage:            strings.TrimSpace(stage),
		Model:            strings.TrimSpace(modelName),
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      total,
	})
}
