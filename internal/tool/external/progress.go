package external

import (
	"encoding/json"
	"strings"
)

// summarizeExternalLine turns a single stdout line from Codex/DSH into a
// concise, safe progress update for the task inspector. It never fails on
// malformed JSON and skips noisy empty or delta-only lines.
func summarizeExternalLine(label, raw string) (message, detail string, ok bool) {
	line := strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if line == "" {
		return "", "", false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(line), &obj); err == nil && obj != nil && looksLikeEvent(obj) {
		return summarizeEventObject(label, obj)
	}
	// Plain-text fallback: keep it brief so task logs stay readable.
	detail, _ = truncateUTF8(line, 240)
	return label + " 输出进展", detail, true
}

func summarizeEventObject(label string, ev map[string]any) (message, detail string, ok bool) {
	typ := strings.ToLower(strings.TrimSpace(stringValue(ev["type"])))
	if typ == "" {
		typ = strings.ToLower(strings.TrimSpace(stringValue(ev["method"])))
	}
	// Skip high-frequency token deltas so the task event timeline is not flooded.
	if deltaEventTypes[typ] {
		return "", "", false
	}
	switch {
	case typ == "thread.started" || typ == "session.started":
		return label + " 已建立会话", sessionIDFromEvent(ev), true
	case typ == "turn.started":
		return label + " 开始处理任务", "", true
	case typ == "turn.completed" || typ == "session.completed":
		return label + " 已完成本轮处理", "", true
	case fatalEventTypes[typ] || typ == "error":
		msg, _ := truncateUTF8(strings.TrimSpace(eventError(ev)), 240)
		return label + " 执行出错", msg, true
	case typ == "item.started" || typ == "item.completed" || typ == "item.updated" || typ == "item/started" || typ == "item.done":
		item, _ := ev["item"].(map[string]any)
		if item == nil {
			return "", "", false
		}
		itemType := strings.ToLower(strings.TrimSpace(stringValue(item["type"])))
		done := typ == "item.completed" || typ == "item.done"
		switch itemType {
		case "command_execution":
			cmd, _ := truncateUTF8(strings.TrimSpace(stringValue(item["command"])), 200)
			if done {
				return label + " 命令执行完成", cmd, true
			}
			return label + " 正在执行命令", cmd, true
		case "reasoning", "thinking":
			return label + " 正在分析", "", true
		case "agent_message", "assistant_message", "assistant", "final_message":
			if done {
				return label + " 已生成回复内容", "", true
			}
			return "", "", false
		case "file_change":
			if done {
				return label + " 文件变更已完成", "", true
			}
			return label + " 正在变更文件", "", true
		case "mcp_tool_call":
			toolName := strings.TrimSpace(stringValue(item["tool"]))
			if toolName == "" {
				toolName = strings.TrimSpace(stringValue(item["name"]))
			}
			if done {
				return label + " 工具调用完成", toolName, true
			}
			return label + " 正在调用工具", toolName, true
		case "error", "agent_error":
			msg, _ := truncateUTF8(strings.TrimSpace(eventError(item)), 240)
			return label + " 报告错误", msg, true
		default:
			return "", "", false
		}
	case finalMessageEventTypes[typ]:
		return label + " 已返回最终结果", "", true
	default:
		return "", "", false
	}
}
