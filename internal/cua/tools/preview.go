package tools

import (
	"encoding/json"
	"fmt"
	"strings"
)

func previewElementAction(raw json.RawMessage) string {
	var in struct {
		HWND      uint64 `json:"hwnd"`
		ElementID string `json:"element_id"`
		Action    string `json:"action"`
		Value     string `json:"value"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "执行 UIA 控件操作"
	}
	if in.Action == "set_value" {
		return fmt.Sprintf("对窗口 0x%x 的控件 %s 写入文本（%d 字符，内容已脱敏）", in.HWND, in.ElementID, len([]rune(in.Value)))
	}
	return fmt.Sprintf("对窗口 0x%x 的控件 %s 执行 UIA %s", in.HWND, in.ElementID, in.Action)
}

func previewClick(raw json.RawMessage) string {
	var in struct {
		HWND       uint64  `json:"hwnd"`
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		Normalized bool    `json:"normalized"`
		Button     string  `json:"button"`
		Background bool    `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "在桌面窗口执行鼠标点击"
	}
	btn := in.Button
	if btn == "" {
		btn = "left"
	}
	mode := "前台"
	if in.Background {
		mode = "后台"
	}
	if in.Normalized {
		return fmt.Sprintf("在窗口 0x%x 归一化坐标 (%.3f, %.3f) 执行%s %s 点击", in.HWND, in.X, in.Y, mode, btn)
	}
	return fmt.Sprintf("在窗口 0x%x 像素坐标 (%.0f, %.0f) 执行%s %s 点击", in.HWND, in.X, in.Y, mode, btn)
}

func previewTypeText(raw json.RawMessage) string {
	var in struct {
		HWND       uint64 `json:"hwnd"`
		Text       string `json:"text"`
		Background bool   `json:"background"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "向桌面窗口输入文本（内容已脱敏）"
	}
	mode := "前台"
	if in.Background {
		mode = "后台"
	}
	return fmt.Sprintf("向窗口 0x%x 执行%s文本输入（%d 字符，内容已脱敏）", in.HWND, mode, len([]rune(in.Text)))
}

func previewKeyCombo(raw json.RawMessage) string {
	var in struct {
		HWND uint64   `json:"hwnd"`
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "向桌面窗口发送快捷键"
	}
	return fmt.Sprintf("向窗口 0x%x 发送快捷键：%s", in.HWND, strings.Join(in.Keys, "+"))
}

func previewScroll(raw json.RawMessage) string {
	var in struct {
		HWND   uint64 `json:"hwnd"`
		DeltaY int    `json:"delta_y"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "在桌面窗口执行滚动"
	}
	return fmt.Sprintf("在窗口 0x%x 执行滚轮滚动（deltaY=%d）", in.HWND, in.DeltaY)
}

func previewActivateWindow(raw json.RawMessage) string {
	var in struct {
		HWND uint64 `json:"hwnd"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return "激活桌面窗口至前台"
	}
	return fmt.Sprintf("将窗口 0x%x 激活至前台", in.HWND)
}
