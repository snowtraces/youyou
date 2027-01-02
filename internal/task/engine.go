// Package task implements the durable task state machine, worker loop,
// approval gate, checkpoints and crash recovery.
package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	event "github.com/snowtraces/youyou/internal/bus"
	"github.com/snowtraces/youyou/internal/security"
	"github.com/snowtraces/youyou/internal/storage"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/internal/workspace"
	"github.com/snowtraces/youyou/pkg/events"
	"github.com/snowtraces/youyou/pkg/types"
)

type Config struct {
	MaxConcurrentTasks    int
	MaxTaskSteps          int
	MaxRetries            int
	MaxAIRepairRounds     int
	MaxTotalRepairRounds  int
	MaxContinuationRounds int
	RetryDelay            time.Duration
	PollInterval          time.Duration
}

func DefaultConfig() Config {
	return Config{
		MaxConcurrentTasks:    2,
		MaxTaskSteps:          20,
		MaxRetries:            1,
		MaxAIRepairRounds:     2,
		MaxTotalRepairRounds:  6,
		MaxContinuationRounds: 6,
		RetryDelay:            350 * time.Millisecond,
		PollInterval:          200 * time.Millisecond,
	}
}

type PlanRequest struct {
	Task     *types.Task
	Messages []types.Message
	MaxSteps int
}

type PlanOutcome struct {
	Plan           *types.Plan
	DirectResponse string
}

type FinalizeRequest struct {
	Task               *types.Task
	Steps              []types.TaskStep
	DeliverableState   *DeliverableState
	ContinuationReason string
}

// DeliverableState is a snapshot of the real artifact on disk, not a claim
// copied from a tool's success flag. It is handed to the continuation planner
// and the finalizer so they judge what was actually produced.
type DeliverableState struct {
	Path          string   `json:"path"`
	Exists        bool     `json:"exists"`
	Bytes         int64    `json:"bytes,omitempty"`
	Content       string   `json:"content,omitempty"`
	Truncated     bool     `json:"truncated,omitempty"`
	ScanTruncated bool     `json:"scan_truncated,omitempty"`
	Error         string   `json:"error,omitempty"`
	Placeholders  []string `json:"placeholder_markers,omitempty"`
}

// ContinueRequest asks the planner what to do after the current plan has been
// executed. Tool outputs are included so a research step and the writing step
// do not have to happen in the same pre-computed batch.
type ContinueRequest struct {
	Task             *types.Task
	Messages         []types.Message
	Steps            []types.TaskStep
	DeliverableState *DeliverableState
	Round            int
	MaxRounds        int
	MaxSteps         int
	DisabledTools    []string
	ForceDeliverable bool
}

// ContinuationPlanner is optional so deterministic/offline planners and test
// doubles do not need to implement it. The model-backed planner implements it
// to inspect evidence and either add follow-up steps or finish.
type ContinuationPlanner interface {
	Continue(ctx context.Context, req ContinueRequest) (*PlanOutcome, error)
}

type FailureAnalysisRequest struct {
	Task            *types.Task
	FailedStep      types.TaskStep
	Error           string
	PreviousFailure string
	CompletedSteps  []types.TaskStep
	RemainingSteps  []types.TaskStep
	SupersededSteps []types.PlanStep
	Messages        []types.Message
	RepairRound     int
	MaxRepairRounds int
	DisabledTools   []string
}

type FailureReconcileRequest struct {
	Task            *types.Task
	FailureError    string
	CompletedSteps  []types.TaskStep
	RemainingSteps  []types.PlanStep
	Messages        []types.Message
	RepairRound     int
	MaxRepairRounds int
	DisabledTools   []string
}

type FailureReconcileOutcome struct {
	KeepRemaining bool
	Reason        string
	Plan          *types.Plan
}

type FailureAnalyzer interface {
	Repair(ctx context.Context, req FailureAnalysisRequest) (*PlanOutcome, error)
	Reconcile(ctx context.Context, req FailureReconcileRequest) (*FailureReconcileOutcome, error)
}

// Planner is implemented by the agent planner package. Keeping it as an
// interface prevents the task engine from depending on any model provider.
type Planner interface {
	Plan(ctx context.Context, req PlanRequest) (*PlanOutcome, error)
	Finalize(ctx context.Context, req FinalizeRequest) (string, error)
}

type CreateTaskInput struct {
	Title          string `json:"title"`
	Description    string `json:"description"`
	Source         string `json:"source"`
	ConversationID string `json:"conversation_id,omitempty"`
	TaskType       string `json:"task_type,omitempty"`
	ModelConfigID  string `json:"model_config_id,omitempty"`
}

