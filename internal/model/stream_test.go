package model

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func collectStream(t *testing.T, ch <-chan ChatChunk) []ChatChunk {
	t.Helper()
	var chunks []ChatChunk
	deadline := time.After(5 * time.Second)
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				return chunks
			}
			chunks = append(chunks, chunk)
		case <-deadline:
			t.Fatalf("timed out waiting for stream to close; received %d chunks", len(chunks))
		}
	}
}

func streamText(chunks []ChatChunk) string {
	var b strings.Builder
	for _, chunk := range chunks {
		b.WriteString(chunk.Delta)
	}
	return b.String()
}

func firstStreamError(chunks []ChatChunk) error {
	for _, chunk := range chunks {
		if chunk.Error != nil {
			return chunk.Error
		}
	}
	return nil
}

const (
	toolCallStartEvent = `data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":""}}]},"finish_reason":null}]}`
	toolCallDeltaEvent = `data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":\"x\"}"}}]},"finish_reason":null}]}`
)

func TestOpenAIStream_Basic(t *testing.T) {
	gotCh := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotCh <- captureJSONRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer does not support flushing")
			return
		}
		write := func(s string) {
			_, _ = io.WriteString(w, s)
			flusher.Flush()
		}
		write(`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}` + "\n\n")
		write(`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}` + "\n\n")

		// Split one event across two network writes to exercise line
		// reassembly across reads.
		event := `data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":null}]}` + "\n\n"
		write(event[:25])
		time.Sleep(5 * time.Millisecond)
		write(event[25:])

		write(toolCallStartEvent + "\n\n")
		write(toolCallDeltaEvent + "\n\n")
		write(`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n")
		write(`data: {"id":"c1","model":"m","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}` + "\n\n")
		write("data: [DONE]\n\n")
		// Anything after [DONE] must be ignored.
		write(`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"content":"IGNORED"},"finish_reason":null}]}` + "\n\n")
	})

	client := newTestClient(t, srv.URL+"/v1", nil)
	ch, err := client.Stream(context.Background(), ChatRequest{
		Messages:  []Message{{Role: RoleUser, Content: "hi"}},
		MaxTokens: 32,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collectStream(t, ch)

	got := <-gotCh
	if got.method != http.MethodPost || got.path != "/v1/chat/completions" {
		t.Errorf("request = %s %s, want POST /v1/chat/completions", got.method, got.path)
	}
	if got.auth != "Bearer sk-config" {
		t.Errorf("Authorization = %q, want %q", got.auth, "Bearer sk-config")
	}
	if got.accept != "text/event-stream" {
		t.Errorf("Accept = %q, want text/event-stream", got.accept)
	}
	if got.body["stream"] != true {
		t.Errorf("stream = %v, want true", got.body["stream"])
	}
	if got.body["max_tokens"] != float64(32) {
		t.Errorf("max_tokens = %v, want 32", got.body["max_tokens"])
	}
	streamOpts, ok := got.body["stream_options"].(map[string]any)
	if !ok || streamOpts["include_usage"] != true {
		t.Errorf("stream_options = %#v, want include_usage=true", got.body["stream_options"])
	}

	if len(chunks) != 6 {
		t.Fatalf("received %d chunks, want 6: %#v", len(chunks), chunks)
	}
	for i, chunk := range chunks {
		if chunk.Error != nil {
			t.Fatalf("chunk %d has unexpected error: %v", i, chunk.Error)
		}
	}
	if chunks[0].ID != "c1" || chunks[0].Model != "m" || chunks[0].Delta != "Hel" {
		t.Errorf("chunks[0] = %+v, want content Hel from c1/m", chunks[0])
	}
	if chunks[1].Delta != "lo" {
		t.Errorf("chunks[1].Delta = %q, want lo", chunks[1].Delta)
	}
	if len(chunks[2].ToolCalls) != 1 {
		t.Fatalf("chunks[2].ToolCalls = %#v, want 1 entry", chunks[2].ToolCalls)
	}
	firstCall := chunks[2].ToolCalls[0]
	if firstCall.Index != 0 || firstCall.ID != "call_1" || firstCall.Type != "function" ||
		firstCall.Function.Name != "lookup" || firstCall.Function.Arguments != "" {
		t.Errorf("chunks[2].ToolCalls[0] = %+v", firstCall)
	}
	if len(chunks[3].ToolCalls) != 1 {
		t.Fatalf("chunks[3].ToolCalls = %#v, want 1 entry", chunks[3].ToolCalls)
	}
	fragment := chunks[3].ToolCalls[0]
	if fragment.Index != 0 || fragment.ID != "" || fragment.Function.Name != "" || fragment.Function.Arguments != `{"q":"x"}` {
		t.Errorf("chunks[3].ToolCalls[0] = %+v", fragment)
	}
	if chunks[4].FinishReason != "stop" || chunks[4].Delta != "" || len(chunks[4].ToolCalls) != 0 {
		t.Errorf("chunks[4] = %+v, want finish_reason stop only", chunks[4])
	}
	if chunks[5].Usage == nil || *chunks[5].Usage != (Usage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14}) {
		t.Errorf("chunks[5].Usage = %+v, want {10 4 14}", chunks[5].Usage)
	}
	if chunks[5].FinishReason != "" || chunks[5].Delta != "" {
		t.Errorf("chunks[5] = %+v, want usage-only chunk", chunks[5])
	}
	if text := streamText(chunks); text != "Hello" {
		t.Errorf("concatenated content = %q, want Hello", text)
	}
}

