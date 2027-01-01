package planner

import (
	"context"
	"strings"
	"testing"

	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/task"
)

func TestDirectResponseStreamExtractor(t *testing.T) {
	chunks := []string{
		`{"goal":"chat","steps":[],`,
		`"direct_res`,
		`ponse":"你好`,
		`\n世界 \"ok\" `,
		`\u4e2d\u6587`,
		` \uD83D\uDE00"`,
		`}`,
	}
	ext := newDirectResponseStreamExtractor()
	var out strings.Builder
	for _, chunk := range chunks {
		out.WriteString(ext.Feed(chunk))
	}
	want := "你好\n世界 \"ok\" 中文 😀"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
	if !ext.Emitted() {
		t.Fatal("expected Emitted() to be true")
	}
}

func TestDirectResponseStreamExtractorIgnoresNestedKey(t *testing.T) {
	input := `{"meta":{"direct_response":"should ignore"},"steps":[],"direct_response":"real answer"}`
	ext := newDirectResponseStreamExtractor()
	got := ext.Feed(input)
	if got != "real answer" {
		t.Fatalf("got %q, want %q", got, "real answer")
	}
}

func TestDirectResponseStreamExtractorNull(t *testing.T) {
	ext := newDirectResponseStreamExtractor()
	got := ext.Feed(`{"steps":[{"title":"x"}],"direct_response":null}`)
	if got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	if ext.Emitted() {
		t.Fatal("expected Emitted() to be false")
	}
}

func TestStreamPlanResponseEmitsDirectDeltas(t *testing.T) {
	var deltas strings.Builder
	ctx := task.WithStream(context.Background(), func(u task.StreamUpdate) {
		deltas.WriteString(u.Delta)
	})
	p := &stubStreamProvider{
		chunks: []model.ChatChunk{
			{Delta: `{"steps":[],"direct_response":"第一段`},
			{Delta: `，第二段"}`, FinishReason: "stop"},
		},
	}
	resp, emitted, used, err := streamPlanResponse(ctx, p, model.ChatRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !used || !emitted {
		t.Fatalf("expected used=true emitted=true, got used=%v emitted=%v", used, emitted)
	}
	if deltas.String() != "第一段，第二段" {
		t.Fatalf("deltas = %q, want %q", deltas.String(), "第一段，第二段")
	}
	if resp == nil || resp.FinishReason != "stop" || !strings.Contains(resp.Content, `"direct_response"`) {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestDirectResponseStreamExtractorSplitUTF8(t *testing.T) {
	full := `{"steps":[],"direct_response":"你好世界"}`
	ext := newDirectResponseStreamExtractor()
	var out strings.Builder
	// Feed one byte at a time so every multi-byte rune splits across chunks.
	for i := 0; i < len(full); i++ {
		out.WriteString(ext.Feed(full[i : i+1]))
	}
	if out.String() != "你好世界" {
		t.Fatalf("got %q, want %q", out.String(), "你好世界")
	}
}
