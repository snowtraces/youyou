// Package api is the transport-agnostic application service consumed by Wails 3
// bindings and, in the future, the authenticated remote HTTP/WebSocket gateway.
// It never touches SQLite directly; every operation goes through the Core
// services and therefore through the same policy and event paths as the Agent.
package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/snowtraces/youyou/internal/app"
	cuapolicy "github.com/snowtraces/youyou/internal/cua/policy"
	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/settings"
	"github.com/snowtraces/youyou/internal/task"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/internal/voice"
	"github.com/snowtraces/youyou/pkg/types"
)

type Service struct {
	core          *app.Core
	pickDirectory func(initialDir string) (string, error)
	openPath      func(path string, reveal bool) error
}

func NewService(core *app.Core) *Service {
	return &Service{core: core}
}

// NewServiceWithDirectoryPicker wires the desktop folder dialog while keeping
// the picker callback out of the public binding surface. Headless/agent builds
// use NewService and bind workspace paths directly instead.
func NewServiceWithDirectoryPicker(core *app.Core, picker func(initialDir string) (string, error)) *Service {
	return &Service{core: core, pickDirectory: picker}
}

func NewServiceWithDesktopActions(
	core *app.Core,
	picker func(initialDir string) (string, error),
	openPath func(path string, reveal bool) error,
) *Service {
	return &Service{core: core, pickDirectory: picker, openPath: openPath}
}

func (s *Service) requireCore() error {
	if s == nil || s.core == nil {
		return errors.New("application core is not available")
	}
	return nil
}

func (s *Service) Dashboard() (*types.DashboardSnapshot, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	conversations, err := s.core.Chat.ListConversations(100)
	if err != nil {
		return nil, err
	}
	tasks, err := s.core.Engine.ListTasks(200, nil, "")
	if err != nil {
		return nil, err
	}
	memories, err := s.core.Memory.ListActive(100)
	if err != nil {
		return nil, err
	}
	jobs, err := s.core.Scheduler.ListJobs()
	if err != nil {
		return nil, err
	}
	approvals, err := s.core.Engine.ListApprovals("", 100)
	if err != nil {
		return nil, err
	}
	models, err := s.core.Models.List()
	if err != nil {
		return nil, err
	}
	settings, err := s.core.Settings.Get()
	if err != nil {
		return nil, err
	}
	notices, err := s.core.Notifications.List(100)
	if err != nil {
		return nil, err
	}
	return &types.DashboardSnapshot{
		Health: s.core.Health(), Conversations: conversations, Tasks: tasks, Memories: memories,
		Schedules: jobs, Tools: s.core.Registry.List(), Approvals: approvals, Models: models,
		Settings: settings, Notifications: notices,
	}, nil
}

func (s *Service) Health() (*types.HealthStatus, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	health := s.core.Health()
	return &health, nil
}

// ---- Conversation centre -------------------------------------------------

func (s *Service) ListConversations(limit int) ([]types.Conversation, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.ListConversations(limit)
}

func (s *Service) CreateConversation(title string) (*types.Conversation, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.CreateConversation(title)
}

func (s *Service) GetConversation(id string) (*types.Conversation, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.GetConversation(id)
}

func (s *Service) UpdateConversation(id, title string, pinned bool) (*types.Conversation, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.UpdateConversation(id, title, pinned)
}

func (s *Service) DeleteConversation(id string) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	if err := s.core.Chat.DeleteConversation(id); err != nil {
		return err
	}
	s.core.RevokeCUAConversation(id)
	return nil
}

// PickWorkspaceFolder opens the desktop folder picker and returns the selected
// absolute path. An empty string means the user cancelled.
func (s *Service) PickWorkspaceFolder(initialDir string) (string, error) {
	if err := s.requireCore(); err != nil {
		return "", err
	}
	if s.pickDirectory == nil {
		return "", errors.New("当前运行模式不支持图形化文件夹选择，请直接指定文件夹路径")
	}
	return s.pickDirectory(initialDir)
}

// SetConversationWorkspace binds an existing folder to the conversation. It
// affects tasks created afterwards; existing tasks keep their workspace snapshot.
func (s *Service) SetConversationWorkspace(id, workspace string) (*types.Conversation, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.SetConversationWorkspace(id, workspace)
}

// ResetConversationWorkspace returns a conversation to its managed default
// folder: <workspace root>/<conversation id>.
func (s *Service) ResetConversationWorkspace(id string) (*types.Conversation, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.ResetConversationWorkspace(id)
}

