package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type capturedRequest struct {
	method      string
	path        string
	auth        string
	accept      string
	contentType string
	body        map[string]any
}

func captureJSONRequest(t *testing.T, r *http.Request) capturedRequest {
	t.Helper()
	body := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decode request body: %v", err)
	}
	return capturedRequest{
		method:      r.Method,
		path:        r.URL.Path,
		auth:        r.Header.Get("Authorization"),
		accept:      r.Header.Get("Accept"),
		contentType: r.Header.Get("Content-Type"),
		body:        body,
	}
}

// newTestServer starts an httptest server whose active connections are closed
// before the server waits for handlers, so a failing test cannot hang on a
// blocked streaming handler.
func newTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	return srv
}

func newTestClient(t *testing.T, baseURL string, mutate func(*OpenAIConfig)) *OpenAIClient {
	t.Helper()
	cfg := OpenAIConfig{BaseURL: baseURL, APIKey: "sk-config", Model: "cfg-model"}
	if mutate != nil {
		mutate(&cfg)
	}
	client, err := NewOpenAIClient(cfg)
	if err != nil {
		t.Fatalf("NewOpenAIClient: %v", err)
	}
	return client
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func TestOpenAIChat_Basic(t *testing.T) {
	gotCh := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotCh <- captureJSONRequest(t, r)
		writeJSON(w, `{"id":"chatcmpl-1","model":"cfg-model","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	})
	client := newTestClient(t, srv.URL+"/v1", nil)
	temperature := 0.2
	resp, err := client.Chat(context.Background(), ChatRequest{
		Messages:    []Message{{Role: RoleSystem, Content: "be brief"}, {Role: RoleUser, Content: "hi"}},
		Temperature: &temperature,
		MaxTokens:   256,
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}

	got := <-gotCh
	if got.method != http.MethodPost || got.path != "/v1/chat/completions" {
		t.Errorf("request = %s %s, want POST /v1/chat/completions", got.method, got.path)
	}
	if got.auth != "Bearer sk-config" {
		t.Errorf("Authorization = %q, want %q", got.auth, "Bearer sk-config")
	}
	if got.contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got.contentType)
	}
	if got.accept != "application/json" {
		t.Errorf("Accept = %q, want application/json", got.accept)
	}
	if got.body["model"] != "cfg-model" {
		t.Errorf("model = %v, want cfg-model", got.body["model"])
	}
	if got.body["max_tokens"] != float64(256) {
		t.Errorf("max_tokens = %v, want 256", got.body["max_tokens"])
	}
	if got.body["temperature"] != 0.2 {
		t.Errorf("temperature = %v, want 0.2", got.body["temperature"])
	}
	if _, ok := got.body["stream"]; ok {
		t.Errorf("non-streaming request must omit stream: %v", got.body["stream"])
	}
	if _, ok := got.body["stream_options"]; ok {
		t.Errorf("non-streaming request must omit stream_options: %v", got.body["stream_options"])
	}
	msgs, ok := got.body["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("messages = %#v, want 2 entries", got.body["messages"])
	}
	m0, _ := msgs[0].(map[string]any)
	m1, _ := msgs[1].(map[string]any)
	if m0["role"] != "system" || m0["content"] != "be brief" {
		t.Errorf("messages[0] = %#v", m0)
	}
	if m1["role"] != "user" || m1["content"] != "hi" {
		t.Errorf("messages[1] = %#v", m1)
	}
	if _, ok := m0["tool_calls"]; ok {
		t.Errorf("messages[0] should omit tool_calls: %#v", m0)
	}

	if resp.ID != "chatcmpl-1" || resp.Model != "cfg-model" {
		t.Errorf("response id/model = %q/%q", resp.ID, resp.Model)
	}
	if resp.Content != "hello" {
		t.Errorf("Content = %q, want hello", resp.Content)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
	if resp.ToolCalls != nil {
		t.Errorf("ToolCalls = %#v, want nil", resp.ToolCalls)
	}
	if resp.Usage == nil || *resp.Usage != (Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}) {
		t.Errorf("Usage = %+v, want {3 2 5}", resp.Usage)
	}
}

func TestNewOpenAIClient_BaseURLVariants(t *testing.T) {
	tests := []struct {
		name     string
		suffix   string
		wantPath string
	}{
		{name: "bare host", suffix: "", wantPath: "/chat/completions"},
		{name: "trailing slash", suffix: "/", wantPath: "/chat/completions"},
		{name: "v1 path", suffix: "/v1", wantPath: "/v1/chat/completions"},
		{name: "v1 trailing slash", suffix: "/v1/", wantPath: "/v1/chat/completions"},
		{name: "full endpoint", suffix: "/v1/chat/completions", wantPath: "/v1/chat/completions"},
		{name: "full endpoint trailing slash", suffix: "/v1/chat/completions/", wantPath: "/v1/chat/completions"},
		{name: "proxy prefix", suffix: "/proxy/openai/v1/", wantPath: "/proxy/openai/v1/chat/completions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			paths := make(chan string, 1)
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				paths <- r.URL.Path
				writeJSON(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			})
			client := newTestClient(t, srv.URL+tt.suffix, nil)
			if _, err := client.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}}); err != nil {
				t.Fatalf("Chat: %v", err)
			}
			if got := <-paths; got != tt.wantPath {
				t.Fatalf("request path = %q, want %q", got, tt.wantPath)
			}
		})
	}
}

func TestNewOpenAIClient_InvalidBaseURL(t *testing.T) {
	for _, raw := range []string{"", "   ", "://bad", "ftp://example.com/v1", "http:///v1", "localhost:8000/v1"} {
		client, err := NewOpenAIClient(OpenAIConfig{BaseURL: raw, Model: "m"})
		if err == nil || client != nil {
			t.Errorf("NewOpenAIClient(BaseURL=%q) = (%v, %v), want (nil, error)", raw, client, err)
		}
	}
}

func TestOpenAIChat_KeyAndModelSelection(t *testing.T) {
	tests := []struct {
		name      string
		cfgKey    string
		reqKey    string
		cfgModel  string
		reqModel  string
		wantAuth  string
		wantModel string
	}{
		{name: "config key and model", cfgKey: "sk-config", cfgModel: "cfg-model", wantAuth: "Bearer sk-config", wantModel: "cfg-model"},
		{name: "request key overrides config", cfgKey: "sk-config", reqKey: "sk-request", cfgModel: "cfg-model", wantAuth: "Bearer sk-request", wantModel: "cfg-model"},
		{name: "empty key omits authorization", cfgModel: "cfg-model", wantAuth: "", wantModel: "cfg-model"},
		{name: "request model overrides config", cfgKey: "sk-config", cfgModel: "cfg-model", reqModel: "req-model", wantAuth: "Bearer sk-config", wantModel: "req-model"},
		{name: "request model with empty config model", cfgKey: "sk-config", reqModel: "req-model", wantAuth: "Bearer sk-config", wantModel: "req-model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCh := make(chan capturedRequest, 1)
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				gotCh <- captureJSONRequest(t, r)
				writeJSON(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			})
			client, err := NewOpenAIClient(OpenAIConfig{BaseURL: srv.URL, APIKey: tt.cfgKey, Model: tt.cfgModel})
			if err != nil {
				t.Fatalf("NewOpenAIClient: %v", err)
			}
			if _, err := client.Chat(context.Background(), ChatRequest{
				Model:    tt.reqModel,
				APIKey:   tt.reqKey,
				Messages: []Message{{Role: RoleUser, Content: "hi"}},
			}); err != nil {
				t.Fatalf("Chat: %v", err)
			}
			got := <-gotCh
			if got.auth != tt.wantAuth {
				t.Errorf("Authorization = %q, want %q", got.auth, tt.wantAuth)
			}
			if got.body["model"] != tt.wantModel {
				t.Errorf("model = %v, want %q", got.body["model"], tt.wantModel)
			}
		})
	}
}

func TestOpenAIChat_ToolMessagesAndToolCalls(t *testing.T) {
	gotCh := make(chan capturedRequest, 1)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotCh <- captureJSONRequest(t, r)
		writeJSON(w, `{"id":"chatcmpl-2","model":"cfg-model","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`)
	})
	client := newTestClient(t, srv.URL, nil)
	resp, err := client.Chat(context.Background(), ChatRequest{
		Messages: []Message{
			{Role: RoleSystem, Content: "use tools"},
			{Role: RoleUser, Content: "weather?"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call_0", Type: "function", Function: FunctionCall{Name: "lookup", Arguments: `{"q":"paris"}`}}}},
			{Role: RoleTool, ToolCallID: "call_0", Content: "sunny"},
		},
		Tools: []Tool{{
			Type: "function",
			Function: FunctionDefinition{
				Name:        "get_weather",
				Description: "weather lookup",
				Parameters:  map[string]any{"type": "object"},
			},
		}},
		ToolChoice: "auto",
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}

	got := <-gotCh
	if got.body["tool_choice"] != "auto" {
		t.Errorf("tool_choice = %v, want auto", got.body["tool_choice"])
	}
	tools, ok := got.body["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %#v, want 1 entry", got.body["tools"])
	}
	tool, _ := tools[0].(map[string]any)
	fn, _ := tool["function"].(map[string]any)
	if tool["type"] != "function" || fn["name"] != "get_weather" || fn["description"] != "weather lookup" {
		t.Errorf("tools[0] = %#v", tool)
	}
	if params, _ := fn["parameters"].(map[string]any); params["type"] != "object" {
		t.Errorf("tools[0].function.parameters = %#v", fn["parameters"])
	}

	msgs, ok := got.body["messages"].([]any)
	if !ok || len(msgs) != 4 {
		t.Fatalf("messages = %#v, want 4 entries", got.body["messages"])
	}
	assistant, _ := msgs[2].(map[string]any)
	if assistant["role"] != "assistant" {
		t.Errorf("messages[2].role = %v", assistant["role"])
	}
	calls, ok := assistant["tool_calls"].([]any)
	if !ok || len(calls) != 1 {
		t.Fatalf("messages[2].tool_calls = %#v, want 1 entry", assistant["tool_calls"])
	}
	call, _ := calls[0].(map[string]any)
	callFn, _ := call["function"].(map[string]any)
	if call["id"] != "call_0" || call["type"] != "function" || callFn["name"] != "lookup" || callFn["arguments"] != `{"q":"paris"}` {
		t.Errorf("messages[2].tool_calls[0] = %#v", call)
	}
	toolMsg, _ := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_0" || toolMsg["content"] != "sunny" {
		t.Errorf("messages[3] = %#v", toolMsg)
	}

	if resp.Content != "" {
		t.Errorf("Content = %q, want empty for null content", resp.Content)
	}
	if resp.FinishReason != "tool_calls" {
		t.Errorf("FinishReason = %q, want tool_calls", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %#v, want 1 entry", resp.ToolCalls)
	}
	gotCall := resp.ToolCalls[0]
	if gotCall.ID != "call_1" || gotCall.Type != "function" || gotCall.Function.Name != "get_weather" || gotCall.Function.Arguments != `{"city":"Paris"}` {
		t.Errorf("ToolCalls[0] = %#v", gotCall)
	}
	if resp.Usage == nil || *resp.Usage != (Usage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18}) {
		t.Errorf("Usage = %+v, want {11 7 18}", resp.Usage)
	}
}

func TestOpenAIChat_HTTPError(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		wantMessage string
		wantInError string
	}{
		{
			name:        "json error object",
			status:      http.StatusBadRequest,
			contentType: "application/json",
			body:        `{"error":{"message":"model not found","type":"invalid_request_error","code":"model_not_found"}}`,
			wantMessage: "model not found",
			wantInError: "HTTP 400 Bad Request",
		},
		{
			name:        "plain text body",
			status:      http.StatusServiceUnavailable,
			contentType: "text/plain",
			body:        "upstream overloaded",
			wantMessage: "",
			wantInError: "upstream overloaded",
		},
		{
			name:        "json string error",
			status:      http.StatusTooManyRequests,
			contentType: "application/json",
			body:        `{"error":"rate limited"}`,
			wantMessage: "rate limited",
			wantInError: "HTTP 429",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			client := newTestClient(t, srv.URL, nil)
			resp, err := client.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
			if err == nil {
				t.Fatalf("Chat returned nil error for HTTP %d", tt.status)
			}
			if resp != nil {
				t.Errorf("Chat returned response %#v alongside error", resp)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error %T is not *APIError: %v", err, err)
			}
			if apiErr.StatusCode != tt.status {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tt.status)
			}
			if apiErr.Operation != "chat" {
				t.Errorf("Operation = %q, want chat", apiErr.Operation)
			}
			if apiErr.Message != tt.wantMessage {
				t.Errorf("Message = %q, want %q", apiErr.Message, tt.wantMessage)
			}
			if apiErr.Body != tt.body {
				t.Errorf("Body = %q, want %q", apiErr.Body, tt.body)
			}
			if !strings.Contains(err.Error(), tt.wantInError) {
				t.Errorf("Error() = %q, want it to contain %q", err.Error(), tt.wantInError)
			}
		})
	}
}