type activeRun struct {
	cancel context.CancelFunc
}

type Engine struct {
	store      *storage.Store
	registry   *tool.Registry
	security   *security.Service
	workspaces *workspace.Manager
	bus        *event.Bus
	planner    Planner
	cfg        Config
	logger     *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}

	mu       sync.Mutex
	active   map[string]*activeRun
	stopping bool
	started  bool
	stopped  bool
	wg       sync.WaitGroup

	notifierMu      sync.RWMutex
	notifier        func(task *types.Task, result *types.TaskResult)
	approvalGrantMu sync.RWMutex
	approvalGrant   func(taskID, toolName string, input json.RawMessage) error
	// finalizeMu keeps the brief terminal transition together with its
	// post-finish writes (assistant message/notification). WaitForTerminal uses
	// a read lock so tests and CLI callers never observe a half-finalized task.
	finalizeMu sync.RWMutex
	now        func() time.Time
	startedAt  int64
	activeN    atomic.Int32
}

func NewEngine(store *storage.Store, registry *tool.Registry, sec *security.Service, bus *event.Bus, planner Planner, logger *slog.Logger, cfg Config, workspaces *workspace.Manager) *Engine {
	defaults := DefaultConfig()
	if cfg.MaxConcurrentTasks <= 0 {
		cfg.MaxConcurrentTasks = defaults.MaxConcurrentTasks
	}
	if cfg.MaxTaskSteps <= 0 {
		cfg.MaxTaskSteps = defaults.MaxTaskSteps
	}
	if cfg.MaxRetries < 0 {
		cfg.MaxRetries = 0
	}
	if cfg.MaxAIRepairRounds < 0 {
		cfg.MaxAIRepairRounds = 0
	}
	if cfg.MaxTotalRepairRounds < 0 {
		cfg.MaxTotalRepairRounds = 0
	}
	if cfg.MaxAIRepairRounds == 0 {
		cfg.MaxTotalRepairRounds = 0
	} else if cfg.MaxTotalRepairRounds == 0 {
		cfg.MaxTotalRepairRounds = max(defaults.MaxTotalRepairRounds, cfg.MaxAIRepairRounds*3)
	}
	if cfg.MaxContinuationRounds <= 0 {
		cfg.MaxContinuationRounds = defaults.MaxContinuationRounds
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = defaults.RetryDelay
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaults.PollInterval
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Engine{
		store: store, registry: registry, security: sec, workspaces: workspaces, bus: bus, planner: planner,
		cfg: cfg, logger: logger, wake: make(chan struct{}, 1), active: make(map[string]*activeRun),
		now: time.Now, startedAt: types.NowMS(),
	}
}

func (e *Engine) SetNotifier(fn func(task *types.Task, result *types.TaskResult)) {
	e.notifierMu.Lock()
	e.notifier = fn
	e.notifierMu.Unlock()
}

// SetApprovalGranter registers an optional hook invoked when a user approves a
// pending approval card (used to record task-scoped Computer Use app grants).
func (e *Engine) SetApprovalGranter(fn func(taskID, toolName string, input json.RawMessage) error) {
	e.approvalGrantMu.Lock()
	e.approvalGrant = fn
	e.approvalGrantMu.Unlock()
}

func (e *Engine) ActiveCount() int { return int(e.activeN.Load()) }
func (e *Engine) StartedAt() int64 { return e.startedAt }

func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *Engine) Start(ctx context.Context) error {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return errors.New("task engine already started")
	}
	if e.stopped {
		e.mu.Unlock()
		return errors.New("task engine cannot be restarted after stop")
	}
	e.ctx, e.cancel = context.WithCancel(ctx)
	e.started = true
	e.mu.Unlock()

	recovered, err := e.recoverTasks()
	if err != nil {
		e.cancel()
		return fmt.Errorf("recover tasks: %w", err)
	}
	for _, id := range recovered {
		if ok := e.launch(id); !ok {
			e.logger.Warn("recovered task was not launched", "task_id", id)
		}
	}
	e.wg.Add(1)
	go e.loop()
	e.Wake()
	return nil
}