func TestOpenAIStream_MultilineCRLFAndTrailingEOF(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		write := func(s string) {
			_, _ = io.WriteString(w, s)
			flusher.Flush()
		}
		write(": keep-alive\r\n\r\n")
		write("event: message\r\nid: 1\r\nretry: 1000\r\n")
		// One SSE event whose JSON payload spans three data: lines.
		write("data: {\"id\":\"c1\",\r\n")
		write("data: \"choices\":[{\"index\":0,\"delta\":{\"content\":\"multi\"},\r\n")
		write("data: \"finish_reason\":\"stop\"}]}\r\n\r\n")
		write("data:{\"id\":\"c1\",\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\r\n\r\n")
		// No blank line after the final [DONE] and no trailing newline: the
		// pending event must still be flushed at EOF.
		write("data: [DONE]\r\n")
	})
	client := newTestClient(t, srv.URL, nil)
	ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collectStream(t, ch)
	if len(chunks) != 2 {
		t.Fatalf("received %d chunks, want 2: %#v", len(chunks), chunks)
	}
	if err := firstStreamError(chunks); err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}
	if chunks[0].Delta != "multi" || chunks[0].FinishReason != "stop" {
		t.Errorf("chunks[0] = %+v, want content multi and finish_reason stop", chunks[0])
	}
	if chunks[1].Usage == nil || *chunks[1].Usage != (Usage{PromptTokens: 1, CompletionTokens: 2, TotalTokens: 3}) {
		t.Errorf("chunks[1].Usage = %+v, want {1 2 3}", chunks[1].Usage)
	}
}

func TestOpenAIStream_CompletesWithoutDoneMarker(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		// Final event without a trailing blank line, newline, or [DONE].
		_, _ = io.WriteString(w, `data: {"id":"c1","choices":[{"index":0,"delta":{"content":"tail"},"finish_reason":"stop"}]}`)
	})
	client := newTestClient(t, srv.URL, nil)
	ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collectStream(t, ch)
	if len(chunks) != 1 {
		t.Fatalf("received %d chunks, want 1: %#v", len(chunks), chunks)
	}
	if chunks[0].Delta != "tail" || chunks[0].FinishReason != "stop" || chunks[0].Error != nil {
		t.Errorf("chunks[0] = %+v, want content tail and finish_reason stop", chunks[0])
	}
}

