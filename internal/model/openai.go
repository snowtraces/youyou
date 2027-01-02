package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultTimeout bounds a Chat call or an entire Stream unless the config
	// or the request overrides it.
	DefaultTimeout = 120 * time.Second

	chatCompletionsPath = "/chat/completions"

	maxResponseBytes         = 32 << 20
	maxErrorBodyBytes        = 64 << 10
	maxStreamLineBytes       = 4 << 20
	terminalChunkSendTimeout = time.Second
)

// OpenAIConfig configures an OpenAIClient against a local or cloud
// OpenAI-compatible endpoint. APIKey is optional: when empty no Authorization
// header is sent, which is the common setup for local model servers. The
// config is kept in memory only and is never persisted by this package.
type OpenAIConfig struct {
	// BaseURL is the OpenAI-compatible base URL, for example
	// "http://127.0.0.1:8000/v1" or "https://api.example.com/v1/". A trailing
	// slash, a path prefix and a full ".../chat/completions" endpoint are all
	// accepted.
	BaseURL string
	// APIKey is sent as "Authorization: Bearer <key>" when non-empty.
	APIKey string
	// Model is used when ChatRequest.Model is empty.
	Model string
	// Timeout is the default per-call timeout. Zero means DefaultTimeout and a
	// negative value disables the client-side timeout. For Stream it bounds the
	// entire stream, not just the initial response.
	Timeout time.Duration
	// HTTPClient replaces the default HTTP client, for example to configure a
	// proxy. Its own Timeout, if set, still applies.
	HTTPClient *http.Client
	// OmitStreamUsage stops Stream from sending
	// stream_options.include_usage=true, for servers that reject that field.
	// Usage already included by the server is parsed either way.
	OmitStreamUsage bool
}

// OpenAIClient calls an OpenAI-compatible /chat/completions endpoint. It
// implements Provider and is safe for concurrent use after construction.
type OpenAIClient struct {
	endpoint        string
	apiKey          string
	model           string
	timeout         time.Duration
	httpClient      *http.Client
	omitStreamUsage bool
}

var _ Provider = (*OpenAIClient)(nil)

// NewOpenAIClient validates cfg and builds a client. A zero Timeout becomes
// DefaultTimeout; a negative Timeout disables the client-side timeout.
func NewOpenAIClient(cfg OpenAIConfig) (*OpenAIClient, error) {
	endpoint, err := buildChatCompletionsURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	} else if timeout < 0 {
		timeout = 0
	}
	return &OpenAIClient{
		endpoint:        endpoint,
		apiKey:          cfg.APIKey,
		model:           cfg.Model,
		timeout:         timeout,
		httpClient:      client,
		omitStreamUsage: cfg.OmitStreamUsage,
	}, nil
}