func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	if !e.started || e.stopping {
		e.mu.Unlock()
		<-ctx.Done()
		return nil
	}
	e.stopping = true
	stopCtxDone := make(chan struct{})
	if e.cancel != nil {
		e.cancel()
	}
	for _, run := range e.active {
		run.cancel()
	}
	e.mu.Unlock()

	go func() {
		e.wg.Wait()
		close(stopCtxDone)
	}()
	select {
	case <-stopCtxDone:
		e.mu.Lock()
		e.stopped = true
		e.mu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) isStopping() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopping || (e.ctx != nil && e.ctx.Err() != nil)
}

func (e *Engine) loop() {
	defer e.wg.Done()
	ticker := time.NewTicker(e.cfg.PollInterval)
	defer ticker.Stop()
	for {
		e.fillWorkers()
		select {
		case <-e.ctx.Done():
			return
		case <-e.wake:
		case <-ticker.C:
		}
	}
}

func (e *Engine) fillWorkers() {
	for {
		e.mu.Lock()
		if e.stopping || e.ctx == nil || e.ctx.Err() != nil || len(e.active) >= e.cfg.MaxConcurrentTasks {
			e.mu.Unlock()
			return
		}
		task, err := e.store.ClaimPendingTask()
		if err != nil {
			e.mu.Unlock()
			if !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, storage.ErrConflict) {
				e.logger.Error("claim pending task failed", "error", err)
			}
			return
		}
		runCtx, cancel := context.WithCancel(e.ctx)
		e.active[task.ID] = &activeRun{cancel: cancel}
		e.activeN.Store(int32(len(e.active)))
		e.wg.Add(1)
		e.mu.Unlock()
		e.emit(task.ID, events.TypeTaskStarted, map[string]any{"from": types.TaskPending, "to": types.TaskPlanning})
		go e.runActive(runCtx, task.ID)
	}
}

func (e *Engine) launch(taskID string) bool {
	e.mu.Lock()
	if e.stopping || e.ctx == nil || e.ctx.Err() != nil {
		e.mu.Unlock()
		return false
	}
	if _, exists := e.active[taskID]; exists {
		e.mu.Unlock()
		return false
	}
	runCtx, cancel := context.WithCancel(e.ctx)
	e.active[taskID] = &activeRun{cancel: cancel}
	e.activeN.Store(int32(len(e.active)))
	e.wg.Add(1)
	e.mu.Unlock()
	go e.runActive(runCtx, taskID)
	return true
}

func (e *Engine) runActive(ctx context.Context, taskID string) {
	defer e.wg.Done()
	defer func() {
		e.mu.Lock()
		if run, ok := e.active[taskID]; ok {
			run.cancel()
			delete(e.active, taskID)
		}
		e.activeN.Store(int32(len(e.active)))
		e.mu.Unlock()
		e.Wake()
	}()
	e.execute(ctx, taskID)
}

func (e *Engine) execute(ctx context.Context, taskID string) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		e.logger.Error("load active task failed", "task_id", taskID, "error", err)
		return
	}
	task, err = e.ensureTaskWorkspace(task)
	if err != nil {
		e.failTask(taskID, "工作区不可用："+err.Error(), task.Status)
		return
	}
	switch task.Status {
	case types.TaskPlanning:
		e.planAndExecute(ctx, task)
	case types.TaskRunning:
		e.executePlan(ctx, taskID)
	default:
		// WAITING_APPROVAL, PAUSED and WAITING_INPUT are resumed explicitly.
	}
}

func (e *Engine) CreateTask(input CreateTaskInput) (*types.Task, error) {
	description := strings.TrimSpace(input.Description)
	if description == "" {
		return nil, errors.New("任务描述不能为空")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = truncateRunes(strings.ReplaceAll(description, "\n", " "), 48)
	}
	source := strings.TrimSpace(input.Source)
	if source == "" {
		source = "api"
	}
	taskType := strings.TrimSpace(input.TaskType)
	if taskType == "" {
		taskType = "general"
	}
	now := types.NowMS()
	taskID := types.NewID("task")
	workspacePath, err := e.workspaceForNewTask(input.ConversationID, taskID)
	if err != nil {
		return nil, err
	}
	task := &types.Task{
		ID: taskID, ConversationID: input.ConversationID, Title: title, Description: description,
		Workspace: workspacePath,
		Status:    types.TaskPending, Source: source, TaskType: taskType, ModelConfigID: input.ModelConfigID,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := e.store.CreateTask(task); err != nil {
		return nil, err
	}
	e.emitWithSession(task.ID, task.ConversationID, "task.created", map[string]any{
		"title": task.Title, "status": task.Status, "source": task.Source, "task_type": task.TaskType,
		"workspace": task.Workspace,
	})
	e.Wake()
	return task, nil
}

func (e *Engine) workspaceForNewTask(conversationID, taskID string) (string, error) {
	if e.workspaces == nil {
		return "", errors.New("工作区管理器不可用")
	}
	if conversationID == "" {
		path, err := e.workspaces.EnsureDefault(taskID)
		if err != nil {
			return "", fmt.Errorf("准备任务工作区失败: %w", err)
		}
		return path, nil
	}
	conversation, err := e.store.GetConversation(conversationID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return "", fmt.Errorf("关联会话不存在: %s", conversationID)
		}
		return "", err
	}
	return e.conversationWorkspace(conversation)
}