func TestOpenAIStream_OmitStreamUsage(t *testing.T) {
	gotCh := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotCh <- captureJSONRequest(t, r)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.OmitStreamUsage = true })
	ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collectStream(t, ch)
	if len(chunks) != 0 {
		t.Errorf("received %d chunks for a [DONE]-only stream: %#v", len(chunks), chunks)
	}
	got := <-gotCh
	if _, ok := got.body["stream_options"]; ok {
		t.Errorf("stream_options = %#v, want it omitted", got.body["stream_options"])
	}
	if got.body["stream"] != true {
		t.Errorf("stream = %v, want true", got.body["stream"])
	}
}

func TestOpenAIStream_HTTPErrorIsSynchronous(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid api key","type":"authentication_error"}}`)
	})
	client := newTestClient(t, srv.URL, nil)
	ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err == nil {
		t.Fatal("Stream returned nil error for HTTP 401")
	}
	if ch != nil {
		t.Errorf("Stream returned channel %v alongside synchronous error", ch)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error %T is not *APIError: %v", err, err)
	}
	if apiErr.StatusCode != http.StatusUnauthorized || apiErr.Operation != "stream" || apiErr.Message != "invalid api key" {
		t.Errorf("APIError = %+v", apiErr)
	}
	if !strings.Contains(err.Error(), "HTTP 401 Unauthorized") || !strings.Contains(err.Error(), "invalid api key") {
		t.Errorf("Error() = %q, want HTTP status and provider message", err.Error())
	}
}

func TestOpenAIStream_JSONResponseFallback(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, `{"id":"c1","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"whole","tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`)
		})
		client := newTestClient(t, srv.URL, nil)
		ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		chunks := collectStream(t, ch)
		if len(chunks) != 3 {
			t.Fatalf("received %d chunks, want 3: %#v", len(chunks), chunks)
		}
		if chunks[0].Delta != "whole" {
			t.Errorf("chunks[0].Delta = %q, want whole", chunks[0].Delta)
		}
		if len(chunks[1].ToolCalls) != 1 {
			t.Fatalf("chunks[1].ToolCalls = %#v, want 1 entry", chunks[1].ToolCalls)
		}
		call := chunks[1].ToolCalls[0]
		if call.Index != 0 || call.ID != "call_1" || call.Function.Name != "f" || call.Function.Arguments != "{}" {
			t.Errorf("tool call delta = %+v", call)
		}
		if chunks[2].FinishReason != "tool_calls" || chunks[2].Usage == nil || *chunks[2].Usage != (Usage{PromptTokens: 2, CompletionTokens: 3, TotalTokens: 5}) {
			t.Errorf("final chunk = %+v", chunks[2])
		}
	})

	t.Run("error envelope", func(t *testing.T) {
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, `{"error":{"message":"bad upstream"}}`)
		})
		client := newTestClient(t, srv.URL, nil)
		ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
		if err == nil || ch != nil {
			t.Fatalf("Stream = (%v, %v), want (nil, error)", ch, err)
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Message != "bad upstream" || apiErr.Operation != "stream" {
			t.Errorf("error = %v, want *APIError{Operation: stream, Message: bad upstream}", err)
		}
	})
}

