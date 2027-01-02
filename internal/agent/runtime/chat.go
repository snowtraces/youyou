// Package runtime implements the conversation-facing Agent Runtime facade.
// Conversations and tasks are decoupled: sending a message persists a message
// and a durable Task, while execution happens independently in the Task Engine.
package runtime

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/internal/workspace"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

type TaskEngine interface {
	CreateTask(input task.CreateTaskInput) (*types.Task, error)
	GetTask(id string) (*types.Task, error)
}

type ChatService struct {
	store      *storage.Store
	engine     TaskEngine
	bus        *event.Bus
	workspaces *workspace.Manager
}

func NewChatService(store *storage.Store, engine TaskEngine, bus *event.Bus, workspaces *workspace.Manager) *ChatService {
	return &ChatService{store: store, engine: engine, bus: bus, workspaces: workspaces}
}

func (s *ChatService) ListConversations(limit int) ([]types.Conversation, error) {
	conversations, err := s.store.ListConversations(limit)
	if err != nil {
		return nil, err
	}
	for i := range conversations {
		if _, err := s.hydrateConversation(&conversations[i]); err != nil {
			return nil, err
		}
	}
	return conversations, nil
}

func (s *ChatService) CreateConversation(title string) (*types.Conversation, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "新对话"
	}
	if utf8.RuneCountInString(title) > 80 {
		title = string([]rune(title)[:80])
	}
	now := types.NowMS()
	id := types.NewID("conv")
	workspacePath, err := s.workspaces.EnsureDefault(id)
	if err != nil {
		return nil, err
	}
	conversation := &types.Conversation{
		ID: id, Title: title, Workspace: workspacePath, WorkspaceIsDefault: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.CreateConversation(conversation); err != nil {
		return nil, err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeConversationCreated, "", conversation.ID, map[string]any{"conversation": conversation}))
	}
	return conversation, nil
}

func (s *ChatService) GetConversation(id string) (*types.Conversation, error) {
	conversation, err := s.store.GetConversation(id)
	if err != nil {
		return nil, err
	}
	return s.hydrateConversation(conversation)
}

func (s *ChatService) UpdateConversation(id, title string, pinned bool) (*types.Conversation, error) {
	conversation, err := s.GetConversation(id)
	if err != nil {
		return nil, err
	}
	title = strings.TrimSpace(title)
	if title != "" {
		if utf8.RuneCountInString(title) > 80 {
			title = string([]rune(title)[:80])
		}
		conversation.Title = title
	}
	conversation.Pinned = pinned
	conversation.UpdatedAt = types.NowMS()
	if err := s.store.UpdateConversation(conversation); err != nil {
		return nil, err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeConversationUpdated, "", id, map[string]any{"conversation": conversation}))
	}
	return s.GetConversation(id)
}

// SetConversationWorkspace binds an existing folder to a conversation. Future
// tasks snapshot this path; tasks that already exist keep their old workspace.
func (s *ChatService) SetConversationWorkspace(id, rawPath string) (*types.Conversation, error) {
	if _, err := s.store.GetConversation(id); err != nil {
		return nil, err
	}
	selected, err := s.workspaces.ValidateSelection(rawPath)
	if err != nil {
		return nil, err
	}
	if err := s.store.SetConversationWorkspace(id, selected, true); err != nil {
		return nil, err
	}
	return s.publishConversationUpdate(id)
}

// ResetConversationWorkspace re-binds the managed default folder
// (<root>/<conversation id>) and recreates it when the user removed it.
func (s *ChatService) ResetConversationWorkspace(id string) (*types.Conversation, error) {
	if _, err := s.store.GetConversation(id); err != nil {
		return nil, err
	}
	workspacePath, err := s.workspaces.EnsureDefault(id)
	if err != nil {
		return nil, err
	}
	if err := s.store.SetConversationWorkspace(id, workspacePath, false); err != nil {
		return nil, err
	}
	return s.publishConversationUpdate(id)
}

func (s *ChatService) publishConversationUpdate(id string) (*types.Conversation, error) {
	conversation, err := s.GetConversation(id)
	if err != nil {
		return nil, err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeConversationUpdated, "", id, map[string]any{"conversation": conversation}))
	}
	return conversation, nil
}