func (e *Engine) conversationWorkspace(conversation *types.Conversation) (string, error) {
	if e.workspaces == nil {
		return "", errors.New("工作区管理器不可用")
	}
	if strings.TrimSpace(conversation.Workspace) == "" || conversation.WorkspaceIsDefault {
		path, err := e.workspaces.EnsureDefault(conversation.ID)
		if err != nil {
			return "", fmt.Errorf("准备会话工作区失败: %w", err)
		}
		if path != conversation.Workspace || !conversation.WorkspaceIsDefault {
			if err := e.store.SetConversationWorkspace(conversation.ID, path, false); err != nil {
				return "", err
			}
		}
		return path, nil
	}
	resolved, err := e.workspaces.ValidateBound(conversation.Workspace)
	if err != nil {
		return "", fmt.Errorf("会话工作区不可用，请在对话页重新选择：%w", err)
	}
	return resolved, nil
}

// ensureTaskWorkspace upgrades legacy tasks with no snapshot. New tasks always
// receive a workspace at creation time and keep it for their whole lifetime.
func (e *Engine) ensureTaskWorkspace(task *types.Task) (*types.Task, error) {
	if task == nil {
		return nil, errors.New("任务不存在")
	}
	if strings.TrimSpace(task.Workspace) != "" {
		verified, err := e.workspaces.ValidateBound(task.Workspace)
		if err != nil {
			return task, err
		}
		if verified != task.Workspace {
			if err := e.store.SetTaskWorkspace(task.ID, verified); err != nil {
				return task, err
			}
			task.Workspace = verified
		}
		return task, nil
	}
	workspacePath, err := e.workspaceForNewTask(task.ConversationID, task.ID)
	if err != nil {
		return task, err
	}
	if err := e.store.SetTaskWorkspace(task.ID, workspacePath); err != nil {
		return task, err
	}
	task.Workspace = workspacePath
	return task, nil
}

func (e *Engine) GetTask(id string) (*types.Task, error) {
	return e.store.GetTask(id)
}

func (e *Engine) ListTasks(limit int, statuses []types.TaskStatus, conversationID string) ([]types.Task, error) {
	return e.store.ListTasks(limit, statuses, conversationID)
}

func (e *Engine) GetTaskDetail(taskID string) (*types.TaskDetail, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	steps, err := e.store.ListTaskSteps(taskID)
	if err != nil {
		return nil, err
	}
	eventList, err := e.store.ListTaskEvents(taskID, 1000)
	if err != nil {
		return nil, err
	}
	approvals, err := e.store.ListApprovalsByTask(taskID)
	if err != nil {
		return nil, err
	}
	executions, err := e.store.ListToolExecutionsByTask(taskID)
	if err != nil {
		return nil, err
	}
	return &types.TaskDetail{Task: *task, Steps: steps, Events: eventList, Approvals: approvals, Executions: executions}, nil
}

func (e *Engine) transition(taskID string, to types.TaskStatus, reason string, from ...types.TaskStatus) (bool, error) {
	task, err := e.store.GetTask(taskID)
	if err != nil {
		return false, err
	}
	if !containsStatus(from, task.Status) || !CanTransition(task.Status, to) {
		return false, fmt.Errorf("invalid task transition %s -> %s", task.Status, to)
	}
	// error_message is reserved for actionable failures and manual recovery
	// prompts. Waiting/retry reasons remain in approval records and event logs
	// instead of being rendered as execution errors.
	errorMessage := ""
	if to == types.TaskFailed || to == types.TaskWaitingInput {
		errorMessage = reason
	}
	ok, err := e.store.TransitionTask(taskID, to, errorMessage, task.Status)
	if err != nil || !ok {
		return ok, err
	}
	e.emitWithSession(taskID, task.ConversationID, transitionEventType(task.Status, to), map[string]any{
		"from": task.Status, "to": to, "reason": reason,
	})
	return true, nil
}

