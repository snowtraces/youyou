package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/internal/workspace"
	"github.com/snowtraces/youyou/pkg/types"
)

type directPlanner struct{}

func (directPlanner) Plan(_ context.Context, req task.PlanRequest) (*task.PlanOutcome, error) {
	return &task.PlanOutcome{DirectResponse: "回复：" + req.Task.Description}, nil
}
func (directPlanner) Finalize(context.Context, task.FinalizeRequest) (string, error) { return "", nil }

func newChatHarness(t *testing.T) (*ChatService, *task.Engine, *storage.Store, string) {
	t.Helper()
	root := t.TempDir()
	workspaces, err := workspace.New(filepath.Join(root, "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(filepath.Join(root, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	sec, err := security.NewService(security.Policy{Workspace: workspaces.Root()})
	if err != nil {
		t.Fatal(err)
	}
	bus := event.NewBus()
	engine := task.NewEngine(store, tool.NewRegistry(), sec, bus, directPlanner{}, nil, task.DefaultConfig(), workspaces)
	if err := engine.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = engine.Stop(ctx)
		_ = store.Close()
	})
	return NewChatService(store, engine, bus, workspaces), engine, store, workspaces.Root()
}

func TestSendMessageCreatesTaskAndAssistantReply(t *testing.T) {
	chat, engine, _, workspaceRoot := newChatHarness(t)
	result, err := chat.SendMessage(types.MessageInput{Content: "你好 YOUYOU"})
	if err != nil {
		t.Fatal(err)
	}
	if result.UserMessage.Role != "user" || result.UserMessage.TaskID != result.Task.ID || result.Task.Status != types.TaskPending {
		t.Fatalf("send result = %+v", result)
	}
	conversationID := result.UserMessage.ConversationID
	if conversationID == "" {
		t.Fatal("conversation was not created")
	}
	if result.Task.Workspace != filepath.Join(workspaceRoot, conversationID) {
		t.Fatalf("task workspace = %q, want default folder for %s", result.Task.Workspace, conversationID)
	}
	final, err := engine.WaitForTerminal(context.Background(), result.Task.ID, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != types.TaskCompleted || final.Result == nil || final.Result.Content != "回复：你好 YOUYOU" {
		t.Fatalf("final task = %+v result=%+v", final, final.Result)
	}
	conversation, err := chat.GetConversation(conversationID)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Title != "你好 YOUYOU" || conversation.MessageCount != 2 || conversation.LastMessage != "回复：你好 YOUYOU" {
		t.Fatalf("conversation = %+v", conversation)
	}
	messages, err := chat.ListMessages(conversationID, 20)
	if err != nil || len(messages) != 2 {
		t.Fatalf("messages = %+v err=%v", messages, err)
	}
	if messages[0].Role != "user" || messages[1].Role != "assistant" || messages[1].TaskID != result.Task.ID {
		t.Fatalf("message roles/task = %+v", messages)
	}
}

func TestConversationHistoryRenamePinDeleteAndSearch(t *testing.T) {
	chat, engine, _, _ := newChatHarness(t)
	conv, err := chat.CreateConversation("")
	if err != nil || conv.Title != "新对话" {
		t.Fatalf("create = %+v err=%v", conv, err)
	}
	first, err := chat.SendMessage(types.MessageInput{ConversationID: conv.ID, Content: "第一个项目的构建记录"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.WaitForTerminal(context.Background(), first.Task.ID, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	updated, err := chat.UpdateConversation(conv.ID, "构建讨论", true)
	if err != nil || updated.Title != "构建讨论" || !updated.Pinned {
		t.Fatalf("update = %+v err=%v", updated, err)
	}
	second, err := chat.SendMessage(types.MessageInput{ConversationID: conv.ID, Content: "继续分析问题"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.WaitForTerminal(context.Background(), second.Task.ID, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	results, err := chat.SearchMessages("构建记录", 10)
	if err != nil || len(results) == 0 || !strings.Contains(results[0].Content, "构建记录") {
		t.Fatalf("search = %+v err=%v", results, err)
	}
	taskFromMessage, err := chat.CreateTaskFromMessage(first.UserMessage.ID)
	if err != nil || taskFromMessage.ID != first.Task.ID {
		t.Fatalf("existing task link = %+v err=%v", taskFromMessage, err)
	}
	if err := chat.DeleteConversation(conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := chat.GetConversation(conv.ID); err == nil {
		t.Fatal("deleted conversation still exists")
	}
	// Deleting chat history must not delete or stop the already-created task.
	if _, err := engine.GetTask(first.Task.ID); err != nil {
		t.Fatalf("task should survive conversation deletion: %v", err)
	}
}