func (s *Service) ListMessages(conversationID string, limit int) ([]types.Message, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.ListMessages(conversationID, limit)
}

func (s *Service) SendMessage(input types.MessageInput) (*types.SendMessageResult, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.SendMessage(input)
}

func (s *Service) CreateTaskFromMessage(messageID string) (*types.Task, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.CreateTaskFromMessage(messageID)
}

func (s *Service) SearchMessages(query string, limit int) ([]types.Message, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Chat.SearchMessages(query, limit)
}

// ---- Tasks and approvals -------------------------------------------------

func (s *Service) CreateTask(input types.TaskCreateInput) (*types.Task, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Engine.CreateTask(task.CreateTaskInput{
		Title: input.Title, Description: input.Description, Source: input.Source,
		ConversationID: input.ConversationID, TaskType: input.TaskType, ModelConfigID: input.ModelConfigID,
	})
}

func parseStatuses(raw string) ([]types.TaskStatus, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "all" {
		return nil, nil
	}
	if raw == "active" {
		return []types.TaskStatus{
			types.TaskPending, types.TaskPlanning, types.TaskRunning, types.TaskWaitingApproval,
			types.TaskWaitingInput, types.TaskPaused, types.TaskRetrying,
		}, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]types.TaskStatus, 0, len(parts))
	valid := map[string]bool{
		"PENDING": true, "PLANNING": true, "RUNNING": true, "WAITING_APPROVAL": true,
		"WAITING_INPUT": true, "PAUSED": true, "RETRYING": true, "COMPLETED": true,
		"FAILED": true, "CANCELLED": true,
	}
	for _, part := range parts {
		part = strings.ToUpper(strings.TrimSpace(part))
		if part == "" {
			continue
		}
		if !valid[part] {
			return nil, fmt.Errorf("未知任务状态 %q", part)
		}
		out = append(out, types.TaskStatus(part))
	}
	return out, nil
}

func (s *Service) ListTasks(limit int, status string, conversationID string) ([]types.Task, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	statuses, err := parseStatuses(status)
	if err != nil {
		return nil, err
	}
	return s.core.Engine.ListTasks(limit, statuses, conversationID)
}

func (s *Service) GetTaskDetail(id string) (*types.TaskDetail, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	detail, err := s.core.Engine.GetTaskDetail(id)
	if err != nil {
		return nil, err
	}
	detail.GeneratedFiles, err = taskGeneratedFiles(detail, s.core.Security.Policy())
	if err != nil {
		return nil, err
	}
	return detail, nil
}

// OpenTaskGeneratedFile opens a file produced by a successful filesystem.write
// execution, or reveals it in the containing folder when reveal is true.
func (s *Service) OpenTaskGeneratedFile(taskID, path string, reveal bool) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	if s.openPath == nil {
		return errors.New("当前运行模式不支持打开桌面文件")
	}
	_, resolvedPath, _, _, err := s.resolveAllowedTaskGeneratedFile(taskID, path)
	if err != nil {
		return err
	}
	return s.openPath(resolvedPath, reveal)
}

func executionGeneratedPath(execution types.ToolExecution) string {
	if execution.ToolName != tool.FilesystemWrite || !strings.EqualFold(execution.Status, "succeeded") && !strings.EqualFold(execution.Status, "completed") {
		return ""
	}
	if output, ok := execution.Output.(*types.ToolResult); ok && output != nil && output.Data != nil {
		if path, ok := output.Data["path"].(string); ok && strings.TrimSpace(path) != "" {
			return path
		}
	}
	if output, ok := execution.Output.(map[string]any); ok {
		if data, ok := output["data"].(map[string]any); ok {
			if path, ok := data["path"].(string); ok && strings.TrimSpace(path) != "" {
				return path
			}
		}
		if path, ok := output["path"].(string); ok && strings.TrimSpace(path) != "" {
			return path
		}
	}
	path, _ := execution.Input["path"].(string)
	return strings.TrimSpace(path)
}

func samePath(left, right string) bool {
	leftAbs, leftErr := filepath.Abs(filepath.Clean(left))
	rightAbs, rightErr := filepath.Abs(filepath.Clean(right))
	if leftErr != nil || rightErr != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(leftAbs, rightAbs)
	}
	return leftAbs == rightAbs
}

