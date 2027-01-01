package task

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/snowtraces/youyou/pkg/types"
)

const maxDeliverablePreviewBytes = 16 * 1024
const maxDeliverableScanBytes = 256 * 1024

// placeholderMarkers are deliberately conservative: they identify content
// that is addressed to a future writer rather than to the reader of the final
// artifact. Bare "{{" and "}}" are intentionally excluded because valid CSS
// (@media/@keyframes) and scripts contain adjacent braces.
var placeholderMarkers = []string{
	"写入规则：", "（依据前序检索结果填写", "本文件须根据", "[待填]", "[待补]",
}

var (
	styleBlockPattern  = regexp.MustCompile(`(?is)<style\b[^>]*>.*?</style>`)
	scriptBlockPattern = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	// Matches paired template placeholders like {{填}} / {{TODO}} / {{company_name}}
	// while ignoring empty braces or multi-line code blocks.
	pairedPlaceholderPattern = regexp.MustCompile(`\{\{[^{}\r\n]{1,60}\}\}`)
)

func detectPlaceholders(path, scanText string) []string {
	text := scanText
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	if ext == ".html" || ext == ".htm" || ext == ".svg" || ext == ".xml" {
		text = styleBlockPattern.ReplaceAllString(text, " ")
		text = scriptBlockPattern.ReplaceAllString(text, " ")
	}
	found := make([]string, 0, 4)
	seen := make(map[string]bool)
	for _, marker := range placeholderMarkers {
		if strings.Contains(text, marker) && !seen[marker] {
			seen[marker] = true
			found = append(found, marker)
		}
	}
	for _, match := range pairedPlaceholderPattern.FindAllString(text, 8) {
		inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}"))
		if inner == "" {
			continue
		}
		if !seen[match] {
			seen[match] = true
			found = append(found, match)
			if len(found) >= 6 {
				break
			}
		}
	}
	return found
}

func buildPreview(scanned []byte, limit int) (string, bool) {
	if len(scanned) <= limit {
		return string(scanned), false
	}
	marker := []byte("\n\n…[中间部分已省略以便同时展示开头与结尾]…\n\n")
	if limit <= len(marker)+2 {
		preview := scanned[:limit]
		for len(preview) > 0 && !utf8.Valid(preview) {
			preview = preview[:len(preview)-1]
		}
		return string(preview), true
	}
	// Preserve both the opening section (header/cards/summary) and the tail
	// (later months, footer, source citation) so continuation does not mistake
	// a truncated tail for missing content.
	half := (limit - len(marker)) * 3 / 5
	tailLen := limit - len(marker) - half
	head := scanned[:half]
	for len(head) > 0 && !utf8.Valid(head) {
		head = head[:len(head)-1]
	}
	tail := scanned[len(scanned)-tailLen:]
	for len(tail) > 0 && !utf8.Valid(tail) {
		tail = tail[1:]
	}
	var buf bytes.Buffer
	buf.Write(head)
	buf.Write(marker)
	buf.Write(tail)
	return buf.String(), true
}

// deliverableState reads the real artifact so a "write succeeded" tool result
// cannot be mistaken for a finished deliverable.
func deliverableState(task *types.Task) *DeliverableState {
	if task == nil || task.Plan == nil || task.Plan.Deliverable == nil {
		return nil
	}
	deliverable := task.Plan.Deliverable
	state := &DeliverableState{Path: deliverable.Path}
	rawPath := strings.TrimSpace(deliverable.Path)
	if rawPath == "" {
		state.Error = "交付物没有声明文件路径"
		return state
	}
	if strings.TrimSpace(task.Workspace) == "" {
		state.Error = "任务工作区为空，无法读取交付物"
		return state
	}
	workspace := filepath.Clean(task.Workspace)
	target := filepath.FromSlash(rawPath)
	if !filepath.IsAbs(target) {
		target = filepath.Join(workspace, target)
	}
	target = filepath.Clean(target)
	rel, err := filepath.Rel(workspace, target)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		state.Error = "交付物路径不在当前任务工作区内，拒绝读取"
		return state
	}
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			state.Exists = false
			return state
		}
		state.Error = "无法读取交付物信息：" + err.Error()
		return state
	}
	if info.IsDir() {
		state.Error = "交付物路径是目录，不是文件"
		return state
	}
	resolvedTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		state.Error = "无法解析交付物路径：" + err.Error()
		return state
	}
	resolvedWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		state.Error = "无法解析工作区路径：" + err.Error()
		return state
	}
	resolvedRel, err := filepath.Rel(resolvedWorkspace, resolvedTarget)
	if err != nil || filepath.IsAbs(resolvedRel) || resolvedRel == ".." || strings.HasPrefix(resolvedRel, ".."+string(filepath.Separator)) {
		state.Error = "交付物符号链接指向当前任务工作区之外，拒绝读取"
		return state
	}
	target = resolvedTarget
	state.Exists = true
	state.Bytes = info.Size()
	file, err := os.Open(target)
	if err != nil {
		state.Error = "无法读取交付物：" + err.Error()
		return state
	}
	defer file.Close()
	scanned, err := io.ReadAll(io.LimitReader(file, maxDeliverableScanBytes+1))
	if err != nil {
		state.Error = "无法读取交付物：" + err.Error()
		return state
	}
	if len(scanned) > maxDeliverableScanBytes {
		state.ScanTruncated = true
		scanned = scanned[:maxDeliverableScanBytes]
		for len(scanned) > 0 && !utf8.Valid(scanned) {
			scanned = scanned[:len(scanned)-1]
		}
	}
	if bytes.IndexByte(scanned[:min(len(scanned), maxDeliverablePreviewBytes)], 0) >= 0 {
		state.Error = "交付物看起来是二进制文件，未提供正文预览"
		return state
	}
	preview, truncated := buildPreview(scanned, maxDeliverablePreviewBytes)
	state.Truncated = truncated
	state.Content = preview
	// Scan a larger bounded region than the preview so a placeholder late in
	// a long document still fails the automatic check.
	state.Placeholders = detectPlaceholders(deliverable.Path, string(scanned))
	return state
}

// deliverableWarnings is the deterministic last line of defence before the
// final reply: even if the model ignores its instructions, an absent, empty or
// placeholder-filled deliverable is called out explicitly to the user.
func deliverableWarnings(task *types.Task, state *DeliverableState) []string {
	if task == nil || state == nil {
		return nil
	}
	warnings := make([]string, 0, 2)
	if state.Error != "" {
		warnings = append(warnings, "无法核验交付物："+state.Error)
		return warnings
	}
	if !state.Exists {
		warnings = append(warnings, "交付物文件不存在："+state.Path)
		return warnings
	}
	if state.Bytes == 0 {
		warnings = append(warnings, "交付物文件为空："+state.Path)
	}
	if len(state.Placeholders) > 0 {
		warnings = append(warnings, "交付物包含占位符或写作说明标记（"+strings.Join(state.Placeholders, "、")+"）；若用户并未要求模板或草稿，应视为尚未完成："+state.Path)
	}
	return warnings
}

func prependDeliverableWarnings(task *types.Task, state *DeliverableState, content string) string {
	warnings := deliverableWarnings(task, state)
	if len(warnings) == 0 {
		return content
	}
	prefix := "⚠️ 自动交付物检查：\n- " + strings.Join(warnings, "\n- ")
	if strings.TrimSpace(content) == "" {
		return prefix
	}
	return prefix + "\n\n" + content
}
