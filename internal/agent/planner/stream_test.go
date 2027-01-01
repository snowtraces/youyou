package planner

import (
	"context"
	"errors"
	"testing"

	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/task"
)

type stubStreamProvider struct {
	chunks []model.ChatChunk
	err    error
}

func (s *stubStreamProvider) Chat(ctx context.Context, req model.ChatRequest) (*model.ChatResponse, error) {
	return &model.ChatResponse{Content: "unused"}, nil
}

func (s *stubStreamProvider) Stream(ctx context.Context, req model.ChatRequest) (<-chan model.ChatChunk, error) {
	if s.err != nil {
		return nil, s.err
	}
	ch := make(chan model.ChatChunk, len(s.chunks))
	for _, c := range s.chunks {
		ch <- c
	}
	close(ch)
	return ch, nil
}

func TestStreamFinalResponseSuccess(t *testing.T) {
	var deltas []string
	ctx := task.WithStream(context.Background(), func(u task.StreamUpdate) {
		deltas = append(deltas, u.Delta)
	})
	p := &stubStreamProvider{
		chunks: []model.ChatChunk{
			{Delta: "hello "},
			{Delta: "world"},
			{Usage: &model.Usage{PromptTokens: 12, CompletionTokens: 8, TotalTokens: 20}},
		},
	}
	content, usage, used, err := streamFinalResponse(ctx, p, model.ChatRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !used {
		t.Fatal("expected usedStream=true")
	}
	if content != "hello world" {
		t.Fatalf("content = %q, want %q", content, "hello world")
	}
	if usage == nil || usage.PromptTokens != 12 || usage.CompletionTokens != 8 || usage.TotalTokens != 20 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	if len(deltas) != 2 || deltas[0] != "hello " || deltas[1] != "world" {
		t.Fatalf("unexpected deltas: %#v", deltas)
	}
}

func TestStreamFinalResponseFallbackBeforeContent(t *testing.T) {
	p := &stubStreamProvider{err: errors.New("stream not supported")}
	_, _, used, err := streamFinalResponse(context.Background(), p, model.ChatRequest{})
	if used {
		t.Fatal("expected usedStream=false when stream fails before producing content")
	}
	if err == nil {
		t.Fatal("expected non-nil error")
	}
}

func TestStreamFinalResponseNoFallbackAfterPartialContent(t *testing.T) {
	p := &stubStreamProvider{
		chunks: []model.ChatChunk{
			{Delta: "partial"},
			{Error: errors.New("connection dropped")},
		},
	}
	_, _, used, err := streamFinalResponse(context.Background(), p, model.ChatRequest{})
	if !used {
		t.Fatal("expected usedStream=true after partial content was emitted")
	}
	if err == nil {
		t.Fatal("expected non-nil error")
	}
}