func taskAllowedRoots(taskWorkspace string, policy security.Policy) []string {
	roots := append([]string(nil), policy.AllowedDirectories...)
	roots = append(roots, policy.Workspace, taskWorkspace)
	return roots
}

func withinAnyPath(path string, roots []string) bool {
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(absRoot), filepath.Clean(path))
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (s *Service) CancelTask(id string) (*types.Task, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Engine.CancelTask(id)
}

func (s *Service) PauseTask(id string) (*types.Task, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Engine.PauseTask(id)
}

func (s *Service) ResumeTask(id string) (*types.Task, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Engine.ResumeTask(id)
}

func (s *Service) ListApprovals(status string, limit int) ([]types.Approval, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Engine.ListApprovals(status, limit)
}

func (s *Service) DecideApproval(decision types.ApprovalDecision) (*types.Approval, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Engine.ApproveApproval(decision)
}

// ---- Memory --------------------------------------------------------------

func (s *Service) ListMemories(filter types.MemoryFilter) ([]types.Memory, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Memory.Search(filter)
}

func (s *Service) CreateMemory(input types.MemoryInput) (*types.Memory, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Memory.Create(input)
}

func (s *Service) UpdateMemory(input types.MemoryInput) (*types.Memory, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Memory.Update(input)
}

func (s *Service) DeleteMemory(id string) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	return s.core.Memory.Delete(id)
}

// GetMemoryForest returns the hierarchical memory tree (profile card, topic
// cards, fact leaves) plus legacy flat task/session records.
func (s *Service) GetMemoryForest() (*types.MemoryForest, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Memory.Forest()
}

// UpdateMemoryNode archives/unarchives or pins/unpins a derived summary card.
func (s *Service) UpdateMemoryNode(nodeID, status string, pinned bool) (*types.MemoryNode, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Memory.UpdateNodeState(nodeID, status, pinned)
}

// RebuildMemoryNode clears a manual lock and schedules a fresh summary roll-up.
func (s *Service) RebuildMemoryNode(nodeID string) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	if err := s.core.Memory.RebuildNode(nodeID); err != nil {
		return err
	}
	if s.core.MemoryAuto != nil {
		s.core.MemoryAuto.Wake()
	}
	return nil
}

// ---- Scheduler -----------------------------------------------------------

func (s *Service) ListSchedules() ([]types.ScheduleJob, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Scheduler.ListJobs()
}

func (s *Service) SaveSchedule(input types.ScheduleInput) (*types.ScheduleJob, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.ID) == "" {
		return s.core.Scheduler.CreateJob(input)
	}
	return s.core.Scheduler.UpdateJob(input)
}

func (s *Service) DeleteSchedule(id string) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	return s.core.Scheduler.DeleteJob(id)
}

func (s *Service) SetScheduleEnabled(id string, enabled bool) (*types.ScheduleJob, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Scheduler.SetEnabled(id, enabled)
}

func (s *Service) ListScheduleRuns(jobID string, limit int) ([]types.ScheduleRun, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Scheduler.ListRuns(jobID, limit)
}

func (s *Service) RunScheduleNow(jobID string) (*types.ScheduleRun, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Scheduler.RunNow(jobID)
}

// ---- Tools, models, settings, notifications ------------------------------

func (s *Service) ListTools() ([]types.ToolDefinition, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Registry.List(), nil
}

func (s *Service) SetToolEnabled(name string, enabled bool) ([]types.ToolDefinition, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	if _, err := s.core.Registry.Get(name); err != nil {
		return nil, err
	}
	if err := s.core.Registry.SetEnabled(name, enabled); err != nil {
		return nil, err
	}
	cfg := types.ToolConfig{Name: name, Enabled: enabled, Config: map[string]any{}}
	if existing, err := s.core.Store.GetToolConfig(name); err == nil {
		cfg.Config = existing.Config
	}
	if err := s.core.Store.UpsertToolConfig(&cfg); err != nil {
		return nil, err
	}
	return s.core.Registry.List(), nil
}

func (s *Service) ListModels() ([]types.ModelConfig, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Models.List()
}

func (s *Service) SaveModel(input types.ModelConfigInput) (*types.ModelConfig, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Models.Save(input)
}

func (s *Service) DeleteModel(id string) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	return s.core.Models.Delete(id)
}

func (s *Service) SetDefaultModel(id string) (*types.ModelConfig, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Models.SetDefault(id)
}