// buildChatCompletionsURL appends /chat/completions to an OpenAI-compatible
// base URL, tolerating trailing slashes, path prefixes and an already complete
// endpoint.
func buildChatCompletionsURL(baseURL string) (string, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return "", errors.New("model: base URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("model: invalid base URL %q: %w", raw, err)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("model: base URL %q must use http or https", raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("model: base URL %q has no host", raw)
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, chatCompletionsPath) {
		path += chatCompletionsPath
	}
	u.Path = path
	u.RawPath = ""
	return u.String(), nil
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatCompletionRequest struct {
	Model           string          `json:"model"`
	Messages        []Message       `json:"messages"`
	Temperature     *float64        `json:"temperature,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	ResponseFormat  *ResponseFormat `json:"response_format,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	Thinking        *ThinkingConfig `json:"thinking,omitempty"`
	Stream          bool            `json:"stream,omitempty"`
	StreamOptions   *streamOptions  `json:"stream_options,omitempty"`
	Tools           []Tool          `json:"tools,omitempty"`
	ToolChoice      any             `json:"tool_choice,omitempty"`
}

// prepareRequest validates req and encodes the JSON request body. It returns
// the effective timeout for this call (zero means no client-side timeout).
func (c *OpenAIClient) prepareRequest(req ChatRequest, stream bool) ([]byte, time.Duration, error) {
	if len(req.Messages) == 0 {
		return nil, 0, errors.New("model: at least one message is required")
	}
	for i, msg := range req.Messages {
		if strings.TrimSpace(string(msg.Role)) == "" {
			return nil, 0, fmt.Errorf("model: message %d: role is required", i)
		}
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.model
	}
	if model == "" {
		return nil, 0, errors.New("model: model is required (set ChatRequest.Model or OpenAIConfig.Model)")
	}
	if req.MaxTokens < 0 {
		return nil, 0, errors.New("model: max_tokens must not be negative")
	}
	if req.Temperature != nil && *req.Temperature < 0 {
		return nil, 0, errors.New("model: temperature must not be negative")
	}
	payload := chatCompletionRequest{
		Model:           model,
		Messages:        req.Messages,
		Temperature:     req.Temperature,
		MaxTokens:       req.MaxTokens,
		ResponseFormat:  req.ResponseFormat,
		ReasoningEffort: strings.TrimSpace(req.ReasoningEffort),
		Thinking:        req.Thinking,
		Tools:           req.Tools,
		ToolChoice:      req.ToolChoice,
	}
	if stream {
		payload.Stream = true
		if !c.omitStreamUsage {
			payload.StreamOptions = &streamOptions{IncludeUsage: true}
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, fmt.Errorf("model: encode request: %w", err)
	}
	return raw, c.timeoutFor(req.Timeout), nil
}

func (c *OpenAIClient) timeoutFor(requestTimeout time.Duration) time.Duration {
	if requestTimeout < 0 {
		return 0
	}
	if requestTimeout > 0 {
		return requestTimeout
	}
	return c.timeout
}

// open sends the request and maps transport and non-2xx failures to errors. On
// success the caller owns resp.Body and must call cancel.
func (c *OpenAIClient) open(ctx context.Context, req ChatRequest, stream bool) (*http.Response, context.Context, context.CancelFunc, error) {
	body, timeout, err := c.prepareRequest(req, stream)
	if err != nil {
		return nil, nil, nil, err
	}
	op := "chat"
	if stream {
		op = "stream"
	}
	reqCtx := ctx
	cancel := context.CancelFunc(func() {})
	if timeout > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, nil, nil, fmt.Errorf("model: openai-compatible %s: build request: %w", op, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}
	apiKey := req.APIKey
	if apiKey == "" {
		apiKey = c.apiKey
	}
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		cancel()
		return nil, nil, nil, wrapOperationError(op, err, reqCtx)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := readHTTPError(resp, op)
		resp.Body.Close()
		cancel()
		if hasImageParts(req.Messages) && isVisionUnsupportedError(apiErr) {
			return nil, nil, nil, fmt.Errorf("%w: %w", ErrVisionUnsupported, apiErr)
		}
		return nil, nil, nil, apiErr
	}
	return resp, reqCtx, cancel, nil
}

func readHTTPError(resp *http.Response, op string) *APIError {
	// Error bodies are diagnostic data: keep a bounded prefix and never let a
	// huge or misbehaving error response exhaust memory.
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	return &APIError{
		Operation:  op,
		StatusCode: resp.StatusCode,
		Status:     resp.Status,
		Message:    extractErrorMessage(raw),
		Body:       strings.TrimSpace(string(raw)),
	}
}

// wrapOperationError wraps an error with the operation name. Context errors
// are unwrapped to ctx.Err() so errors.Is(err, context.Canceled) and
// errors.Is(err, context.DeadlineExceeded) hold for both parent cancellation
// and per-request timeouts.
func wrapOperationError(op string, err error, ctx context.Context) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("model: openai-compatible %s: %w", op, ctxErr)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("model: openai-compatible %s: %w: %v", op, context.DeadlineExceeded, err)
	}
	return fmt.Errorf("model: openai-compatible %s: %w", op, err)
}

// Chat implements Provider. It performs one non-streaming completion. The
// first choice is returned; tool calls and usage are decoded when present.
func (c *OpenAIClient) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resp, reqCtx, cancel, err := c.open(ctx, req, false)
	if err != nil && hasOptionalReasoningParams(req) && isUnsupportedOptionalParamError(err) {
		// Gracefully fall back for OpenAI-compatible servers that reject
		// response_format / reasoning_effort / thinking fields.
		fallback := req
		fallback.ResponseFormat = nil
		fallback.ReasoningEffort = ""
		fallback.Thinking = nil
		resp, reqCtx, cancel, err = c.open(ctx, fallback, false)
	}
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer resp.Body.Close()

	raw, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, wrapOperationError("chat", err, reqCtx)
	}
	var wire chatCompletionResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("model: openai-compatible chat: decode response: %w (body: %s)", err, truncateText(strings.TrimSpace(string(raw)), 512))
	}
	if !isJSONNull(wire.Error) {
		return nil, inBandError("chat", raw, wire.Error)
	}
	if len(wire.Choices) == 0 {
		return nil, errors.New("model: openai-compatible chat: response contains no choices")
	}
	choice := wire.Choices[0]
	return &ChatResponse{
		ID:           wire.ID,
		Model:        wire.Model,
		Content:      choice.Message.Content,
		FinishReason: choice.FinishReason,
		ToolCalls:    choice.Message.ToolCalls,
		Usage:        wire.Usage,
	}, nil
}