func TestOpenAIChat_Timeout(t *testing.T) {
	t.Run("config timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(10 * time.Second):
			}
		})
		// Registered after newTestServer so it runs before the server cleanup:
		// the handler must always be able to return, even if the server has not
		// observed the client disconnect yet.
		t.Cleanup(func() { close(release) })
		client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.Timeout = 40 * time.Millisecond })
		start := time.Now()
		_, err := client.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("Chat took %v, timeout did not abort the wait", elapsed)
		}
	})

	t.Run("request timeout overrides config", func(t *testing.T) {
		release := make(chan struct{})
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(10 * time.Second):
			}
		})
		t.Cleanup(func() { close(release) })
		client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.Timeout = 5 * time.Second })
		start := time.Now()
		_, err := client.Chat(context.Background(), ChatRequest{
			Timeout:  40 * time.Millisecond,
			Messages: []Message{{Role: RoleUser, Content: "hi"}},
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("Chat took %v, request timeout override was not honoured", elapsed)
		}
	})

	t.Run("negative request timeout disables config timeout", func(t *testing.T) {
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(80 * time.Millisecond)
			writeJSON(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"late"},"finish_reason":"stop"}]}`)
		})
		client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.Timeout = 20 * time.Millisecond })
		resp, err := client.Chat(context.Background(), ChatRequest{
			Timeout:  -1,
			Messages: []Message{{Role: RoleUser, Content: "hi"}},
		})
		if err != nil {
			t.Fatalf("Chat with timeout disabled: %v", err)
		}
		if resp.Content != "late" {
			t.Errorf("Content = %q, want late", resp.Content)
		}
	})
}

func TestOpenAIChat_ContextCancel(t *testing.T) {
	t.Run("cancel while waiting for headers", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-r.Context().Done():
			case <-release:
			case <-time.After(10 * time.Second):
			}
		})
		// The handler holds the connection without writing a response. Release
		// it explicitly before the server tears down so cleanup cannot depend on
		// the server observing the client-side cancellation.
		t.Cleanup(func() { close(release) })
		client := newTestClient(t, srv.URL, func(c *OpenAIConfig) { c.Timeout = 5 * time.Second })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := client.Chat(ctx, ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
			result <- err
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("server never received the request")
		}
		cancel()
		select {
		case err := <-result:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want context.Canceled", err)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error = %v, should not be a deadline error", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Chat did not return after context cancellation")
		}
	})

	t.Run("pre-canceled context", func(t *testing.T) {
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
		_, err := client.Chat(ctx, ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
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

func TestOpenAIChat_InvalidResponses(t *testing.T) {
	tests := []struct {
		name           string
		body           string
		wantErr        string
		wantAPIError   bool
		wantAPIMessage string
	}{
		{name: "invalid json", body: `not-json`, wantErr: "decode response"},
		{name: "no choices", body: `{"id":"x","choices":[]}`, wantErr: "contains no choices"},
		{
			name:           "in-band error envelope",
			body:           `{"error":{"message":"quota exceeded","type":"insufficient_quota"}}`,
			wantErr:        "quota exceeded",
			wantAPIError:   true,
			wantAPIMessage: "quota exceeded",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, tt.body)
			})
			client := newTestClient(t, srv.URL, nil)
			resp, err := client.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: RoleUser, Content: "hi"}}})
			if err == nil {
				t.Fatalf("Chat returned nil error for %s", tt.body)
			}
			if resp != nil {
				t.Errorf("Chat returned response %#v alongside error", resp)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), tt.wantErr)
			}
			if tt.wantAPIError {
				var apiErr *APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("error %T is not *APIError: %v", err, err)
				}
				if apiErr.StatusCode != 0 {
					t.Errorf("StatusCode = %d, want 0 for an in-band error", apiErr.StatusCode)
				}
				if apiErr.Operation != "chat" {
					t.Errorf("Operation = %q, want chat", apiErr.Operation)
				}
				if apiErr.Message != tt.wantAPIMessage {
					t.Errorf("Message = %q, want %q", apiErr.Message, tt.wantAPIMessage)
				}
			}
		})
	}
}

func TestOpenAIChat_Validation(t *testing.T) {
	negative := -0.5
	tests := []struct {
		name      string
		cfgModel  string
		req       ChatRequest
		wantError string
	}{
		{
			name:      "no messages",
			cfgModel:  "cfg-model",
			req:       ChatRequest{},
			wantError: "at least one message",
		},
		{
			name:      "empty role",
			cfgModel:  "cfg-model",
			req:       ChatRequest{Messages: []Message{{Content: "hi"}}},
			wantError: "role is required",
		},
		{
			name:      "no model",
			cfgModel:  "",
			req:       ChatRequest{Model: "   ", Messages: []Message{{Role: RoleUser, Content: "hi"}}},
			wantError: "model is required",
		},
		{
			name:      "negative max tokens",
			cfgModel:  "cfg-model",
			req:       ChatRequest{MaxTokens: -1, Messages: []Message{{Role: RoleUser, Content: "hi"}}},
			wantError: "max_tokens",
		},
		{
			name:      "negative temperature",
			cfgModel:  "cfg-model",
			req:       ChatRequest{Temperature: &negative, Messages: []Message{{Role: RoleUser, Content: "hi"}}},
			wantError: "temperature",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hit := make(chan struct{}, 1)
			srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				select {
				case hit <- struct{}{}:
				default:
				}
				writeJSON(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
			})
			client, err := NewOpenAIClient(OpenAIConfig{BaseURL: srv.URL, Model: tt.cfgModel})
			if err != nil {
				t.Fatalf("NewOpenAIClient: %v", err)
			}
			resp, err := client.Chat(context.Background(), tt.req)
			if err == nil || resp != nil {
				t.Fatalf("Chat = (%v, %v), want (nil, error)", resp, err)
			}
			if !strings.Contains(err.Error(), tt.wantError) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), tt.wantError)
			}
			select {
			case <-hit:
				t.Error("client sent an HTTP request for an invalid request")
			default:
			}
		})
	}
}

func TestOpenAIChat_OptionalReasoningParamsAndFallback(t *testing.T) {
	calls := 0
	var bodies []string
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unknown field reasoning_effort"}}`))
			return
		}
		writeJSON(w, `{"choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}]}`)
	})
	client := newTestClient(t, srv.URL, nil)
	resp, err := client.Chat(context.Background(), ChatRequest{
		Messages:        []Message{{Role: RoleUser, Content: "plan"}},
		ResponseFormat:  JSONObjectResponseFormat(),
		ReasoningEffort: "medium",
		Thinking:        &ThinkingConfig{Type: "enabled"},
	})
	if err != nil {
		t.Fatalf("expected fallback to succeed, got %v", err)
	}
	if resp.Content != `{"ok":true}` {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls (initial + fallback), got %d", calls)
	}
	for _, want := range []string{`"response_format":{"type":"json_object"}`, `"reasoning_effort":"medium"`, `"thinking":{"type":"enabled"}`} {
		if !strings.Contains(bodies[0], want) {
			t.Fatalf("first request missing %s: %s", want, bodies[0])
		}
	}
	for _, unwanted := range []string{`"response_format"`, `"reasoning_effort"`, `"thinking"`} {
		if strings.Contains(bodies[1], unwanted) {
			t.Fatalf("fallback request should omit %s: %s", unwanted, bodies[1])
		}
	}
}
