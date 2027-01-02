package browsertools

import (
	"encoding/json"
	"fmt"
)

func previewAttach(raw json.RawMessage) string {
	var in struct {
		Endpoint     string `json:"endpoint"`
		TargetID     string `json:"target_id"`
		DailyProfile bool   `json:"daily_profile"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "附着浏览器/Electron/Node 调试端点"
	}
	suffix := ""
	if in.DailyProfile {
		suffix = "（复用日常 Profile）"
	}
	return fmt.Sprintf("附着调试端点 %s（目标 %s）%s", in.Endpoint, in.TargetID, suffix)
}

func previewLaunch(raw json.RawMessage) string {
	var in struct {
		Browser         string `json:"browser"`
		UseDailyProfile bool   `json:"use_daily_profile"`
		URL             string `json:"url"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "启动本地浏览器"
	}
	mode := "隔离 Profile"
	if in.UseDailyProfile {
		mode = "日常 Profile"
	}
	return fmt.Sprintf("启动浏览器 %s（%s）打开 %s", in.Browser, mode, in.URL)
}

func previewNavigate(raw json.RawMessage) string {
	var in struct {
		SessionID string `json:"session_id"`
		URL       string `json:"url"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "导航浏览器页面"
	}
	return fmt.Sprintf("在会话 %s 中导航至 %s", in.SessionID, in.URL)
}

func previewClick(raw json.RawMessage) string {
	var in struct {
		SessionID string `json:"session_id"`
		Ref       string `json:"ref"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "点击网页元素"
	}
	return fmt.Sprintf("在会话 %s 中点击元素 %s", in.SessionID, in.Ref)
}

func previewTypeText(raw json.RawMessage) string {
	var in struct {
		SessionID string `json:"session_id"`
		Ref       string `json:"ref"`
		Text      string `json:"text"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "向网页元素输入文本（内容已脱敏）"
	}
	return fmt.Sprintf("在会话 %s 向元素 %s 输入文本（%d 字符，内容已脱敏）", in.SessionID, in.Ref, len([]rune(in.Text)))
}

func previewScroll(raw json.RawMessage) string {
	var in struct {
		SessionID string `json:"session_id"`
		DeltaY    int    `json:"delta_y"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "滚动网页"
	}
	return fmt.Sprintf("在会话 %s 滚动页面（deltaY=%d）", in.SessionID, in.DeltaY)
}

func previewKeyPress(raw json.RawMessage) string {
	var in struct {
		SessionID string `json:"session_id"`
		Key       string `json:"key"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "发送网页按键"
	}
	return fmt.Sprintf("在会话 %s 发送按键 %s", in.SessionID, in.Key)
}

func previewEvaluate(raw json.RawMessage) string {
	var in struct {
		SessionID  string `json:"session_id"`
		Expression string `json:"expression"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return "执行 JS / Node 表达式（需审批，内容已脱敏）"
	}
	return fmt.Sprintf("在会话 %s 执行 JS / Node 表达式（%d 字符，需显式审批，内容已脱敏）", in.SessionID, len([]rune(in.Expression)))
}