// Stream implements Provider. It starts a streaming completion and returns a
// channel of incremental chunks. Connection, HTTP status and request
// validation errors are returned synchronously. Errors after the stream has
// started are delivered as a final chunk with Error set, then the channel is
// closed. A context cancellation or timeout produces a terminal chunk whose
// Error wraps context.Canceled or context.DeadlineExceeded respectively.
//
// The standard SSE format ("data: {...}" events terminated by a blank line
// and "data: [DONE]") is supported, including multi-line data events,
// comments, CRLF line endings and events split across network reads. As a
// compatibility fallback, a 200 response whose Content-Type is
// application/json is decoded as a regular completion and re-emitted as
// chunks.
func (c *OpenAIClient) Stream(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	resp, reqCtx, cancel, err := c.open(ctx, req, true)
	if err != nil {
		return nil, err
	}
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType == "application/json" {
		return c.streamJSONResponse(resp, reqCtx, cancel)
	}
	out := make(chan ChatChunk, 16)
	go c.consumeStream(reqCtx, cancel, resp, out)
	return out, nil
}

// streamJSONResponse handles a server that answered a streaming request with
// a plain JSON completion (or error envelope) instead of an SSE stream.
func (c *OpenAIClient) streamJSONResponse(resp *http.Response, ctx context.Context, cancel context.CancelFunc) (<-chan ChatChunk, error) {
	defer cancel()
	defer resp.Body.Close()
	raw, err := readAllLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, wrapOperationError("stream", err, ctx)
	}
	var wire chatCompletionResponse
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("model: openai-compatible stream: decode response: %w (body: %s)", err, truncateText(strings.TrimSpace(string(raw)), 512))
	}
	if !isJSONNull(wire.Error) {
		return nil, inBandError("stream", raw, wire.Error)
	}
	if len(wire.Choices) == 0 {
		return nil, errors.New("model: openai-compatible stream: response contains no choices")
	}
	choice := wire.Choices[0]
	out := make(chan ChatChunk, 3)
	if choice.Message.Content != "" {
		out <- ChatChunk{ID: wire.ID, Model: wire.Model, Delta: choice.Message.Content}
	}
	if len(choice.Message.ToolCalls) > 0 {
		deltas := make([]ToolCallDelta, len(choice.Message.ToolCalls))
		for i, call := range choice.Message.ToolCalls {
			deltas[i] = ToolCallDelta{Index: i, ID: call.ID, Type: call.Type, Function: call.Function}
		}
		out <- ChatChunk{ID: wire.ID, Model: wire.Model, ToolCalls: deltas}
	}
	out <- ChatChunk{ID: wire.ID, Model: wire.Model, FinishReason: choice.FinishReason, Usage: wire.Usage}
	close(out)
	return out, nil
}

func (c *OpenAIClient) consumeStream(ctx context.Context, cancel context.CancelFunc, resp *http.Response, out chan<- ChatChunk) {
	defer close(out)
	defer cancel()
	defer resp.Body.Close()

	if runErr := c.runStream(ctx, resp.Body, out); runErr != nil {
		chunk := ChatChunk{Error: runErr}
		select {
		case out <- chunk:
			return
		default:
		}
		// The consumer may be busy with a previous chunk. Give it a bounded
		// window to receive the terminal error without risking a goroutine
		// that lives forever if the consumer walked away.
		timer := time.NewTimer(terminalChunkSendTimeout)
		defer timer.Stop()
		select {
		case out <- chunk:
		case <-timer.C:
		}
	}
}

// runStream reads SSE events from body and sends the decoded chunks to out.
// A non-nil return value is a terminal error for the caller to deliver.
func (c *OpenAIClient) runStream(ctx context.Context, body io.Reader, out chan<- ChatChunk) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStreamLineBytes)
	dataLines := make([]string, 0, 4)

	dispatch := func() (stop bool, err error) {
		if len(dataLines) == 0 {
			return false, nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		chunks, done, err := parseStreamPayload(payload)
		if err != nil {
			if ctx.Err() != nil {
				return true, fmt.Errorf("model: openai-compatible stream: %w", ctx.Err())
			}
			return true, err
		}
		if done {
			return true, nil
		}
		for _, chunk := range chunks {
			select {
			case out <- chunk:
			case <-ctx.Done():
				return true, fmt.Errorf("model: openai-compatible stream: %w", ctx.Err())
			}
		}
		return false, nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			// A blank line dispatches the accumulated event.
			stop, err := dispatch()
			if err != nil {
				return err
			}
			if stop {
				return nil
			}
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		if field != "data" {
			// Comments (": keep-alive"), event, id and retry fields are
			// intentionally ignored.
			continue
		}
		value = strings.TrimPrefix(value, " ")
		dataLines = append(dataLines, value)
	}
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("model: openai-compatible stream: %w", ctx.Err())
		}
		return fmt.Errorf("model: openai-compatible stream: read body: %w", err)
	}
	// Be lenient with servers that close the body without a trailing blank line
	// after the last event (including "[DONE]").
	if _, err := dispatch(); err != nil {
		return err
	}
	return nil
}