// TestModel performs one small completion against the configured endpoint. It
// returns model text only; credentials never cross the binding boundary.
func (s *Service) TestModel(id string) (string, error) {
	if err := s.requireCore(); err != nil {
		return "", err
	}
	cfg, err := s.core.Models.Get(id)
	if err != nil {
		return "", err
	}
	provider, err := s.core.Models.Provider(cfg)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	temp := cfg.Temperature
	maxTokens := 64
	if cfg.MaxTokens < maxTokens {
		maxTokens = cfg.MaxTokens
	}
	response, err := provider.Chat(ctx, model.ChatRequest{
		Model: cfg.Model, Temperature: &temp, MaxTokens: maxTokens,
		Messages: []model.Message{{Role: model.RoleUser, Content: "Reply with OK."}},
	})
	if err != nil {
		return "", err
	}
	return response.Content, nil
}

func (s *Service) GetSettings() (types.AppSettings, error) {
	if err := s.requireCore(); err != nil {
		return types.AppSettings{}, err
	}
	return s.core.Settings.Get()
}

func (s *Service) SaveSettings(input types.AppSettings) (types.AppSettings, error) {
	if err := s.requireCore(); err != nil {
		return types.AppSettings{}, err
	}
	return s.core.UpdateSettings(input)
}

func (s *Service) DetectLocalProxies() ([]types.DetectedProxy, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return settings.DetectLocalProxies(), nil
}

func (s *Service) ListNotifications(limit int) ([]types.Notification, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Notifications.List(limit)
}

func (s *Service) MarkNotificationRead(id string) error {
	if err := s.requireCore(); err != nil {
		return err
	}
	return s.core.Notifications.MarkRead(id)
}

func (s *Service) ListDevices() ([]types.Device, error) {
	if err := s.requireCore(); err != nil {
		return nil, err
	}
	return s.core.Store.ListDevices()
}

// ---- Voice ---------------------------------------------------------------

func (s *Service) VoiceStatus() (voice.Status, error) {
	if err := s.requireCore(); err != nil {
		return voice.Status{}, err
	}
	return s.core.Voice.Status(), nil
}

// PrepareVoice starts local SenseVoice resource verification/download in the
// background. Progress arrives as `voice.progress` / `voice.assets` events.
func (s *Service) PrepareVoice() (bool, error) {
	if err := s.requireCore(); err != nil {
		return false, err
	}
	return s.core.PrepareVoiceAsync(), nil
}

func (s *Service) TranscribeAudio(audioBase64 string) (string, error) {
	if err := s.requireCore(); err != nil {
		return "", err
	}
	if len(audioBase64) > 45*1024*1024 {
		return "", errors.New("录音过长，请分段输入")
	}
	audio, err := base64.StdEncoding.DecodeString(audioBase64)
	if err != nil || len(audio) < 44 {
		return "", errors.New("录音数据无效")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return s.core.TranscribeWAV(ctx, audio)
}

// Workspace exposes the workspace root for user-facing hints.
func (s *Service) Workspace() (string, error) {
	if err := s.requireCore(); err != nil {
		return "", err
	}
	return s.core.Cfg.WorkspaceRoot, nil
}

// ---- Computer Use --------------------------------------------------------

// GetCUAStatus returns Computer Use enablement, emergency stop state, and active app grants.
func (s *Service) GetCUAStatus() (app.CUAStatus, error) {
	if err := s.requireCore(); err != nil {
		return app.CUAStatus{}, err
	}
	return s.core.CUAStatus(), nil
}

// SetCUAEmergencyStop toggles the global Computer Use kill switch.
func (s *Service) SetCUAEmergencyStop(active bool, reason string) (cuapolicy.EmergencyState, error) {
	if err := s.requireCore(); err != nil {
		return cuapolicy.EmergencyState{}, err
	}
	return s.core.SetCUAEmergencyStop(active, reason), nil
}

// GrantCUAApp records a task-scoped one-time authorization for a target desktop app.
func (s *Service) GrantCUAApp(taskID string, target cuapolicy.Target) (cuapolicy.Grant, error) {
	if err := s.requireCore(); err != nil {
		return cuapolicy.Grant{}, err
	}
	return s.core.GrantCUAApp(taskID, target)
}

// RevokeCUAGrant revokes a task-scoped Computer Use app grant.
func (s *Service) RevokeCUAGrant(taskID, scope string) (bool, error) {
	if err := s.requireCore(); err != nil {
		return false, err
	}
	return s.core.RevokeCUAGrant(taskID, scope), nil
}
