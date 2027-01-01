package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

func createRecordedGeneratedTask(t *testing.T, svc *Service, taskID, workspaceRoot, filePath string) {
	t.Helper()
	task := &types.Task{
		ID:          taskID,
		Title:       "generated preview file",
		Description: "test",
		Status:      types.TaskCompleted,
		Source:      "api",
		TaskType:    "general",
		Workspace:   workspaceRoot,
		CreatedAt:   types.NowMS() - 1000,
		UpdatedAt:   types.NowMS(),
	}
	if err := svc.core.Store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	step := types.TaskStep{
		ID:          "step-" + taskID,
		TaskID:      task.ID,
		Sequence:    1,
		Title:       "write file",
		StepType:    "tool",
		ToolName:    "filesystem.write",
		Status:      types.StepCompleted,
		Input:       map[string]any{"path": filePath},
		ExecutionID: "exec-" + taskID,
		Attempt:     1,
	}
	if err := svc.core.Store.ReplacePlan(task.ID, &types.Plan{Goal: "test"}, []types.TaskStep{step}); err != nil {
		t.Fatal(err)
	}
	if err := svc.core.Store.CreateToolExecution(&types.ToolExecution{
		ID:          "exec-" + taskID,
		TaskID:      task.ID,
		StepID:      step.ID,
		ToolName:    "filesystem.write",
		Status:      "succeeded",
		Input:       map[string]any{"path": filePath},
		Output:      map[string]any{"success": true, "data": map[string]any{"path": filePath}},
		StartedAt:   types.NowMS(),
		CompletedAt: types.NowMS(),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewTaskFileImageAndSecurity(t *testing.T) {
	svc, _, ws := newAPIHarness(t)

	imgBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	imgPath := filepath.Join(ws, "chart.png")
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	unlistedPath := filepath.Join(ws, "secret.txt")
	if err := os.WriteFile(unlistedPath, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	createRecordedGeneratedTask(t, svc, "task-preview-img", ws, imgPath)

	preview, err := svc.PreviewTaskFile("task-preview-img", imgPath)
	if err != nil {
		t.Fatalf("PreviewTaskFile failed: %v", err)
	}
	if preview.Kind != "image" || preview.MimeType != "image/png" {
		t.Fatalf("unexpected preview metadata: %+v", preview)
	}
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imgBytes)
	if preview.DataURL != wantURL {
		t.Fatalf("unexpected data url: got %q want %q", preview.DataURL, wantURL)
	}

	if _, err := svc.PreviewTaskFile("task-preview-img", unlistedPath); err == nil {
		t.Fatalf("expected unlisted file to be rejected")
	}
}

func TestPreviewTaskFileHTMLScreenshotCacheAndFallback(t *testing.T) {
	svc, _, ws := newAPIHarness(t)

	htmlPath := filepath.Join(ws, "report.html")
	if err := os.WriteFile(htmlPath, []byte("<!doctype html><html><body><h1>Hello</h1></body></html>"), 0o644); err != nil {
		t.Fatalf("write html: %v", err)
	}
	createRecordedGeneratedTask(t, svc, "task-preview-html", ws, htmlPath)

	orig := captureHTMLScreenshotFn
	t.Cleanup(func() { captureHTMLScreenshotFn = orig })

	calls := 0
	fakePNG := []byte{0x89, 0x50, 0x4E, 0x47, 1, 2, 3, 4}
	captureHTMLScreenshotFn = func(_ context.Context, _ string) ([]byte, error) {
		calls++
		return fakePNG, nil
	}

	first, err := svc.PreviewTaskFile("task-preview-html", htmlPath)
	if err != nil {
		t.Fatalf("first HTML preview failed: %v", err)
	}
	if first.Kind != "html_screenshot" || first.Cached {
		t.Fatalf("unexpected first HTML preview: %+v", first)
	}
	second, err := svc.PreviewTaskFile("task-preview-html", htmlPath)
	if err != nil {
		t.Fatalf("second HTML preview failed: %v", err)
	}
	if !second.Cached || calls != 1 {
		t.Fatalf("expected cache hit with 1 capture call, got cached=%v calls=%d", second.Cached, calls)
	}

	// Update file content and fail capture -> should gracefully fall back to text.
	newHTML := "<!doctype html><html><body><h1>Updated</h1></body></html>"
	if err := os.WriteFile(htmlPath, []byte(newHTML), 0o644); err != nil {
		t.Fatalf("rewrite html: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(htmlPath, future, future)

	captureHTMLScreenshotFn = func(_ context.Context, _ string) ([]byte, error) {
		return nil, errors.New("browser unavailable")
	}
	fallback, err := svc.PreviewTaskFile("task-preview-html", htmlPath)
	if err != nil {
		t.Fatalf("expected graceful fallback, got error: %v", err)
	}
	if fallback.Kind != "text" || !strings.Contains(fallback.Content, "Updated") || fallback.Warning == "" {
		t.Fatalf("unexpected fallback preview: %+v", fallback)
	}
}

func TestScreenshotHTMLSnippet(t *testing.T) {
	svc, _, _ := newAPIHarness(t)

	if _, err := svc.ScreenshotHTMLSnippet("   "); err == nil {
		t.Fatalf("expected empty snippet error")
	}

	orig := captureHTMLScreenshotFn
	t.Cleanup(func() { captureHTMLScreenshotFn = orig })

	var capturedHTML string
	fakePNG := []byte{0x89, 0x50, 0x4E, 0x47, 9, 8, 7}
	captureHTMLScreenshotFn = func(_ context.Context, htmlPath string) ([]byte, error) {
		raw, err := os.ReadFile(htmlPath)
		if err != nil {
			return nil, err
		}
		capturedHTML = string(raw)
		return fakePNG, nil
	}

	svgPreview, err := svc.ScreenshotHTMLSnippet(`<svg width="100" height="40"><rect width="100" height="40" fill="#2563eb"/></svg>`)
	if err != nil {
		t.Fatalf("ScreenshotHTMLSnippet svg failed: %v", err)
	}
	if svgPreview.Kind != "html_screenshot" || !strings.HasPrefix(svgPreview.DataURL, "data:image/png;base64,") {
		t.Fatalf("unexpected svg preview: %+v", svgPreview)
	}
	if !strings.Contains(capturedHTML, "<!doctype html>") || !strings.Contains(capturedHTML, "<svg") {
		t.Fatalf("expected wrapped HTML document, got %q", capturedHTML)
	}
}

func TestWorkspacePreviewCachePersistenceAndCleanup(t *testing.T) {
	svc, _, ws := newAPIHarness(t)

	htmlPath := filepath.Join(ws, "page.html")
	if err := os.WriteFile(htmlPath, []byte("<!doctype html><html><body>v1</body></html>"), 0o644); err != nil {
		t.Fatalf("write html: %v", err)
	}
	createRecordedGeneratedTask(t, svc, "task-persist-cache", ws, htmlPath)

	orig := captureHTMLScreenshotFn
	t.Cleanup(func() { captureHTMLScreenshotFn = orig })

	calls := 0
	pngV1 := []byte{0x89, 0x50, 0x4E, 0x47, 1, 1, 1}
	pngV2 := []byte{0x89, 0x50, 0x4E, 0x47, 2, 2, 2}
	captureHTMLScreenshotFn = func(_ context.Context, _ string) ([]byte, error) {
		calls++
		if calls == 1 {
			return pngV1, nil
		}
		return pngV2, nil
	}

	first, err := svc.PreviewTaskFile("task-persist-cache", htmlPath)
	if err != nil {
		t.Fatalf("first preview: %v", err)
	}
	if first.Cached {
		t.Fatalf("expected miss on first preview")
	}

	indexPath := filepath.Join(ws, ".preview", "index.json")
	rawIdx, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("expected .preview/index.json to exist: %v", err)
	}
	var idx previewCacheIndex
	if err := json.Unmarshal(rawIdx, &idx); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	key := previewCacheKey(ws, htmlPath)
	entry1, ok := idx.Entries[key]
	if !ok {
		t.Fatalf("expected entry for key %q in index: %+v", key, idx.Entries)
	}
	oldPNGPath := filepath.Join(ws, ".preview", entry1.File)
	if _, err := os.Stat(oldPNGPath); err != nil {
		t.Fatalf("expected cached png %s to exist: %v", oldPNGPath, err)
	}

	// Ensure taskGeneratedFiles ignores hidden .preview directory.
	detail, err := svc.GetTaskDetail("task-persist-cache")
	if err != nil {
		t.Fatalf("GetTaskDetail: %v", err)
	}
	for _, gf := range detail.GeneratedFiles {
		if strings.Contains(strings.ToLower(gf), ".preview") {
			t.Fatalf("generated files must not include .preview artifacts: %v", detail.GeneratedFiles)
		}
	}

	// Delete cached png -> should re-capture and recover.
	if err := os.Remove(oldPNGPath); err != nil {
		t.Fatalf("remove png: %v", err)
	}
	recovered, err := svc.PreviewTaskFile("task-persist-cache", htmlPath)
	if err != nil {
		t.Fatalf("recovered preview: %v", err)
	}
	if recovered.Cached || calls != 2 {
		t.Fatalf("expected cache miss after png removal, cached=%v calls=%d", recovered.Cached, calls)
	}

	// Modify source html -> should replace old png file.
	if err := os.WriteFile(htmlPath, []byte("<!doctype html><html><body>v2 longer content</body></html>"), 0o644); err != nil {
		t.Fatalf("update html: %v", err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(htmlPath, future, future)

	updated, err := svc.PreviewTaskFile("task-persist-cache", htmlPath)
	if err != nil {
		t.Fatalf("updated preview: %v", err)
	}
	if updated.Cached || calls != 3 {
		t.Fatalf("expected cache miss after source change, cached=%v calls=%d", updated.Cached, calls)
	}
	if _, err := os.Stat(oldPNGPath); !os.IsNotExist(err) {
		t.Fatalf("expected obsolete png %s to be deleted", oldPNGPath)
	}
}
