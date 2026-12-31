package external

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// parsedOutput is the agent-agnostic result of decoding CLI stdout.
type parsedOutput struct {
	events          []map[string]any
	format          string // "jsonl" when at least one typed event was parsed, else "text"
	output          string
	sessionID       string
	eventError      string // last error event, used when the CLI exits non-zero
	fatalError      string // turn.failed/session.failed style event
	unparsed        int
	totalEvents     int
	eventsTruncated bool
}

var (
	deltaEventTypes = map[string]bool{
		"agent_message_delta":        true,
		"message.delta":              true,
		"content_block_delta":        true,
		"response.output_text.delta": true,
		"assistant/message.delta":    true,
		"item.delta":                 true,
		"item.agent_message.delta":   true,
		"item/agent_message_delta":   true,
	}
	finalMessageEventTypes = map[string]bool{
		"agent_message":     true,
		"assistant_message": true,
		"final_message":     true,
		"final_response":    true,
		"assistant/message": true,
		"result":            true,
		"final":             true,
	}
	fatalEventTypes = map[string]bool{
		"turn.failed":    true,
		"session.failed": true,
		"task.failed":    true,
		"run.failed":     true,
		"agent.failed":   true,
		"error.fatal":    true,
	}
)

// parseOutput decodes stdout. When preferJSON is true it tries JSONL first
// (one JSON object per line, lines without a usable event are ignored) and
// falls back to plain text when no typed event is found. It never fails on
// malformed lines.
func parseOutput(stdout string, preferJSON bool, maxEvents int) parsedOutput {
	stdout = strings.ToValidUTF8(stdout, "")
	out := parsedOutput{events: []map[string]any{}, format: "text"}
	if !preferJSON {
		out.output = trimTrailingNewlines(stdout)
		return out
	}
	acc := newEventAccumulator()
	for _, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil || obj == nil || !looksLikeEvent(obj) {
			out.unparsed++
			continue
		}
		out.totalEvents++
		if len(out.events) < maxEvents {
			out.events = append(out.events, obj)
		}
		acc.feed(obj)
	}
	if out.totalEvents == 0 {
		// Plain-text CLI output (including arbitrary text that happens to
		// contain non-event JSON) is returned verbatim.
		out.unparsed = 0
		out.output = trimTrailingNewlines(stdout)
		return out
	}
	out.format = "jsonl"
	out.eventsTruncated = out.totalEvents > maxEvents
	out.sessionID = acc.sessionID
	out.eventError = acc.lastError
	out.fatalError = acc.fatalError
	text := acc.lastMessage
	if text == "" && acc.deltas.Len() > 0 {
		text = acc.deltas.String()
	}
	out.output = trimTrailingNewlines(text)
	return out
}

func trimTrailingNewlines(s string) string {
	return strings.TrimRight(s, "\r\n")
}

func looksLikeEvent(obj map[string]any) bool {
	if _, ok := obj["type"].(string); ok {
		return true
	}
	if _, ok := obj["method"].(string); ok {
		return true
	}
	for _, key := range []string{"thread_id", "session_id", "sessionId", "threadId", "conversation_id"} {
		if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

type eventAccumulator struct {
	sessionID   string
	lastMessage string
	deltas      strings.Builder
	lastError   string
	fatalError  string
}

func newEventAccumulator() *eventAccumulator { return &eventAccumulator{} }

func (a *eventAccumulator) feed(ev map[string]any) {
	if a.sessionID == "" {
		a.sessionID = sessionIDFromEvent(ev)
	}
	typ := strings.ToLower(strings.TrimSpace(stringValue(ev["type"])))
	if typ == "" {
		return
	}
	switch {
	case typ == "item.completed" || typ == "item.updated" || typ == "item.done" || typ == "item/started":
		item, _ := ev["item"].(map[string]any)
		if item != nil {
			it := strings.ToLower(strings.TrimSpace(stringValue(item["type"])))
			switch it {
			case "agent_message", "assistant_message", "assistant", "final_message":
				if text := valueText(item, 0); text != "" {
					a.lastMessage = text
				}
			case "error", "agent_error":
				if msg := eventError(item); msg != "" {
					a.lastError = msg
				}
			}
		}
	case finalMessageEventTypes[typ]:
		if text := valueText(ev, 0); text != "" {
			a.lastMessage = text
		}
	case deltaEventTypes[typ]:
		if delta := deltaText(ev); delta != "" {
			a.deltas.WriteString(delta)
		}
	case typ == "error":
		if msg := eventError(ev); msg != "" {
			a.lastError = msg
		}
	case fatalEventTypes[typ]:
		if msg := eventError(ev); msg != "" {
			a.lastError = msg
			a.fatalError = msg
		}
	}
	if s, ok := ev["final_message"].(string); ok && s != "" && typ != "item.completed" {
		a.lastMessage = s
	}
}

func deltaText(ev map[string]any) string {
	for _, key := range []string{"delta", "text", "content"} {
		if v, ok := ev[key]; ok {
			if s := valueText(v, 0); s != "" {
				return s
			}
		}
	}
	return ""
}

func eventError(ev map[string]any) string {
	for _, key := range []string{"error", "message", "detail", "reason", "error_message"} {
		v, ok := ev[key]
		if !ok {
			continue
		}
		if s := strings.TrimSpace(valueText(v, 0)); s != "" {
			return s
		}
	}
	return ""
}

// sessionIDFromEvent extracts an external session/thread id from the event
// shapes emitted by Codex CLI (thread.started) and common JSONL variants.
func sessionIDFromEvent(ev map[string]any) string {
	for _, key := range []string{"thread_id", "session_id", "sessionId", "threadId", "conversation_id"} {
		if s := stringValue(ev[key]); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	for _, key := range []string{"thread", "session"} {
		if m, ok := ev[key].(map[string]any); ok {
			if s := stringValue(m["id"]); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	if params, ok := ev["params"].(map[string]any); ok {
		for _, key := range []string{"thread_id", "session_id", "sessionId", "threadId"} {
			if s := stringValue(params[key]); strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		for _, key := range []string{"thread", "session"} {
			if m, ok := params[key].(map[string]any); ok {
				if s := stringValue(m["id"]); strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	typ := strings.ToLower(stringValue(ev["type"]) + " " + stringValue(ev["method"]))
	if strings.Contains(typ, "thread") || strings.Contains(typ, "session") {
		if s := stringValue(ev["id"]); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// valueText extracts human text from strings, content-block arrays and
// message-like objects. Depth is bounded to stay safe on arbitrary JSON.
func valueText(v any, depth int) string {
	if depth > 5 {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case []any:
		var b strings.Builder
		for _, item := range val {
			b.WriteString(valueText(item, depth+1))
		}
		return b.String()
	case map[string]any:
		for _, key := range []string{"text", "content", "message", "result", "output_text", "data", "response", "item"} {
			inner, ok := val[key]
			if !ok {
				continue
			}
			if s := valueText(inner, depth+1); s != "" {
				return s
			}
		}
	}
	return ""
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// truncateUTF8 cuts s to at most maxBytes without splitting a UTF-8 rune.
func truncateUTF8(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