func transitionEventType(from, to types.TaskStatus) string {
	switch to {
	case types.TaskPlanning:
		return "task.started"
	case types.TaskRunning:
		if from == types.TaskPlanning {
			return "task.running"
		}
		return "task.resumed"
	case types.TaskWaitingApproval:
		return "task.waiting_approval"
	case types.TaskWaitingInput:
		return "task.waiting_input"
	case types.TaskPaused:
		return "task.paused"
	case types.TaskRetrying:
		return "task.retrying"
	case types.TaskCompleted:
		return "task.completed"
	case types.TaskFailed:
		return "task.failed"
	case types.TaskCancelled:
		return "task.cancelled"
	default:
		return "task.status_changed"
	}
}

func containsStatus(list []types.TaskStatus, status types.TaskStatus) bool {
	for _, item := range list {
		if item == status {
			return true
		}
	}
	return false
}

func (e *Engine) emit(taskID, eventType string, payload map[string]any) {
	sessionID := ""
	if task, err := e.store.GetTask(taskID); err == nil {
		sessionID = task.ConversationID
	}
	e.emitWithSession(taskID, sessionID, eventType, payload)
}

func (e *Engine) emitWithSession(taskID, sessionID, eventType string, payload map[string]any) {
	ev := events.New(eventType, taskID, sessionID, payload)
	persist := &types.TaskEvent{ID: ev.ID, TaskID: taskID, Type: eventType, Payload: payload, CreatedAt: ev.Timestamp}
	if err := e.store.AppendTaskEvent(persist); err != nil {
		e.logger.Error("persist task event failed", "task_id", taskID, "type", eventType, "error", err)
	}
	if e.bus != nil {
		e.bus.Publish(ev)
	}
}

func (e *Engine) publish(ev events.Event) {
	if e.bus != nil {
		e.bus.Publish(ev)
	}
}

func (e *Engine) usageContext(ctx context.Context, taskID, sessionID, stepID, defaultStage string) context.Context {
	return WithUsage(ctx, func(update UsageUpdate) {
		stage := strings.TrimSpace(update.Stage)
		if stage == "" {
			stage = defaultStage
		}
		payload := map[string]any{
			"stage":             stage,
			"prompt_tokens":     update.PromptTokens,
			"completion_tokens": update.CompletionTokens,
			"total_tokens":      update.TotalTokens,
		}
		if update.Model != "" {
			payload["model"] = update.Model
		}
		if stepID != "" {
			payload["step_id"] = stepID
		}
		e.emitWithSession(taskID, sessionID, "task.usage", payload)
	})
}

func (e *Engine) progressContext(ctx context.Context, taskID, sessionID, stepID, defaultStage string) context.Context {
	var (
		mu      sync.Mutex
		lastMsg string
		lastAt  time.Time
	)
	return tool.WithProgress(ctx, func(update tool.ProgressUpdate) {
		msg := truncateRunes(strings.TrimSpace(update.Message), 240)
		if msg == "" {
			return
		}
		stage := strings.TrimSpace(update.Stage)
		if stage == "" {
			stage = defaultStage
		}
		detail := truncateRunes(strings.TrimSpace(update.Detail), 600)
		now := time.Now()
		mu.Lock()
		// Coalesce identical rapid-fire lines (e.g. tight script output loops)
		// while always delivering stage/attempt transitions immediately.
		if msg == lastMsg && now.Sub(lastAt) < 400*time.Millisecond {
			mu.Unlock()
			return
		}
		lastMsg = msg
		lastAt = now
		mu.Unlock()

		payload := map[string]any{
			"stage":   stage,
			"message": msg,
		}
		if stepID != "" {
			payload["step_id"] = stepID
		}
		if detail != "" {
			payload["detail"] = detail
		}
		if update.Attempt > 0 {
			payload["attempt"] = update.Attempt
		}
		if update.MaxAttempts > 0 {
			payload["max_attempts"] = update.MaxAttempts
		}
		e.emitWithSession(taskID, sessionID, "task.progress", payload)
	})
}

