package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/snowtraces/youyou/internal/credential"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/pkg/types"
)

func newTestCore(t *testing.T) (*Core, string) {
	t.Helper()
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	workspaceRoot := filepath.Join(root, "workspaces")
	core, err := New(Config{
		DataDir: dataDir, WorkspaceRoot: workspaceRoot, Credentials: credential.NewMemoryStore(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = core.Stop(ctx)
	})
	return core, core.Cfg.WorkspaceRoot
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(resolved)
}

func TestCoreOfflineReadFlowPersistsEverything(t *testing.T) {
	core, workspaceRoot := newTestCore(t)
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	conversation, err := core.Chat.CreateConversation("")
	if err != nil {
		t.Fatal(err)
	}
	wantWorkspace := filepath.Join(workspaceRoot, conversation.ID)
	if conversation.Workspace != wantWorkspace || !conversation.WorkspaceIsDefault {
		t.Fatalf("conversation workspace = %q default=%v, want %q", conversation.Workspace, conversation.WorkspaceIsDefault, wantWorkspace)
	}
	if info, statErr := os.Stat(conversation.Workspace); statErr != nil || !info.IsDir() {
		t.Fatalf("default workspace folder was not created: %v", statErr)
	}
	note := filepath.Join(conversation.Workspace, "note.txt")
	if err := os.WriteFile(note, []byte("YOUYOU 的本地读取测试内容\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	health := core.Health()
	if health.Status != "running" || health.ToolsRegistered < 16 || health.DatabasePath == "" {
		t.Fatalf("health = %+v", health)
	}
	for _, name := range []string{"schedule.create", "schedule.list", "memory.list", "task.list", "powershell.run", "web.search", "web.fetch"} {
		if _, err := core.Registry.Get(name); err != nil {
			t.Fatalf("expected tool %s registered: %v", name, err)
		}
	}
	if !core.Security.Policy().AutoApproveL2 {
		t.Fatal("default policy should auto-approve ordinary L2 operations")
	}
	start := time.Now()
	sent, err := core.Chat.SendMessage(types.MessageInput{ConversationID: conversation.ID, Content: "读取文件 note.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if sent.Task.Workspace != conversation.Workspace {
		t.Fatalf("task workspace = %q, want %q", sent.Task.Workspace, conversation.Workspace)
	}
	final, err := core.Engine.WaitForTerminal(context.Background(), sent.Task.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != types.TaskCompleted || final.Result == nil || !strings.Contains(final.Result.Content, "本地读取测试内容") {
		t.Fatalf("final task status=%s result=%+v error=%s", final.Status, final.Result, final.ErrorMessage)
	}
	if final.Plan == nil || len(final.Plan.Steps) != 1 || final.Plan.Steps[0].Tool != "filesystem.read" {
		t.Fatalf("plan = %+v", final.Plan)
	}
	messages, err := core.Chat.ListMessages(sent.UserMessage.ConversationID, 10)
	if err != nil || len(messages) != 2 || messages[1].Role != "assistant" {
		t.Fatalf("messages = %+v err=%v", messages, err)
	}
	notices, err := core.Notifications.List(10)
	if err != nil || len(notices) < 1 || notices[0].TaskID != sent.Task.ID || notices[0].Kind != "success" {
		t.Fatalf("notifications = %+v err=%v", notices, err)
	}
	detail, err := core.Engine.GetTaskDetail(sent.Task.ID)
	if err != nil || len(detail.Executions) != 1 || detail.Executions[0].Status != "succeeded" {
		t.Fatalf("detail = %+v err=%v", detail, err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("offline read task too slow: %s", elapsed)
	}
}

func TestCoreUpdateSettingsRebuildsPolicyAndVoice(t *testing.T) {
	core, _ := newTestCore(t)
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	current, err := core.Settings.Get()
	if err != nil {
		t.Fatal(err)
	}
	extra := t.TempDir()
	next := current
	next.AllowedDirectories = []string{extra}
	next.AutoApproveL2 = true
	next.ASRProvider = "disabled"
	updated, err := core.UpdateSettings(next)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.AutoApproveL2 || len(updated.AllowedDirectories) != 1 {
		t.Fatalf("updated settings = %+v", updated)
	}
	if !core.Security.Policy().AutoApproveL2 {
		t.Fatal("security policy not updated")
	}
	if core.Voice.Config().Mode != "disabled" {
		t.Fatalf("voice mode = %s", core.Voice.Config().Mode)
	}
	persisted, err := core.Settings.Get()
	resolvedExtra, _ := filepath.EvalSymlinks(extra)
	if err != nil || !persisted.AutoApproveL2 || persisted.AllowedDirectories[0] != resolvedExtra {
		t.Fatalf("persisted settings = %+v err=%v", persisted, err)
	}
	// Invalid voice configuration must be rejected before settings are persisted.
	bad := updated
	bad.ASRProvider = "command"
	bad.ASRCommand = "fake-asr"
	bad.ASRArgs = []string{"--no-audio-placeholder"}
	if _, err := core.UpdateSettings(bad); err == nil {
		t.Fatal("invalid command ASR config should fail")
	}
	persisted, _ = core.Settings.Get()
	if persisted.ASRProvider != "disabled" {
		t.Fatalf("failed update changed settings: %+v", persisted)
	}
}

func TestCoreRememberDirectlyCreatesTraceableMemory(t *testing.T) {
	core, _ := newTestCore(t)
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	sent, err := core.Chat.SendMessage(types.MessageInput{Content: "记住：我的主要开发环境是 Windows，后端主要使用 Java 和 Go。"})
	if err != nil {
		t.Fatal(err)
	}
	final, err := core.Engine.WaitForTerminal(context.Background(), sent.Task.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != types.TaskCompleted || final.Result == nil || !strings.Contains(final.Result.Content, "已记住") {
		t.Fatalf("remember task = %+v result=%+v", final, final.Result)
	}
	memories, err := core.Memory.Search(types.MemoryFilter{Query: "Java"})
	if err != nil || len(memories) != 1 || memories[0].SourceID != sent.UserMessage.ConversationID {
		t.Fatalf("memories = %+v err=%v", memories, err)
	}
}

func TestConversationWorkspaceIsolationSelectionAndReset(t *testing.T) {
	core, workspaceRoot := newTestCore(t)
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	first, err := core.Chat.CreateConversation("项目 A")
	if err != nil {
		t.Fatal(err)
	}
	second, err := core.Chat.CreateConversation("项目 B")
	if err != nil {
		t.Fatal(err)
	}
	for _, conv := range []*types.Conversation{first, second} {
		want := filepath.Join(workspaceRoot, conv.ID)
		if conv.Workspace != want || !conv.WorkspaceIsDefault {
			t.Fatalf("conversation %s workspace=%q default=%v, want %q", conv.ID, conv.Workspace, conv.WorkspaceIsDefault, want)
		}
		if info, statErr := os.Stat(conv.Workspace); statErr != nil || !info.IsDir() {
			t.Fatalf("default workspace %s missing: %v", conv.Workspace, statErr)
		}
	}

	if err := os.WriteFile(filepath.Join(first.Workspace, "shared-name.txt"), []byte("first-private-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second.Workspace, "shared-name.txt"), []byte("second-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstSent, err := core.Chat.SendMessage(types.MessageInput{ConversationID: first.ID, Content: "读取文件 shared-name.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if firstSent.Task.Workspace != first.Workspace {
		t.Fatalf("task workspace = %q, want %q", firstSent.Task.Workspace, first.Workspace)
	}
	firstFinal, err := core.Engine.WaitForTerminal(context.Background(), firstSent.Task.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if firstFinal.Status != types.TaskCompleted || firstFinal.Result == nil ||
		!strings.Contains(firstFinal.Result.Content, "first-private-content") ||
		strings.Contains(firstFinal.Result.Content, "second-content") {
		t.Fatalf("first final = %+v", firstFinal)
	}
	siblingRead, err := core.Chat.SendMessage(types.MessageInput{
		ConversationID: second.ID,
		Content:        fmt.Sprintf(`/tool filesystem.read {"path":%q}`, filepath.Join(first.Workspace, "shared-name.txt")),
	})
	if err != nil {
		t.Fatal(err)
	}
	siblingFinal, err := core.Engine.WaitForTerminal(context.Background(), siblingRead.Task.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if siblingFinal.Status != types.TaskFailed || siblingFinal.Result == nil ||
		strings.Contains(siblingFinal.Result.Content, "first-private-content") {
		t.Fatalf("sibling default workspace was readable: %+v", siblingFinal)
	}

	// Selecting a folder outside the managed root authorizes it for this
	// conversation only and affects tasks created afterwards.
	selected := resolvedTempDir(t)
	if err := os.WriteFile(filepath.Join(selected, "selected.txt"), []byte("selected-folder-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	updated, err := core.Chat.SetConversationWorkspace(second.ID, selected)
	if err != nil {
		t.Fatal(err)
	}
	if updated.WorkspaceIsDefault || updated.Workspace != selected {
		t.Fatalf("updated workspace = %+v", updated)
	}
	selectedSent, err := core.Chat.SendMessage(types.MessageInput{ConversationID: second.ID, Content: "读取文件 selected.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if selectedSent.Task.Workspace != selected {
		t.Fatalf("selected task workspace = %q, want %q", selectedSent.Task.Workspace, selected)
	}
	selectedFinal, err := core.Engine.WaitForTerminal(context.Background(), selectedSent.Task.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if selectedFinal.Status != types.TaskCompleted || selectedFinal.Result == nil ||
		!strings.Contains(selectedFinal.Result.Content, "selected-folder-content") {
		t.Fatalf("selected final = %+v", selectedFinal)
	}
	// The other conversation still resolves relative paths in its own folder.
	otherSent, err := core.Chat.SendMessage(types.MessageInput{ConversationID: first.ID, Content: "读取文件 selected.txt"})
	if err != nil {
		t.Fatal(err)
	}
	otherFinal, err := core.Engine.WaitForTerminal(context.Background(), otherSent.Task.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if otherFinal.Status != types.TaskFailed {
		t.Fatalf("first conversation unexpectedly read the selected folder: %+v", otherFinal)
	}

	// Reject unsafe selections, then restore the default folder.
	for _, invalid := range []string{"relative-folder", filepath.Join(selected, "missing"), workspaceRoot, filepath.Dir(workspaceRoot)} {
		if _, err := core.Chat.SetConversationWorkspace(second.ID, invalid); err == nil {
			t.Fatalf("unsafe workspace selection %q was accepted", invalid)
		}
	}
	reset, err := core.Chat.ResetConversationWorkspace(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reset.WorkspaceIsDefault || reset.Workspace != filepath.Join(workspaceRoot, second.ID) {
		t.Fatalf("reset workspace = %+v", reset)
	}
	if info, statErr := os.Stat(reset.Workspace); statErr != nil || !info.IsDir() {
		t.Fatalf("reset default workspace missing: %v", statErr)
	}
}

func TestTaskKeepsWorkspaceSnapshotWhenConversationRebinds(t *testing.T) {
	core, _ := newTestCore(t)
	conversation, err := core.Chat.CreateConversation("快照测试")
	if err != nil {
		t.Fatal(err)
	}
	selected := resolvedTempDir(t)
	if err := os.WriteFile(filepath.Join(selected, "keep.txt"), []byte("snapshot-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat.SetConversationWorkspace(conversation.ID, selected); err != nil {
		t.Fatal(err)
	}
	taskObj, err := core.Engine.CreateTask(task.CreateTaskInput{
		Title: "读取文件", Description: "读取文件 keep.txt", Source: "chat",
		ConversationID: conversation.ID, TaskType: "chat",
	})
	if err != nil {
		t.Fatal(err)
	}
	if taskObj.Workspace != selected {
		t.Fatalf("task workspace = %q, want %q", taskObj.Workspace, selected)
	}
	if _, err := core.Chat.ResetConversationWorkspace(conversation.ID); err != nil {
		t.Fatal(err)
	}
	if err := core.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	final, err := core.Engine.WaitForTerminal(context.Background(), taskObj.ID, 4*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != types.TaskCompleted || final.Result == nil || !strings.Contains(final.Result.Content, "snapshot-content") {
		t.Fatalf("snapshot task final = %+v", final)
	}
	stored, err := core.Engine.GetTask(taskObj.ID)
	if err != nil || stored.Workspace != selected {
		t.Fatalf("stored workspace = %+v err=%v", stored, err)
	}
}

func TestSendMessageRejectsUnavailableWorkspaceWithoutPersistingMessage(t *testing.T) {
	core, _ := newTestCore(t)
	conversation, err := core.Chat.CreateConversation("失效工作区")
	if err != nil {
		t.Fatal(err)
	}
	selected := resolvedTempDir(t)
	if _, err := core.Chat.SetConversationWorkspace(conversation.ID, selected); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(selected); err != nil {
		t.Fatal(err)
	}
	beforeMessages, err := core.Chat.ListMessages(conversation.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	beforeTasks, err := core.Engine.ListTasks(100, nil, conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Chat.SendMessage(types.MessageInput{ConversationID: conversation.ID, Content: "读取文件 note.txt"}); err == nil {
		t.Fatal("send with a deleted workspace should fail")
	}
	afterMessages, err := core.Chat.ListMessages(conversation.ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	afterTasks, err := core.Engine.ListTasks(100, nil, conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterMessages) != len(beforeMessages) {
		t.Fatalf("failed send persisted a user message: before=%d after=%d", len(beforeMessages), len(afterMessages))
	}
	if len(afterTasks) != len(beforeTasks) {
		t.Fatalf("failed send created a task: before=%d after=%d", len(beforeTasks), len(afterTasks))
	}
}