func TestOpenAIStream_MidStreamError(t *testing.T) {
	tests := []struct {
		name            string
		extraEvent      string
		wantErrContains string
		wantAPIMessage  string
	}{
		{
			name:            "malformed json",
			extraEvent:      "data: {not json}\n\n",
			wantErrContains: "decode chunk",
		},
		{
			name:            "error envelope",
			extraEvent:      `data: {"error":{"message":"upstream overloaded","type":"server_error"}}` + "\n\n",
			wantErrContains: "upstream overloaded",
			wantAPIMessage:  "upstream overloaded",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				flusher := w.(http.Flusher)
				_, _ = io.WriteString(w, `data: {"id":"c1","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":null}]}`+"\n\n")
				flusher.Flush()
				_, _ = io.WriteString(w, tt.extraEvent)
				flusher.Flush()
			})
			client := newTestClient(t, srv.URL, nil)
			ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			chunks := collectStream(t, ch)
			gotErr := firstStreamError(chunks)
			if gotErr == nil {
				t.Fatalf("stream ended without an error chunk: %#v", chunks)
			}
			if !strings.Contains(gotErr.Error(), tt.wantErrContains) {
				t.Errorf("stream error = %q, want it to contain %q", gotErr.Error(), tt.wantErrContains)
			}
			if tt.wantAPIMessage != "" {
				var apiErr *APIError
				if !errors.As(gotErr, &apiErr) || apiErr.Message != tt.wantAPIMessage || apiErr.Operation != "stream" {
					t.Errorf("stream error = %#v, want *APIError{Operation: stream, Message: %q}", gotErr, tt.wantAPIMessage)
				}
				if apiErr.StatusCode != 0 {
					t.Errorf("APIError.StatusCode = %d, want 0 for in-band stream error", apiErr.StatusCode)
				}
			}
			if text := streamText(chunks); text != "ok" {
				t.Errorf("content before error = %q, want ok", text)
			}
			// The terminal error must be the last chunk and the channel closed.
			last := chunks[len(chunks)-1]
			if last.Error == nil {
				t.Errorf("last chunk does not carry the error: %+v", last)
			}
		})
	}
}

func TestOpenAIStream_ContextCancel(t *testing.T) {
	t.Run("mid-stream cancel", func(t *testing.T) {
		release := make(chan struct{})
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher := w.(http.Flusher)
			_, _ = io.WriteString(w, `data: {"id":"c1","choices":[{"index":0,"delta":{"content":"first"},"finish_reason":null}]}`+"\n\n")
			flusher.Flush()
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(10 * time.Second):
			}
		})
		// Registered after newTestServer so it runs before the server cleanup;
		// cleanup must not depend on the server observing the client cancel.
		t.Cleanup(func() { close(release) })
		client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.Timeout = 5 * time.Second })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ch, err := client.Stream(ctx, ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		select {
		case chunk, ok := <-ch:
			if !ok {
				t.Fatal("stream closed before the first chunk")
			}
			if chunk.Error != nil || chunk.Delta != "first" {
				t.Fatalf("first chunk = %+v, want delta first", chunk)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for the first chunk")
		}
		cancel()
		rest := collectStream(t, ch)
		gotErr := firstStreamError(rest)
		if !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("terminal stream error = %v, want context.Canceled", gotErr)
		}
		if errors.Is(gotErr, context.DeadlineExceeded) {
			t.Errorf("terminal stream error = %v, should not be a deadline error", gotErr)
		}
		if last := rest[len(rest)-1]; last.Error == nil {
			t.Errorf("last chunk does not carry the cancellation error: %+v", last)
		}
	})

	t.Run("already canceled", func(t *testing.T) {
		hit := make(chan struct{}, 1)
		release := make(chan struct{})
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case hit <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(10 * time.Second):
			}
		})
		t.Cleanup(func() { close(release) })
		client := newTestClient(t, srv.URL, nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		ch, err := client.Stream(ctx, ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
		if err == nil || ch != nil {
			t.Fatalf("Stream = (%v, %v), want (nil, error)", ch, err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		select {
		case <-hit:
			t.Error("client sent a request with a pre-canceled context")
		default:
		}
	})
}

func TestOpenAIStream_Timeout(t *testing.T) {
	release := make(chan struct{})
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		_, _ = io.WriteString(w, `data: {"id":"c1","choices":[{"index":0,"delta":{"content":"first"},"finish_reason":null}]}`+"\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		case <-time.After(10 * time.Second):
		}
	})
	t.Cleanup(func() { close(release) })
	client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.Timeout = 150 * time.Millisecond })
	start := time.Now()
	ch, err := client.Stream(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	chunks := collectStream(t, ch)
	gotErr := firstStreamError(chunks)
	if !errors.Is(gotErr, context.DeadlineExceeded) {
		t.Fatalf("terminal stream error = %v, want context.DeadlineExceeded", gotErr)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("stream ran for %v, timeout did not abort it", elapsed)
	}
	if text := streamText(chunks); text != "first" {
		t.Errorf("content received before timeout = %q, want first", text)
	}
}