func (e *Engine) recoverTasks() ([]string, error) {
	statuses := []types.TaskStatus{
		types.TaskPlanning, types.TaskRunning, types.TaskRetrying,
		types.TaskWaitingApproval, types.TaskWaitingInput, types.TaskPaused,
	}
	tasks, err := e.store.ListTasks(500, statuses, "")
	if err != nil {
		return nil, err
	}
	launch := make([]string, 0, len(tasks))
	for _, item := range tasks {
		task := item
		switch task.Status {
		case types.TaskPlanning:
			// Planning has no side effects; reset to PENDING so it is replanned.
			ok, err := e.store.TransitionTask(task.ID, types.TaskPending, "", types.TaskPlanning)
			if err != nil {
				return nil, err
			}
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
					"action": "replan", "from": types.TaskPlanning, "to": types.TaskPending,
				})
			}
		case types.TaskRunning, types.TaskRetrying:
			launchTask, err := e.recoverActiveTask(task)
			if err != nil {
				return nil, err
			}
			if launchTask {
				launch = append(launch, task.ID)
			}
		case types.TaskWaitingApproval:
			resume, err := e.recoverWaitingApproval(task)
			if err != nil {
				return nil, err
			}
			if resume {
				launch = append(launch, task.ID)
			}
		case types.TaskWaitingInput, types.TaskPaused:
			// These states already carry a durable decision point.
			e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
				"action": "wait", "status": task.Status,
			})
		}
	}
	return launch, nil
}

// recoverWaitingApproval closes the crash window between persisting an
// approval decision and updating the task/step. An already-approved decision
// safely resumes; a rejected approval finishes the task as FAILED.
func (e *Engine) recoverWaitingApproval(task types.Task) (bool, error) {
	approvals, err := e.store.ListApprovalsByTask(task.ID)
	if err != nil {
		return false, err
	}
	for _, approval := range approvals {
		if approval.Status == types.ApprovalPending {
			e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
				"action": "wait", "status": task.Status, "approval_id": approval.ID,
			})
			return false, nil
		}
	}
	if len(approvals) == 0 {
		e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
			"action": "wait", "status": task.Status,
		})
		return false, nil
	}
	latest := approvals[len(approvals)-1]
	switch latest.Status {
	case types.ApprovalApproved:
		step, err := e.store.GetTaskStep(latest.StepID)
		if err != nil {
			return false, err
		}
		if step.Status != types.StepCompleted {
			step.Status = types.StepPending
			step.ErrorMessage = ""
			step.Output = nil
			step.CompletedAt = 0
			if err := e.store.UpdateTaskStep(step); err != nil {
				return false, err
			}
		}
		ok, err := e.transition(task.ID, types.TaskRunning, "恢复：审批已通过，继续执行", types.TaskWaitingApproval)
		if err != nil || !ok {
			return false, err
		}
		e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
			"action": "resume_approved", "approval_id": latest.ID, "step_id": latest.StepID,
		})
		return true, nil
	case types.ApprovalRejected, types.ApprovalCancelled:
		ok, err := e.transition(task.ID, types.TaskRunning, "恢复：审批决策已持久化", types.TaskWaitingApproval)
		if err != nil || !ok {
			return false, err
		}
		message := "审批被拒绝：" + latest.DecisionReason
		if latest.Status == types.ApprovalCancelled {
			message = "审批已取消，任务无法继续"
		}
		step, stepErr := e.store.GetTaskStep(latest.StepID)
		if stepErr == nil {
			step.Status = types.StepFailed
			step.ErrorMessage = message
			step.CompletedAt = types.NowMS()
			_ = e.store.UpdateTaskStep(step)
		}
		if exec, execErr := e.store.GetToolExecution(latest.ExecutionID); execErr == nil {
			exec.Status = "rejected"
			exec.ErrorMessage = message
			exec.CompletedAt = types.NowMS()
			exec.Output = &types.ToolResult{Success: false, Error: message}
			_ = e.store.UpdateToolExecution(exec)
		}
		e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
			"action": "finish_rejected", "approval_id": latest.ID, "step_id": latest.StepID,
		})
		e.failTask(task.ID, message, types.TaskRunning)
		return false, nil
	default:
		return false, nil
	}
}

