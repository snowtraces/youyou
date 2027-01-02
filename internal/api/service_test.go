package api

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/internal/app"
	"github.com/snowtraces/youyou/internal/credential"
	"github.com/snowtraces/youyou/pkg/types"
)

func newAPIHarness(t *testing.T) (*Service, *app.Core, string) {
	t.Helper()
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspaces")
	core, err := app.New(app.Config{
		DataDir: filepath.Join(root, "data"), WorkspaceRoot: workspaceRoot,
		Credentials: credential.NewMemoryStore(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = core.Stop(ctx)
	})
	return NewService(core), core, core.Cfg.WorkspaceRoot
}

func TestAPIDashboardMessageTaskAndMemoryFlow(t *testing.T) {
	svc, core, workspaceRoot := newAPIHarness(t)
	conversation, err := svc.CreateConversation("")
	if err != nil {
		t.Fatal(err)
	}

	if conversation.Workspace != filepath.Join(workspaceRoot, conversation.ID) || !conversation.WorkspaceIsDefault {
		t.Fatalf("conversation workspace = %+v", conversation)
	}
	if err := os.WriteFile(filepath.Join(conversation.Workspace, "hello.txt"), []byte("hello via binding"), 0o600); err != nil {
		t.Fatal(err)
	}
	dashboard, err := svc.Dashboard()
	if err != nil {
		t.Fatal(err)
	}
	if dashboard.Health.Status != "running" || len(dashboard.Tools) < 16 || dashboard.Settings.WorkspaceRoot != workspaceRoot {
		t.Fatalf("dashboard = %+v", dashboard.Health)
	}
	if !dashboard.Settings.AutoApproveL2 {
		t.Fatal("default settings should auto-approve ordinary L2 operations")
	}
	sent, err := svc.SendMessage(types.MessageInput{ConversationID: conversation.ID, Content: "读取文件 hello.txt"})
	if err != nil {
		t.Fatal(err)
	}
	final, err := core.Engine.WaitForTerminal(context.Background(), sent.Task.ID, 4*time.Second)
	if err != nil || final.Status != types.TaskCompleted || final.Result == nil || !strings.Contains(final.Result.Content, "hello via binding") {
		t.Fatalf("final = %+v err=%v", final, err)
	}
	detail, err := svc.GetTaskDetail(sent.Task.ID)
	if err != nil || len(detail.Steps) != 1 || detail.Steps[0].Status != types.StepCompleted {
		t.Fatalf("detail = %+v err=%v", detail, err)
	}
	tasks, err := svc.ListTasks(10, "active", "")
	if err != nil || len(tasks) != 0 {
		t.Fatalf("active tasks = %+v err=%v", tasks, err)
	}
	all, err := svc.ListTasks(10, "all", sent.UserMessage.ConversationID)
	if err != nil || len(all) != 1 {
		t.Fatalf("conversation tasks = %+v err=%v", all, err)
	}
	created, err := svc.CreateMemory(types.MemoryInput{
		MemoryType: types.MemoryUser, Title: "语言偏好", Content: "回答保持简洁", SourceType: "manual", Importance: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	memories, err := svc.ListMemories(types.MemoryFilter{Query: "简洁"})
	if err != nil || len(memories) != 1 || memories[0].ID != created.ID {
		t.Fatalf("memories = %+v err=%v", memories, err)
	}
	if _, err := svc.UpdateMemory(types.MemoryInput{ID: created.ID, MemoryType: types.MemoryUser, Title: "语言偏好", Content: "回答保持简洁，先给结论", SourceType: "manual", Importance: 5}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteMemory(created.ID); err != nil {
		t.Fatal(err)
	}
	notifications, err := svc.ListNotifications(10)
	if err != nil || len(notifications) == 0 {
		t.Fatalf("notifications = %+v err=%v", notifications, err)
	}
	if err := svc.MarkNotificationRead(notifications[0].ID); err != nil {
		t.Fatal(err)
	}
	status, err := svc.VoiceStatus()
	if err != nil || status.Mode == "" || status.DataDir == "" {
		t.Fatalf("voice status = %+v err=%v", status, err)
	}
}

func TestOpenTaskGeneratedFileOnlyOpensRecordedWorkspaceFile(t *testing.T) {
	_, core, workspaceRoot := newAPIHarness(t)
	filePath := filepath.Join(workspaceRoot, "generated.txt")
	if err := os.WriteFile(filePath, []byte("generated"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := &types.Task{
		ID: "task-open-generated-file", Title: "generated file", Description: "test",
		Status: types.TaskCompleted, Source: "api", TaskType: "general", Workspace: workspaceRoot,
		CreatedAt: types.NowMS(), UpdatedAt: types.NowMS(),
	}
	if err := core.Store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	step := types.TaskStep{
		ID: "step-generated-file", TaskID: task.ID, Sequence: 1, Title: "write file",
		StepType: "tool", ToolName: "filesystem.write", Status: types.StepCompleted,
		Input: map[string]any{"path": filePath}, ExecutionID: "exec-open-generated-file",
		Attempt: 1,
	}
	if err := core.Store.ReplacePlan(task.ID, &types.Plan{Goal: "test"}, []types.TaskStep{step}); err != nil {
		t.Fatal(err)
	}
	if err := core.Store.CreateToolExecution(&types.ToolExecution{
		ID: "exec-open-generated-file", TaskID: task.ID, StepID: "step-generated-file",
		ToolName: "filesystem.write", Status: "succeeded",
		Input:     map[string]any{"path": filePath},
		Output:    map[string]any{"success": true, "data": map[string]any{"path": filePath}},
		StartedAt: types.NowMS(), CompletedAt: types.NowMS(),
	}); err != nil {
		t.Fatal(err)
	}
	var openedPath string
	var openedReveal bool
	svc := NewServiceWithDesktopActions(core, nil, func(path string, reveal bool) error {
		openedPath, openedReveal = path, reveal
		return nil
	})
	if err := svc.OpenTaskGeneratedFile(task.ID, filePath, true); err != nil {
		t.Fatal(err)
	}
	if openedPath != filePath || !openedReveal {
		t.Fatalf("opened path=%q reveal=%v", openedPath, openedReveal)
	}
	if err := svc.OpenTaskGeneratedFile(task.ID, filepath.Join(workspaceRoot, "other.txt"), false); err == nil {
		t.Fatal("expected unlisted file to be rejected")
	}
}

func TestTaskGeneratedFilesPreferFinalWorkspaceArtifacts(t *testing.T) {
	_, core, workspaceRoot := newAPIHarness(t)
	taskID := "task-final-svg"
	taskWorkspace := filepath.Join(workspaceRoot, taskID)
	if err := os.MkdirAll(taskWorkspace, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(taskWorkspace, "render.py")
	svgPath := filepath.Join(taskWorkspace, "final.svg")
	if err := os.WriteFile(scriptPath, []byte("print('render')"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svgPath, []byte("<svg/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := &types.Task{
		ID: taskID, Title: "生成 SVG", Description: "生成最终图像",
		Status: types.TaskCompleted, Source: "api", TaskType: "general", Workspace: taskWorkspace,
		CreatedAt: types.NowMS() - 1000, UpdatedAt: types.NowMS(), CompletedAt: types.NowMS(),
	}
	if err := core.Store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	step := types.TaskStep{
		ID: "step-render-svg", TaskID: task.ID, Sequence: 1, Title: "运行渲染脚本",
		StepType: "tool", ToolName: "powershell.run", Status: types.StepCompleted,
		Input: map[string]any{"command": "python render.py"}, ExecutionID: "exec-render-svg",
		Attempt: 1,
	}
	if err := core.Store.ReplacePlan(task.ID, &types.Plan{Goal: "生成最终 SVG"}, []types.TaskStep{step}); err != nil {
		t.Fatal(err)
	}
	if err := core.Store.CreateToolExecution(&types.ToolExecution{
		ID: "exec-render-svg", TaskID: task.ID, StepID: step.ID,
		ToolName: "powershell.run", Status: "succeeded", Input: step.Input,
		StartedAt: task.CreatedAt, CompletedAt: task.CompletedAt,
	}); err != nil {
		t.Fatal(err)
	}

	detail, err := NewService(core).GetTaskDetail(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.GeneratedFiles) != 1 || detail.GeneratedFiles[0] != svgPath {
		t.Fatalf("generated files = %v, want only final SVG %q", detail.GeneratedFiles, svgPath)
	}
	var openedPath string
	svc := NewServiceWithDesktopActions(core, nil, func(path string, _ bool) error {
		openedPath = path
		return nil
	})
	if err := svc.OpenTaskGeneratedFile(task.ID, svgPath, false); err != nil {
		t.Fatalf("open final SVG: %v", err)
	}
	if openedPath != svgPath {
		t.Fatalf("opened path = %q, want %q", openedPath, svgPath)
	}
	if err := svc.OpenTaskGeneratedFile(task.ID, scriptPath, false); err == nil {
		t.Fatal("expected intermediate script to be excluded from generated files")
	}
}

func TestTaskGeneratedFilesIncludeHTMLAndDeclaredDeliverable(t *testing.T) {
	_, core, workspaceRoot := newAPIHarness(t)
	taskID := "task-html-deliverable"
	taskWorkspace := filepath.Join(workspaceRoot, taskID)
	if err := os.MkdirAll(taskWorkspace, 0o755); err != nil {
		t.Fatal(err)
	}
	htmlPath := filepath.Join(taskWorkspace, "2027年放假安排日历信息图.html")
	if err := os.WriteFile(htmlPath, []byte("<!doctype html><html><body>ok</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(taskWorkspace, "build.ps1")
	if err := os.WriteFile(scriptPath, []byte("Write-Output ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := &types.Task{
		ID: taskID, Title: "制作日历信息图", Description: "生成 HTML",
		Status: types.TaskCompleted, Source: "chat", TaskType: "chat", Workspace: taskWorkspace,
		CreatedAt: types.NowMS() - 1000, UpdatedAt: types.NowMS(), CompletedAt: types.NowMS(),
	}
	if err := core.Store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	if err := core.Store.ReplacePlan(task.ID, &types.Plan{
		Goal:        "生成 HTML 信息图",
		Deliverable: &types.Deliverable{Path: "2027年放假安排日历信息图.html"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	detail, err := NewService(core).GetTaskDetail(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.GeneratedFiles) != 1 || detail.GeneratedFiles[0] != htmlPath {
		t.Fatalf("generated files = %v, want only html deliverable %q", detail.GeneratedFiles, htmlPath)
	}
}

func TestTaskGeneratedFilesExcludesDeletedIntermediateFile(t *testing.T) {
	_, core, workspaceRoot := newAPIHarness(t)
	taskID := "task-deleted-patch"
	taskWorkspace := filepath.Join(workspaceRoot, taskID)
	if err := os.MkdirAll(taskWorkspace, 0o755); err != nil {
		t.Fatal(err)
	}
	finalHTML := filepath.Join(taskWorkspace, "report.html")
	patchHTML := filepath.Join(taskWorkspace, "_q4_section_patch.html")
	if err := os.WriteFile(finalHTML, []byte("<!doctype html><html><body>final</body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	// patchHTML was written during the task and then removed before completion.
	task := &types.Task{
		ID: taskID, Title: "生成信息图", Description: "生成最终 HTML",
		Status: types.TaskCompleted, Source: "chat", TaskType: "chat", Workspace: taskWorkspace,
		CreatedAt: types.NowMS() - 1000, UpdatedAt: types.NowMS(), CompletedAt: types.NowMS(),
	}
	if err := core.Store.CreateTask(task); err != nil {
		t.Fatal(err)
	}
	steps := []types.TaskStep{
		{
			ID: "step-write-final", TaskID: task.ID, Sequence: 1, Title: "写入最终 HTML",
			StepType: "tool", ToolName: "filesystem.write", Status: types.StepCompleted,
			Input: map[string]any{"path": finalHTML}, ExecutionID: "exec-write-final", Attempt: 1,
		},
		{
			ID: "step-write-patch", TaskID: task.ID, Sequence: 2, Title: "写入临时补丁",
			StepType: "tool", ToolName: "filesystem.write", Status: types.StepCompleted,
			Input: map[string]any{"path": patchHTML}, ExecutionID: "exec-write-patch", Attempt: 1,
		},
	}
	if err := core.Store.ReplacePlan(task.ID, &types.Plan{
		Goal:        "生成 HTML 信息图",
		Deliverable: &types.Deliverable{Path: "report.html"},
	}, steps); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id, stepID, path string
	}{
		{"exec-write-final", "step-write-final", finalHTML},
		{"exec-write-patch", "step-write-patch", patchHTML},
	} {
		if err := core.Store.CreateToolExecution(&types.ToolExecution{
			ID: item.id, TaskID: task.ID, StepID: item.stepID,
			ToolName: "filesystem.write", Status: "succeeded",
			Input:     map[string]any{"path": item.path},
			Output:    map[string]any{"success": true, "data": map[string]any{"path": item.path}},
			StartedAt: task.CreatedAt, CompletedAt: task.CompletedAt,
		}); err != nil {
			t.Fatal(err)
		}
	}

	detail, err := NewService(core).GetTaskDetail(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.GeneratedFiles) != 1 || detail.GeneratedFiles[0] != finalHTML {
		t.Fatalf("generated files = %v, want only existing final HTML %q", detail.GeneratedFiles, finalHTML)
	}
}

func TestAPIToolToggleAndScheduleLifecycle(t *testing.T) {
	svc, core, _ := newAPIHarness(t)
	tools, err := svc.SetToolEnabled("filesystem.search", false)
	if err != nil {
		t.Fatal(err)
	}
	foundDisabled := false
	for _, tl := range tools {
		if tl.Name == "filesystem.search" {
			foundDisabled = !tl.Enabled
		}
	}
	if !foundDisabled {
		t.Fatal("tool was not disabled")
	}
	tools, err = svc.SetToolEnabled("filesystem.search", true)
	if err != nil {
		t.Fatal(err)
	}
	job, err := svc.SaveSchedule(types.ScheduleInput{
		Name: "手动运行测试", Prompt: `查看目录 .`, ScheduleType: types.ScheduleDaily,
		TimeOfDay: "09:00", Timezone: "Local", CatchupPolicy: types.CatchupSkip, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.RunScheduleNow(job.ID)
	if err != nil || run.TaskID == "" {
		t.Fatalf("run now = %+v err=%v", run, err)
	}
	final, err := core.Engine.WaitForTerminal(context.Background(), run.TaskID, 4*time.Second)
	if err != nil || final.Status != types.TaskCompleted {
		t.Fatalf("scheduled final = %+v err=%v", final, err)
	}
	if final.Workspace != filepath.Join(core.Cfg.WorkspaceRoot, final.ID) {
		t.Fatalf("scheduled task workspace = %q, want per-task default", final.Workspace)
	}
	// Wait briefly for the scheduler's event watcher to persist the completion.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		runs, _ := svc.ListScheduleRuns(job.ID, 10)
		for _, item := range runs {
			if item.TaskID == run.TaskID && item.Status == "completed" {
				goto completed
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("schedule run history did not receive completion status")
completed:
	disabled, err := svc.SetScheduleEnabled(job.ID, false)
	if err != nil || disabled.Enabled {
		t.Fatalf("disable schedule = %+v err=%v", disabled, err)
	}
	if err := svc.DeleteSchedule(job.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAPIWorkspacePickerBindingAndReset(t *testing.T) {
	svc, _, workspaceRoot := newAPIHarness(t)
	conversation, err := svc.CreateConversation("文件夹绑定")
	if err != nil {
		t.Fatal(err)
	}
	selectedRaw := t.TempDir()
	selected, err := filepath.EvalSymlinks(selectedRaw)
	if err != nil {
		t.Fatal(err)
	}
	selected = filepath.Clean(selected)
	pickerCalls := 0
	svc.pickDirectory = func(initialDir string) (string, error) {
		pickerCalls++
		if initialDir != conversation.Workspace {
			t.Fatalf("picker initial dir = %q, want %q", initialDir, conversation.Workspace)
		}
		return selected, nil
	}
	picked, err := svc.PickWorkspaceFolder(conversation.Workspace)
	if err != nil || picked != selected || pickerCalls != 1 {
		t.Fatalf("picked = %q err=%v calls=%d", picked, err, pickerCalls)
	}
	updated, err := svc.SetConversationWorkspace(conversation.ID, picked)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Workspace != selected || updated.WorkspaceIsDefault {
		t.Fatalf("updated conversation = %+v", updated)
	}
	root, err := svc.Workspace()
	if err != nil || root != workspaceRoot {
		t.Fatalf("workspace root = %q err=%v, want %q", root, err, workspaceRoot)
	}
	reset, err := svc.ResetConversationWorkspace(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reset.Workspace != filepath.Join(workspaceRoot, conversation.ID) || !reset.WorkspaceIsDefault {
		t.Fatalf("reset conversation = %+v", reset)
	}
}
