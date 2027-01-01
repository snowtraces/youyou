package main

import (
	"strings"
	"testing"
)

func TestFormatNotificationBody(t *testing.T) {
	raw := "### 结果摘要\n\n已完成，信息图文件在 `C:\\Users\\cheng\\demo.html`。\n\n- **核心结论**：全国流感比例上升至 8.5%\n* 同比去年有所增长"
	got := formatNotificationBody(raw, 120)
	if strings.Contains(got, "`") || strings.Contains(got, "**") || strings.Contains(got, "###") || strings.Contains(got, "\n") {
		t.Fatalf("unexpected raw markdown/newline in formatted body: %q", got)
	}
	if !strings.Contains(got, "全国流感比例上升至 8.5%") {
		t.Fatalf("formatted body missing key content: %q", got)
	}
}

func TestFormatNotificationBodyTruncatesByRunes(t *testing.T) {
	raw := strings.Repeat("中", 150)
	got := formatNotificationBody(raw, 120)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix, got %q", got)
	}
	if len([]rune(got)) != 121 {
		t.Fatalf("expected 121 runes (120 + ellipsis), got %d", len([]rune(got)))
	}
}