// recoverActiveTask inspects the current step without re-running a potentially
// non-idempotent tool. Side-effecting interrupted steps wait for explicit user
// confirmation; read-only idempotent steps can be resumed automatically.
func (e *Engine) recoverActiveTask(task types.Task) (bool, error) {
	steps, err := e.store.ListTaskSteps(task.ID)
	if err != nil {
		return false, err
	}
	executions, err := e.store.ListToolExecutionsByTask(task.ID)
	if err != nil {
		return false, err
	}
	now := types.NowMS()
	for i := range executions {
		if executions[i].Status == "running" || executions[i].Status == "waiting_approval" {
			if executions[i].Status == "running" {
				executions[i].Status = "interrupted"
				executions[i].ErrorMessage = "进程异常退出，工具执行结果未知"
				executions[i].CompletedAt = now
				_ = e.store.UpdateToolExecution(&executions[i])
			}
		}
	}
	if len(steps) == 0 {
		// RUNNING/RETRYING without materialised steps cannot be resumed safely.
		if task.Status == types.TaskRetrying {
			ok, _ := e.store.TransitionTask(task.ID, types.TaskRunning, "", types.TaskRetrying)
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{"action": "checkpoint_missing", "from": types.TaskRetrying, "to": types.TaskRunning})
			}
			task.Status = types.TaskRunning
		}
		e.failTask(task.ID, "恢复失败：任务没有持久化的执行步骤", types.TaskRunning)
		return false, nil
	}
	currentIdx := -1
	for i := range steps {
		if steps[i].Status != types.StepCompleted && steps[i].Status != types.StepSkipped {
			currentIdx = i
			break
		}
	}
	if currentIdx == -1 {
		if task.Status == types.TaskRetrying {
			ok, _ := e.store.TransitionTask(task.ID, types.TaskRunning, "", types.TaskRetrying)
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{"action": "finalize", "from": types.TaskRetrying, "to": types.TaskRunning})
			}
		}
		return true, nil
	}
	step := &steps[currentIdx]
	_ = e.store.SetTaskCurrentStep(task.ID, step.ID)
	switch step.Status {
	case types.StepWaitingApproval:
		if task.Status == types.TaskRunning {
			ok, err := e.store.TransitionTask(task.ID, types.TaskWaitingApproval, "", types.TaskRunning)
			if err != nil {
				return false, err
			}
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
					"action": "await_approval", "from": types.TaskRunning, "to": types.TaskWaitingApproval,
				})
			}
		}
		return false, nil
	case types.StepRunning:
		safe := step.RiskLevel <= types.RiskL1 && e.registry.Idempotent(step.ToolName)
		if !safe {
			message := "恢复保护：步骤在进程异常退出时正在执行，可能有副作用；请确认后手动继续或取消任务"
			if task.Status == types.TaskRetrying {
				_, _ = e.store.TransitionTask(task.ID, types.TaskRunning, "", types.TaskRetrying)
			}
			ok, _ := e.store.TransitionTask(task.ID, types.TaskWaitingInput, message, types.TaskRunning)
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
					"action": "manual_review", "step_id": step.ID, "reason": "side_effect_interrupted",
				})
				e.emitWithSession(task.ID, task.ConversationID, "task.waiting_input", map[string]any{
					"from": types.TaskRunning, "to": types.TaskWaitingInput, "reason": message, "step_id": step.ID,
				})
			}
			return false, nil
		}
		step.Status = types.StepPending
		step.Attempt++
		step.ExecutionID = types.NewID("exec")
		step.ErrorMessage = ""
		step.StartedAt = 0
		step.CompletedAt = 0
		if err := e.store.UpdateTaskStep(step); err != nil {
			return false, err
		}
		fallthrough
	case types.StepPending, types.StepRetrying:
		if task.Status == types.TaskRetrying {
			ok, err := e.store.TransitionTask(task.ID, types.TaskRunning, "", types.TaskRetrying)
			if err != nil {
				return false, err
			}
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
					"action": "resume", "from": types.TaskRetrying, "to": types.TaskRunning,
				})
			}
			task.Status = types.TaskRunning
		}
		if step.Status == types.StepRetrying {
			step.Status = types.StepPending
			if err := e.store.UpdateTaskStep(step); err != nil {
				return false, err
			}
		}
		e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{
			"action": "resume_readonly", "step_id": step.ID, "status": types.TaskRunning,
		})
		return true, nil
	case types.StepFailed:
		// Recovery after a failed step should finalize only when the previous run
		// did not get to persist the terminal status.
		e.failTask(task.ID, "恢复失败：步骤已失败但任务状态未终结", types.TaskRunning, types.TaskRetrying)
		return false, nil
	default:
		// PENDING current step is directly resumable.
		if task.Status == types.TaskRetrying {
			ok, _ := e.store.TransitionTask(task.ID, types.TaskRunning, "", types.TaskRetrying)
			if ok {
				e.emitWithSession(task.ID, task.ConversationID, "task.recovered", map[string]any{"action": "resume", "from": types.TaskRetrying, "to": types.TaskRunning})
			}
		}
		return true, nil
	}
}