func (s *ChatService) hydrateConversation(conversation *types.Conversation) (*types.Conversation, error) {
	if conversation == nil {
		return nil, errors.New("会话不存在")
	}
	if strings.TrimSpace(conversation.Workspace) != "" && !conversation.WorkspaceIsDefault {
		return conversation, nil
	}
	expected, err := s.workspaces.Default(conversation.ID)
	if err != nil {
		return nil, err
	}
	if conversation.WorkspaceIsDefault && conversation.Workspace == expected {
		return conversation, nil
	}
	workspacePath, err := s.workspaces.EnsureDefault(conversation.ID)
	if err != nil {
		return nil, err
	}
	if conversation.Workspace != workspacePath || !conversation.WorkspaceIsDefault {
		if err := s.store.SetConversationWorkspace(conversation.ID, workspacePath, false); err != nil {
			return nil, err
		}
		conversation.Workspace = workspacePath
		conversation.WorkspaceIsDefault = true
	}
	return conversation, nil
}

func (s *ChatService) DeleteConversation(id string) error {
	if err := s.store.DeleteConversation(id); err != nil {
		return err
	}
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeConversationDeleted, "", id, map[string]any{"conversation_id": id}))
	}
	return nil
}

func (s *ChatService) ListMessages(conversationID string, limit int) ([]types.Message, error) {
	if _, err := s.store.GetConversation(conversationID); err != nil {
		return nil, err
	}
	return s.store.ListMessages(conversationID, limit)
}

func (s *ChatService) SearchMessages(query string, limit int) ([]types.Message, error) {
	return s.store.SearchMessages(query, limit)
}

func (s *ChatService) SendMessage(input types.MessageInput) (*types.SendMessageResult, error) {
	content := strings.TrimSpace(input.Content)
	if content == "" {
		return nil, errors.New("消息内容不能为空")
	}
	if utf8.RuneCountInString(content) > 20000 {
		return nil, errors.New("消息内容过长（最多 20000 个字符）")
	}
	var conversation *types.Conversation
	var err error
	if strings.TrimSpace(input.ConversationID) == "" {
		conversation, err = s.CreateConversation("")
	} else {
		conversation, err = s.GetConversation(input.ConversationID)
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.workspaces.ValidateBound(conversation.Workspace); err != nil {
		return nil, fmt.Errorf("会话工作区不可用，请在对话页重新选择文件夹：%w", err)
	}
	now := types.NowMS()
	userMessage := &types.Message{
		ID: types.NewID("msg"), ConversationID: conversation.ID, Role: "user", Content: content, CreatedAt: now,
	}
	if err := s.store.CreateMessage(userMessage); err != nil {
		return nil, err
	}
	if conversation.Title == "新对话" {
		title := titleFromContent(content)
		conversation.Title = title
		conversation.UpdatedAt = now
		_ = s.store.UpdateConversation(conversation)
		if s.bus != nil {
			s.bus.Publish(events.New(events.TypeConversationUpdated, "", conversation.ID, map[string]any{"conversation": conversation}))
		}
	}
	taskObj, err := s.engine.CreateTask(task.CreateTaskInput{
		Title: titleFromContent(content), Description: content, Source: "chat",
		ConversationID: conversation.ID, TaskType: "chat",
	})
	if err != nil {
		return nil, err
	}
	if err := s.store.AttachMessageToTask(userMessage.ID, taskObj.ID); err != nil {
		return nil, err
	}
	userMessage.TaskID = taskObj.ID
	if s.bus != nil {
		s.bus.Publish(events.New(events.TypeMessageCreated, taskObj.ID, conversation.ID, map[string]any{"message": userMessage}))
	}
	return &types.SendMessageResult{UserMessage: *userMessage, Task: *taskObj}, nil
}

// CreateTaskFromMessage converts a historical message into an independent
// durable task. If a message already has a task, that task is returned.
func (s *ChatService) CreateTaskFromMessage(messageID string) (*types.Task, error) {
	message, err := s.store.GetMessage(messageID)
	if err != nil {
		return nil, err
	}
	if message.TaskID != "" {
		return s.engine.GetTask(message.TaskID)
	}
	taskObj, err := s.engine.CreateTask(task.CreateTaskInput{
		Title: titleFromContent(message.Content), Description: message.Content,
		Source: "conversation", ConversationID: message.ConversationID, TaskType: "conversation",
	})
	if err != nil {
		return nil, err
	}
	if err := s.store.AttachMessageToTask(message.ID, taskObj.ID); err != nil {
		return nil, err
	}
	return taskObj, nil
}

func titleFromContent(content string) string {
	compact := strings.Join(strings.Fields(strings.TrimSpace(content)), " ")
	runes := []rune(compact)
	if len(runes) == 0 {
		return "新对话"
	}
	if len(runes) <= 36 {
		return compact
	}
	return string(runes[:36]) + "…"
}
