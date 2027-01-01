package task

import (
	"context"
	"testing"

	"github.com/snowtraces/youyou/internal/model"
)

func TestReportUsage(t *testing.T) {
	var got []UsageUpdate
	ctx := WithUsage(context.Background(), func(update UsageUpdate) {
		got = append(got, update)
	})

	// Nil and empty usage should be ignored.
	ReportUsage(ctx, "planning", "gpt-4o", nil)
	ReportUsage(ctx, "planning", "gpt-4o", &model.Usage{})
	if len(got) != 0 {
		t.Fatalf("expected 0 updates for empty usage, got %d", len(got))
	}

	// Missing total_tokens should fall back to prompt + completion.
	ReportUsage(ctx, " planning ", " gpt-4o ", &model.Usage{
		PromptTokens:     120,
		CompletionTokens: 45,
	})
	if len(got) != 1 {
		t.Fatalf("expected 1 update, got %d", len(got))
	}
	if got[0].Stage != "planning" || got[0].Model != "gpt-4o" {
		t.Fatalf("unexpected stage/model: %+v", got[0])
	}
	if got[0].PromptTokens != 120 || got[0].CompletionTokens != 45 || got[0].TotalTokens != 165 {
		t.Fatalf("unexpected token counts: %+v", got[0])
	}

	// Explicit total_tokens is preserved.
	ReportUsage(ctx, "finalizing", "deepseek-chat", &model.Usage{
		PromptTokens:     200,
		CompletionTokens: 80,
		TotalTokens:      300,
	})
	if len(got) != 2 || got[1].TotalTokens != 300 {
		t.Fatalf("expected explicit total_tokens=300, got %+v", got)
	}
}