func (e *Engine) validatePlan(task *types.Task, outcome *PlanOutcome) (*types.Plan, []types.TaskStep, error) {
	if outcome == nil {
		return nil, nil, errors.New("规划器返回了空结果")
	}
	if len(outcome.DirectResponse) > 0 && (outcome.Plan == nil || len(outcome.Plan.Steps) == 0) {
		return &types.Plan{Goal: task.Title}, nil, nil
	}
	if outcome.Plan == nil || len(outcome.Plan.Steps) == 0 {
		return nil, nil, errors.New("执行计划不能为空")
	}
	if len(outcome.Plan.Steps) > e.cfg.MaxTaskSteps {
		return nil, nil, fmt.Errorf("执行计划超过最大步骤数 %d", e.cfg.MaxTaskSteps)
	}
	plan := &types.Plan{Goal: strings.TrimSpace(outcome.Plan.Goal), Deliverable: normalizeDeliverable(outcome.Plan.Deliverable)}
	if plan.Goal == "" {
		plan.Goal = task.Title
	}
	steps := make([]types.TaskStep, 0, len(outcome.Plan.Steps))
	for i, candidate := range outcome.Plan.Steps {
		stepType := strings.TrimSpace(candidate.Type)
		if stepType == "" {
			stepType = "tool"
		}
		if stepType != "tool" {
			return nil, nil, fmt.Errorf("步骤 %d 使用了不支持的类型 %q", i+1, stepType)
		}
		toolName := strings.TrimSpace(candidate.Tool)
		toolImpl, err := e.registry.Get(toolName)
		if err != nil {
			return nil, nil, fmt.Errorf("步骤 %d 引用了未注册工具 %q", i+1, toolName)
		}
		if !e.registry.IsEnabled(toolName) {
			return nil, nil, fmt.Errorf("步骤 %d 引用的工具 %q 已被禁用", i+1, toolName)
		}
		input := candidate.Input
		if input == nil {
			input = map[string]any{}
		}
		raw, err := json.Marshal(input)
		if err != nil {
			return nil, nil, fmt.Errorf("步骤 %d 参数无法编码: %w", i+1, err)
		}
		normalized, err := e.registry.Validate(toolName, raw)
		if err != nil {
			return nil, nil, fmt.Errorf("步骤 %d 输入校验失败: %w", i+1, err)
		}
		id := types.NewID("step")
		title := strings.TrimSpace(candidate.Title)
		if title == "" {
			title = fmt.Sprintf("%s · %s", stepTitle(toolName), toolName)
		}
		planStep := types.PlanStep{ID: id, Title: title, Type: stepType, Tool: toolName, Input: normalized}
		plan.Steps = append(plan.Steps, planStep)
		steps = append(steps, types.TaskStep{
			ID: id, TaskID: task.ID, Sequence: i + 1, Title: title, StepType: stepType,
			ToolName: toolName, Status: types.StepPending, Input: normalized,
			RiskLevel: toolImpl.RiskLevel(), Attempt: 1,
		})
	}
	return plan, steps, nil
}

func normalizeDeliverable(candidate *types.Deliverable) *types.Deliverable {
	if candidate == nil {
		return nil
	}
	path := strings.TrimSpace(candidate.Path)
	requirements := make([]string, 0, len(candidate.Requirements))
	seen := make(map[string]bool, len(candidate.Requirements))
	for _, raw := range candidate.Requirements {
		requirement := strings.TrimSpace(raw)
		if requirement == "" || seen[requirement] {
			continue
		}
		seen[requirement] = true
		requirements = append(requirements, requirement)
		if len(requirements) == 16 {
			break
		}
	}
	if path == "" && len(requirements) == 0 {
		return nil
	}
	return &types.Deliverable{Path: filepath.ToSlash(path), Requirements: requirements}
}

func stepTitle(toolName string) string {
	switch toolName {
	case tool.PowerShellRun, tool.ShellRun:
		return "执行终端命令"
	case tool.FilesystemRead:
		return "读取文件"
	case tool.FilesystemList:
		return "查看目录"
	case tool.FilesystemSearch:
		return "搜索文件"
	case tool.FilesystemWrite:
		return "写入文件"
	case tool.FilesystemDelete:
		return "删除文件"
	case tool.FilesystemStat:
		return "查看文件信息"
	case tool.CodexDelegate:
		return "委派 Codex"
	case tool.DSHDelegate:
		return "委派 DSH"
	default:
		return "调用工具"
	}
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max]) + "…"
}