// parseStreamPayload decodes one SSE event payload. done reports that
// "[DONE]" was received.
func parseStreamPayload(payload string) (chunks []ChatChunk, done bool, err error) {
	trimmed := strings.TrimSpace(payload)
	if trimmed == "" {
		return nil, false, nil
	}
	if trimmed == "[DONE]" {
		return nil, true, nil
	}
	var env streamEnvelope
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return nil, false, fmt.Errorf("model: openai-compatible stream: decode chunk: %w", err)
	}
	if !isJSONNull(env.Error) {
		return nil, false, inBandError("stream", []byte(payload), env.Error)
	}
	chunk := ChatChunk{ID: env.ID, Model: env.Model, Usage: env.Usage}
	if len(env.Choices) > 0 {
		choice := env.Choices[0]
		chunk.Delta = choice.Delta.Content
		chunk.ToolCalls = choice.Delta.ToolCalls
		chunk.FinishReason = choice.FinishReason
	}
	if chunk.Delta == "" && len(chunk.ToolCalls) == 0 && chunk.FinishReason == "" && chunk.Usage == nil {
		// Role-only chunks and other metadata-only deltas are not useful to the
		// gateway's consumers.
		return nil, false, nil
	}
	return []ChatChunk{chunk}, false, nil
}

type chatCompletionResponse struct {
	ID      string                 `json:"id"`
	Model   string                 `json:"model"`
	Choices []chatCompletionChoice `json:"choices"`
	Usage   *Usage                 `json:"usage"`
	Error   json.RawMessage        `json:"error"`
}

type chatCompletionChoice struct {
	Index        int                   `json:"index"`
	Message      chatCompletionMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type chatCompletionMessage struct {
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls"`
}

type streamEnvelope struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Choices []streamChoice  `json:"choices"`
	Usage   *Usage          `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

type streamChoice struct {
	Index        int         `json:"index"`
	Delta        streamDelta `json:"delta"`
	FinishReason string      `json:"finish_reason"`
}

type streamDelta struct {
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	ToolCalls []ToolCallDelta `json:"tool_calls"`
}

func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("response body exceeds %d bytes", limit)
	}
	return raw, nil
}

func hasOptionalReasoningParams(req ChatRequest) bool {
	return req.ResponseFormat != nil || strings.TrimSpace(req.ReasoningEffort) != "" || req.Thinking != nil
}

func isUnsupportedOptionalParamError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.StatusCode != http.StatusBadRequest && apiErr.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	detail := strings.ToLower(apiErr.Message + " " + apiErr.Body)
	return strings.Contains(detail, "response_format") ||
		strings.Contains(detail, "reasoning_effort") ||
		strings.Contains(detail, "thinking")
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// extractErrorMessage pulls a human-readable message out of the common
// OpenAI-compatible error shapes: {"error":{"message":...}}, {"error":"..."}
// and {"message":"..."}. It returns "" when the body is not a recognized JSON
// error envelope.
func extractErrorMessage(raw []byte) string {
	var env struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ""
	}
	if !isJSONNull(env.Error) {
		if msg := extractErrorMessageField(env.Error); msg != "" {
			return msg
		}
	}
	return strings.TrimSpace(env.Message)
}

func extractErrorMessageField(field json.RawMessage) string {
	var obj struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(field, &obj); err == nil && strings.TrimSpace(obj.Message) != "" {
		return strings.TrimSpace(obj.Message)
	}
	var text string
	if err := json.Unmarshal(field, &text); err == nil {
		return strings.TrimSpace(text)
	}
	return ""
}

// inBandError builds an APIError for an error envelope delivered inside a
// successful HTTP response. StatusCode stays zero because there was no HTTP
// error status.
func inBandError(op string, raw []byte, errField json.RawMessage) *APIError {
	msg := extractErrorMessageField(errField)
	if msg == "" {
		msg = extractErrorMessage(raw)
	}
	return &APIError{
		Operation: op,
		Message:   msg,
		Body:      strings.TrimSpace(string(raw)),
	}
}
