package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

const (
	maxPreviewImageBytes  = 10 * 1024 * 1024 // 10 MiB
	maxPreviewTextBytes   = 64 * 1024        // 64 KiB
	maxHTMLSnippetBytes   = 512 * 1024       // 512 KiB
	htmlScreenshotWidth   = 1280
	htmlScreenshotHeight  = 800
	htmlScreenshotTimeout = 20 * time.Second
)

// FilePreview describes an inline preview payload returned to the desktop UI.
type FilePreview struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Path      string `json:"path,omitempty"`
	MimeType  string `json:"mime_type"`
	DataURL   string `json:"data_url,omitempty"`
	Content   string `json:"content,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Warning   string `json:"warning,omitempty"`
	Cached    bool   `json:"cached,omitempty"`
}

var imageMIMETypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
}

var htmlExtensions = map[string]struct{}{
	".html": {},
	".htm":  {},
}

var textExtensions = map[string]struct{}{
	".md":   {},
	".txt":  {},
	".csv":  {},
	".json": {},
	".log":  {},
	".xml":  {},
	".yaml": {},
	".yml":  {},
}

// captureHTMLScreenshotFn allows unit tests to stub headless browser rendering.
var captureHTMLScreenshotFn = captureHTMLScreenshot

func isTaskTerminalStatus(status types.TaskStatus) bool {
	return status == types.TaskCompleted || status == types.TaskFailed || status == types.TaskCancelled
}

func (s *Service) resolveAllowedTaskGeneratedFile(taskID, path string) (string, string, os.FileInfo, types.TaskStatus, error) {
	detail, err := s.GetTaskDetail(taskID)
	if err != nil {
		return "", "", nil, "", err
	}
	requestedPath, err := filepath.Abs(filepath.Clean(strings.TrimSpace(path)))
	if err != nil {
		return "", "", nil, "", fmt.Errorf("无效的文件路径: %w", err)
	}
	allowed := false
	for _, generatedPath := range detail.GeneratedFiles {
		if samePath(generatedPath, requestedPath) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", "", nil, "", errors.New("该文件不在此任务成功生成的文件清单中")
	}
	resolvedPath, err := filepath.EvalSymlinks(requestedPath)
	if err != nil {
		return "", "", nil, "", fmt.Errorf("生成文件不可用: %w", err)
	}
	info, err := os.Stat(resolvedPath)
	if err != nil {
		return "", "", nil, "", fmt.Errorf("读取生成文件失败: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", "", nil, "", errors.New("生成产物不是普通文件")
	}
	if !withinAnyPath(resolvedPath, taskAllowedRoots(detail.Task.Workspace, s.core.Security.Policy())) {
		return "", "", nil, "", errors.New("生成文件已移出任务的授权目录")
	}
	return detail.Task.Workspace, resolvedPath, info, detail.Task.Status, nil
}

// PreviewTaskFile returns a safe inline preview for a generated task file.
// Images are returned as data URLs; HTML files are rendered to PNG screenshots
// via a local headless Chromium-based browser (Edge/Chrome) with graceful
// fallback to source text preview if rendering fails.
func (s *Service) PreviewTaskFile(taskID, path string) (*FilePreview, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	workspace, resolvedPath, info, taskStatus, err := s.resolveAllowedTaskGeneratedFile(taskID, path)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(resolvedPath))
	name := filepath.Base(resolvedPath)

	if mime, ok := imageMIMETypes[ext]; ok {
		if info.Size() > maxPreviewImageBytes {
			return nil, fmt.Errorf("图片体积超过内联预览上限（最大 %d MB）", maxPreviewImageBytes/(1024*1024))
		}
		data, readErr := os.ReadFile(resolvedPath)
		if readErr != nil {
			return nil, fmt.Errorf("读取图片文件失败: %w", readErr)
		}
		return &FilePreview{
			Kind:      "image",
			Name:      name,
			Path:      resolvedPath,
			MimeType:  mime,
			DataURL:   fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(data)),
			SizeBytes: info.Size(),
		}, nil
	}

	if _, ok := htmlExtensions[ext]; ok {
		isTerminal := isTaskTerminalStatus(taskStatus)
		if pngBytes, entry, hit := loadWorkspacePreviewCache(workspace, taskID, resolvedPath, info, isTerminal); hit {
			w, h := entry.Width, entry.Height
			if w == 0 {
				w = htmlScreenshotWidth
			}
			if h == 0 {
				h = htmlScreenshotHeight
			}
			return &FilePreview{
				Kind:      "html_screenshot",
				Name:      name,
				Path:      resolvedPath,
				MimeType:  "image/png",
				DataURL:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
				SizeBytes: int64(len(pngBytes)),
				Width:     w,
				Height:    h,
				Cached:    true,
			}, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), htmlScreenshotTimeout)
		defer cancel()
		start := time.Now()
		pngBytes, shotErr := captureHTMLScreenshotFn(ctx, resolvedPath)
		if shotErr != nil {
			slog.Warn("html screenshot preview failed; falling back to source text",
				"task_id", taskID,
				"path", resolvedPath,
				"elapsed_ms", time.Since(start).Milliseconds(),
				"error", shotErr,
			)
			// Graceful fallback: return truncated HTML source with warning.
			content, truncated, readErr := readTextPrefix(resolvedPath, maxPreviewTextBytes)
			if readErr != nil {
				return nil, fmt.Errorf("HTML 截图失败: %w", shotErr)
			}
			return &FilePreview{
				Kind:      "text",
				Name:      name,
				Path:      resolvedPath,
				MimeType:  "text/html",
				Content:   content,
				Truncated: truncated,
				SizeBytes: info.Size(),
				Warning:   fmt.Sprintf("HTML 截图失败，已降级显示源码：%v", shotErr),
			}, nil
		}
		slog.Info("html screenshot preview succeeded",
			"task_id", taskID,
			"path", resolvedPath,
			"elapsed_ms", time.Since(start).Milliseconds(),
			"png_bytes", len(pngBytes),
		)
		saveWorkspacePreviewCache(workspace, taskID, resolvedPath, info, pngBytes, htmlScreenshotWidth, htmlScreenshotHeight)
		dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
		shotSize := int64(len(pngBytes))
		return &FilePreview{
			Kind:      "html_screenshot",
			Name:      name,
			Path:      resolvedPath,
			MimeType:  "image/png",
			DataURL:   dataURL,
			SizeBytes: shotSize,
			Width:     htmlScreenshotWidth,
			Height:    htmlScreenshotHeight,
		}, nil
	}

	if _, ok := textExtensions[ext]; ok {
		content, truncated, readErr := readTextPrefix(resolvedPath, maxPreviewTextBytes)
		if readErr != nil {
			return nil, fmt.Errorf("读取文本文件失败: %w", readErr)
		}
		return &FilePreview{
			Kind:      "text",
			Name:      name,
			Path:      resolvedPath,
			MimeType:  "text/plain",
			Content:   content,
			Truncated: truncated,
			SizeBytes: info.Size(),
		}, nil
	}

	return nil, fmt.Errorf("暂不支持内联预览 %q 类型文件", ext)
}

// ScreenshotHTMLSnippet renders an HTML or SVG snippet from a chat message in
// a headless browser and returns a static PNG screenshot preview.
func (s *Service) ScreenshotHTMLSnippet(snippet string) (*FilePreview, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(snippet)
	if trimmed == "" {
		return nil, errors.New("HTML 内容为空，无法生成截图预览")
	}
	if len(trimmed) > maxHTMLSnippetBytes {
		return nil, fmt.Errorf("HTML 内容过大（最大 %d KB）", maxHTMLSnippetBytes/1024)
	}
	doc := wrapHTMLSnippet(trimmed)
	tempDir, err := os.MkdirTemp("", "youyou-snippet-*")
	if err != nil {
		return nil, fmt.Errorf("创建截图临时目录失败: %w", err)
	}
	defer os.RemoveAll(tempDir)

	htmlPath := filepath.Join(tempDir, "preview.html")
	if err := os.WriteFile(htmlPath, []byte(doc), 0o600); err != nil {
		return nil, fmt.Errorf("写入临时 HTML 文件失败: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), htmlScreenshotTimeout)
	defer cancel()
	start := time.Now()
	pngBytes, err := captureHTMLScreenshotFn(ctx, htmlPath)
	if err != nil {
		slog.Warn("html snippet screenshot failed",
			"snippet_bytes", len(trimmed),
			"elapsed_ms", time.Since(start).Milliseconds(),
			"error", err,
		)
		return nil, fmt.Errorf("HTML 截图预览失败: %w", err)
	}
	slog.Info("html snippet screenshot succeeded",
		"snippet_bytes", len(trimmed),
		"elapsed_ms", time.Since(start).Milliseconds(),
		"png_bytes", len(pngBytes),
	)
	return &FilePreview{
		Kind:      "html_screenshot",
		Name:      "html-preview.png",
		MimeType:  "image/png",
		DataURL:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
		SizeBytes: int64(len(pngBytes)),
		Width:     htmlScreenshotWidth,
		Height:    htmlScreenshotHeight,
	}, nil
}

func wrapHTMLSnippet(raw string) string {
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "<!doctype html") || strings.Contains(lower, "<html") {
		return raw
	}
	if strings.HasPrefix(lower, "<svg") {
		return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<style>
  html, body { margin: 0; padding: 24px; background: #ffffff; display: flex; align-items: center; justify-content: center; min-height: 100vh; box-sizing: border-box; font-family: system-ui, -apple-system, "Segoe UI", sans-serif; }
  svg { max-width: 100%%; height: auto; }
</style>
</head>
<body>
%s
</body>
</html>`, raw)
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<style>
  body { margin: 24px; background: #ffffff; color: #18181b; font-family: system-ui, -apple-system, "Segoe UI", "Microsoft YaHei", sans-serif; line-height: 1.6; }
</style>
</head>
<body>
%s
</body>
</html>`, raw)
}

func readTextPrefix(path string, maxBytes int64) (string, bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return "", false, err
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	return string(data), truncated, nil
}

func findHeadlessBrowsers() ([]string, error) {
	candidates := []string{}
	if runtime.GOOS == "windows" {
		// Prefer Chrome first when installed to avoid pipe/singleton contention with
		// existing Edge / WebView2 processes, then fall back to Edge.
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			candidates = append(candidates,
				filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
		if local := os.Getenv("LocalAppData"); local != "" {
			candidates = append(candidates,
				filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(local, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
		if pf := os.Getenv("ProgramFiles(x86)"); pf != "" {
			candidates = append(candidates,
				filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
	}
	seen := make(map[string]struct{})
	var found []string
	add := func(p string) {
		key := p
		if runtime.GOOS == "windows" {
			key = strings.ToLower(p)
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		found = append(found, p)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			add(candidate)
		}
	}
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "chrome", "msedge"} {
		if path, err := exec.LookPath(name); err == nil && path != "" {
			add(path)
		}
	}
	if len(found) == 0 {
		return nil, errors.New("未找到可用于 HTML 截图的 Edge 或 Chrome 浏览器")
	}
	return found, nil
}

func captureHTMLScreenshot(ctx context.Context, htmlPath string) ([]byte, error) {
	browsers, err := findHeadlessBrowsers()
	if err != nil {
		return nil, err
	}
	targetURL := fileURL(htmlPath)
	var lastErr error
	for i, browser := range browsers {
		attemptCtx := ctx
		var cancel context.CancelFunc
		// When multiple browsers are available, reserve part of the overall
		// timeout so a single hanging browser still lets the fallback run.
		if deadline, ok := ctx.Deadline(); ok && len(browsers) > 1 && i < len(browsers)-1 {
			remaining := time.Until(deadline)
			share := remaining / time.Duration(len(browsers)-i)
			if share > 2*time.Second && share < remaining {
				attemptCtx, cancel = context.WithTimeout(ctx, share)
			}
		}
		pngBytes, shotErr := captureWithBrowser(attemptCtx, browser, targetURL)
		if cancel != nil {
			cancel()
		}
		if shotErr == nil {
			return pngBytes, nil
		}
		lastErr = shotErr
		slog.Warn("headless browser screenshot attempt failed",
			"browser", browser,
			"url", targetURL,
			"error", shotErr,
		)
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

func captureWithBrowser(ctx context.Context, browser, targetURL string) ([]byte, error) {
	tempDir, err := os.MkdirTemp("", "youyou-html-shot-*")
	if err != nil {
		return nil, fmt.Errorf("创建截图目录失败: %w", err)
	}
	defer os.RemoveAll(tempDir)

	profileDir := filepath.Join(tempDir, "profile")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建浏览器临时配置目录失败: %w", err)
	}
	outPath := filepath.Join(tempDir, "screenshot.png")

	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-sync",
		"--disable-background-networking",
		"--disable-component-update",
		"--mute-audio",
		"--hide-scrollbars",
		fmt.Sprintf("--user-data-dir=%s", profileDir),
		fmt.Sprintf("--window-size=%d,%d", htmlScreenshotWidth, htmlScreenshotHeight),
		fmt.Sprintf("--screenshot=%s", outPath),
	}
	// Block external DNS resolution for local file:// snapshots so saved web
	// pages with unreachable CDN/script URLs do not hang until timeout.
	if strings.HasPrefix(strings.ToLower(targetURL), "file://") {
		args = append(args, "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1")
	}
	args = append(args, targetURL)

	start := time.Now()
	cmd := exec.CommandContext(ctx, browser, args...)
	hideScreenshotWindow(cmd)
	output, runErr := cmd.CombinedOutput()
	elapsed := time.Since(start)
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("浏览器截图超时（%s）", filepath.Base(browser))
	}
	pngBytes, readErr := os.ReadFile(outPath)
	if readErr != nil || len(pngBytes) == 0 {
		msg := strings.TrimSpace(string(output))
		slog.Warn("headless browser did not produce screenshot",
			"browser", browser,
			"elapsed_ms", elapsed.Milliseconds(),
			"run_err", runErr,
			"read_err", readErr,
			"output", msg,
		)
		if runErr != nil {
			if msg != "" {
				return nil, fmt.Errorf("浏览器截图执行失败（%s）: %s", filepath.Base(browser), msg)
			}
			return nil, fmt.Errorf("浏览器截图执行失败（%s）: %w", filepath.Base(browser), runErr)
		}
		return nil, fmt.Errorf("浏览器未生成有效的截图文件（%s）", filepath.Base(browser))
	}
	slog.Info("headless browser screenshot captured",
		"browser", browser,
		"elapsed_ms", elapsed.Milliseconds(),
		"png_bytes", len(pngBytes),
	)
	return pngBytes, nil
}
