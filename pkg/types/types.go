// Package types contains the serializable domain model shared by the Go
// services, the SQLite repositories and the Wails 3 React bindings.
package types

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// RiskLevel follows the L0-L4 policy in PRD 4.9.
type RiskLevel int

const (
	RiskL0 RiskLevel = iota // read-only local operation
	RiskL1                  // read-only external/browser operation
	RiskL2                  // local write or build
	RiskL3                  // destructive/install/deploy: explicit approval
	RiskL4                  // irreversible/external send: approval every time
)

func (r RiskLevel) String() string {
	switch r {
	case RiskL0:
		return "L0"
	case RiskL1:
		return "L1"
	case RiskL2:
		return "L2"
	case RiskL3:
		return "L3"
	case RiskL4:
		return "L4"
	default:
		return "L?"
	}
}

type TaskStatus string

const (
	TaskPending         TaskStatus = "PENDING"
	TaskPlanning        TaskStatus = "PLANNING"
	TaskRunning         TaskStatus = "RUNNING"
	TaskWaitingApproval TaskStatus = "WAITING_APPROVAL"
	TaskWaitingInput    TaskStatus = "WAITING_INPUT"
	TaskPaused          TaskStatus = "PAUSED"
	TaskRetrying        TaskStatus = "RETRYING"
	TaskCompleted       TaskStatus = "COMPLETED"
	TaskFailed          TaskStatus = "FAILED"
	TaskCancelled       TaskStatus = "CANCELLED"
)

func (s TaskStatus) Terminal() bool {
	return s == TaskCompleted || s == TaskFailed || s == TaskCancelled
}

type StepStatus string

const (
	StepPending         StepStatus = "PENDING"
	StepRunning         StepStatus = "RUNNING"
	StepWaitingApproval StepStatus = "WAITING_APPROVAL"
	StepRetrying        StepStatus = "RETRYING"
	StepCompleted       StepStatus = "COMPLETED"
	StepFailed          StepStatus = "FAILED"
	StepCancelled       StepStatus = "CANCELLED"
	StepSkipped         StepStatus = "SKIPPED"
)

type ApprovalStatus string

const (
	ApprovalPending   ApprovalStatus = "pending"
	ApprovalApproved  ApprovalStatus = "approved"
	ApprovalRejected  ApprovalStatus = "rejected"
	ApprovalCancelled ApprovalStatus = "cancelled"
)

type MemoryType string

const (
	MemoryUser       MemoryType = "user"
	MemoryProject    MemoryType = "project"
	MemoryTask       MemoryType = "task"
	MemorySession    MemoryType = "session"
	MemoryExperience MemoryType = "experience"
)

type ScheduleType string

const (
	ScheduleOnce     ScheduleType = "once"
	ScheduleDaily    ScheduleType = "daily"
	ScheduleWeekly   ScheduleType = "weekly"
	ScheduleInterval ScheduleType = "interval"
)

const (
	CatchupAll    = "all"
	CatchupSkip   = "skip"
	CatchupLatest = "latest"
)

type Task struct {
	ID             string      `json:"id"`
	ConversationID string      `json:"conversation_id,omitempty"`
	Title          string      `json:"title"`
	Description    string      `json:"description"`
	Status         TaskStatus  `json:"status"`
	Source         string      `json:"source"`
	TaskType       string      `json:"task_type"`
	CurrentStepID  string      `json:"current_step_id,omitempty"`
	Plan           *Plan       `json:"plan,omitempty"`
	Checkpoint     *Checkpoint `json:"checkpoint,omitempty"`
	Result         *TaskResult `json:"result,omitempty"`
	ErrorMessage   string      `json:"error_message,omitempty"`
	ModelConfigID  string      `json:"model_config_id,omitempty"`
	Tools          []string    `json:"tools,omitempty"`
	Workspace      string      `json:"workspace,omitempty"`
	CreatedAt      int64       `json:"created_at"`
	UpdatedAt      int64       `json:"updated_at"`
	StartedAt      int64       `json:"started_at,omitempty"`
	CompletedAt    int64       `json:"completed_at,omitempty"`
}

// TaskCreateInput is the serializable input accepted by the API service when a
// caller creates a task outside a conversation.
type TaskCreateInput struct {
	Title          string `json:"title"`
	Description    string `json:"description"`
	Source         string `json:"source"`
	ConversationID string `json:"conversation_id,omitempty"`
	TaskType       string `json:"task_type,omitempty"`
	ModelConfigID  string `json:"model_config_id,omitempty"`
}

type Plan struct {
	Goal              string            `json:"goal"`
	Deliverable       *Deliverable      `json:"deliverable,omitempty"`
	Steps             []PlanStep        `json:"steps"`
	Recovery          *PlanRecovery     `json:"recovery,omitempty"`
	Continuation      *PlanContinuation `json:"continuation,omitempty"`
	TotalRepairRounds int               `json:"total_repair_rounds,omitempty"`
	DisabledTools     []string          `json:"disabled_tools,omitempty"`
}

// Deliverable is the concrete artifact a task promises to produce. It is set
// while planning (before any data is collected) so file path and acceptance
// requirements are part of the durable plan instead of an afterthought.
type Deliverable struct {
	Path         string   `json:"path"`
	Requirements []string `json:"requirements,omitempty"`
}

// PlanContinuation records how many evidence-driven follow-up planning rounds
// the task has used. It is persisted with the plan so recovery cannot loop.
type PlanContinuation struct {
	Round     int `json:"round"`
	MaxRounds int `json:"max_rounds,omitempty"`
}

type PlanRecovery struct {
	FailureError   string     `json:"failure_error"`
	RemainingSteps []PlanStep `json:"remaining_steps,omitempty"`
	Round          int        `json:"round"`
	MaxRounds      int        `json:"max_rounds"`
}

type PlanStep struct {
	ID    string         `json:"id"`
	Title string         `json:"title"`
	Type  string         `json:"type"`
	Tool  string         `json:"tool"`
	Input map[string]any `json:"input"`
}

type TaskStep struct {
	ID           string         `json:"id"`
	TaskID       string         `json:"task_id"`
	Sequence     int            `json:"sequence"`
	Title        string         `json:"title"`
	StepType     string         `json:"step_type"`
	ToolName     string         `json:"tool_name,omitempty"`
	Status       StepStatus     `json:"status"`
	Input        map[string]any `json:"input,omitempty"`
	Output       any            `json:"output,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
	ExecutionID  string         `json:"execution_id,omitempty"`
	RiskLevel    RiskLevel      `json:"risk_level"`
	Attempt      int            `json:"attempt"`
	StartedAt    int64          `json:"started_at,omitempty"`
	CompletedAt  int64          `json:"completed_at,omitempty"`
}

type TaskResult struct {
	Status     TaskStatus   `json:"status"`
	Content    string       `json:"content"`
	Outputs    []StepOutput `json:"outputs,omitempty"`
	Error      string       `json:"error,omitempty"`
	FinishedAt int64        `json:"finished_at"`
}

type StepOutput struct {
	StepID   string `json:"step_id"`
	Title    string `json:"title"`
	ToolName string `json:"tool_name,omitempty"`
	Output   string `json:"output"`
	Success  bool   `json:"success"`
}

type TaskEvent struct {
	ID        string         `json:"id"`
	TaskID    string         `json:"task_id"`
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload,omitempty"`
	CreatedAt int64          `json:"created_at"`
}

type Checkpoint struct {
	TaskID            string            `json:"task_id,omitempty"`
	TaskStatus        TaskStatus        `json:"task_status"`
	CurrentStepID     string            `json:"current_step_id,omitempty"`
	CompletedSteps    []string          `json:"completed_steps,omitempty"`
	OutputRefs        map[string]string `json:"output_refs,omitempty"`
	ExternalSessionID string            `json:"external_session_id,omitempty"`
	ContextSnapshot   map[string]any    `json:"context_snapshot,omitempty"`
	LastPersistedAt   int64             `json:"last_persisted_at"`
}

type TaskDetail struct {
	Task           Task            `json:"task"`
	Steps          []TaskStep      `json:"steps"`
	Events         []TaskEvent     `json:"events"`
	Approvals      []Approval      `json:"approvals"`
	Executions     []ToolExecution `json:"executions"`
	GeneratedFiles []string        `json:"generated_files"`
}

type Conversation struct {
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Pinned             bool   `json:"pinned"`
	LastMessage        string `json:"last_message,omitempty"`
	MessageCount       int    `json:"message_count"`
	Workspace          string `json:"workspace"`
	WorkspaceIsDefault bool   `json:"workspace_is_default"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

type Message struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversation_id"`
	Role           string `json:"role"`
	Content        string `json:"content"`
	TaskID         string `json:"task_id,omitempty"`
	CreatedAt      int64  `json:"created_at"`
}

type MessageInput struct {
	ConversationID string `json:"conversation_id"`
	Content        string `json:"content"`
}

type SendMessageResult struct {
	UserMessage      Message  `json:"user_message"`
	AssistantMessage *Message `json:"assistant_message,omitempty"`
	Task             Task     `json:"task"`
}

type Memory struct {
	ID          string     `json:"id"`
	MemoryType  MemoryType `json:"memory_type"`
	ScopeID     string     `json:"scope_id,omitempty"`
	TopicKey    string     `json:"topic_key,omitempty"`
	SubjectKey  string     `json:"subject_key,omitempty"`
	Title       string     `json:"title"`
	Content     string     `json:"content"`
	SourceType  string     `json:"source_type"`
	SourceID    string     `json:"source_id,omitempty"`
	Importance  int        `json:"importance"`
	Status      string     `json:"status"`
	ValidUntil  int64      `json:"valid_until,omitempty"`
	AccessCount int        `json:"access_count"`
	Score       float64    `json:"score,omitempty"`
	CreatedAt   int64      `json:"created_at"`
	UpdatedAt   int64      `json:"updated_at"`
}

type MemoryInput struct {
	ID         string     `json:"id,omitempty"`
	MemoryType MemoryType `json:"memory_type"`
	ScopeID    string     `json:"scope_id,omitempty"`
	TopicKey   string     `json:"topic_key,omitempty"`
	SubjectKey string     `json:"subject_key,omitempty"`
	Title      string     `json:"title"`
	Content    string     `json:"content"`
	SourceType string     `json:"source_type"`
	SourceID   string     `json:"source_id,omitempty"`
	Importance int        `json:"importance"`
	Status     string     `json:"status,omitempty"`
	ValidUntil int64      `json:"valid_until,omitempty"`
}

type MemoryFilter struct {
	Query      string     `json:"query,omitempty"`
	MemoryType MemoryType `json:"memory_type,omitempty"`
	ScopeID    string     `json:"scope_id,omitempty"`
	Status     string     `json:"status,omitempty"`
	Limit      int        `json:"limit,omitempty"`
}

// MemoryNode is a derived summary node in the hierarchical memory tree.
// Layer "topic" nodes sit below one "root" profile card per scope.
type MemoryNode struct {
	ID              string `json:"id"`
	ScopeType       string `json:"scope_type"`
	ScopeID         string `json:"scope_id,omitempty"`
	ParentID        string `json:"parent_id,omitempty"`
	Layer           string `json:"layer"`
	TopicKey        string `json:"topic_key,omitempty"`
	Title           string `json:"title"`
	Summary         string `json:"summary"`
	Status          string `json:"status"`
	Dirty           bool   `json:"dirty"`
	Pinned          bool   `json:"pinned"`
	SummaryAttempts int    `json:"summary_attempts,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
	CreatedAt       int64  `json:"created_at"`
}

// MemoryTopic groups active fact leaves under one derived topic card.
type MemoryTopic struct {
	Node  MemoryNode `json:"node"`
	Facts []Memory   `json:"facts"`
}

// MemoryTree is one scope's visible tree: root profile card, topic cards and
// their fact leaves.
type MemoryTree struct {
	ScopeType string        `json:"scope_type"`
	ScopeID   string        `json:"scope_id,omitempty"`
	Title     string        `json:"title"`
	Root      MemoryNode    `json:"root"`
	Topics    []MemoryTopic `json:"topics"`
}

// MemoryForest is the full management view: hierarchical trees plus legacy
// flat records (task/session types) that do not take part in auto consolidation.
type MemoryForest struct {
	Trees []MemoryTree `json:"trees"`
	Other []Memory     `json:"other"`
}

type ToolDefinition struct {
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	InputSchema    map[string]any `json:"input_schema"`
	OutputSchema   map[string]any `json:"output_schema,omitempty"`
	RiskLevel      RiskLevel      `json:"risk_level"`
	TimeoutSeconds int            `json:"timeout_seconds"`
	Enabled        bool           `json:"enabled"`
}

type ToolResult struct {
	Success  bool           `json:"success"`
	Output   string         `json:"output"`
	Data     map[string]any `json:"data,omitempty"`
	Error    string         `json:"error,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type ToolExecution struct {
	ID           string         `json:"id"`
	TaskID       string         `json:"task_id"`
	StepID       string         `json:"step_id"`
	ToolName     string         `json:"tool_name"`
	Status       string         `json:"status"`
	Input        map[string]any `json:"input,omitempty"`
	Output       any            `json:"output,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
	RiskLevel    RiskLevel      `json:"risk_level"`
	Attempt      int            `json:"attempt"`
	StartedAt    int64          `json:"started_at"`
	CompletedAt  int64          `json:"completed_at,omitempty"`
}

type Approval struct {
	ID             string         `json:"id"`
	TaskID         string         `json:"task_id"`
	StepID         string         `json:"step_id"`
	ExecutionID    string         `json:"execution_id"`
	ToolName       string         `json:"tool_name"`
	RiskLevel      RiskLevel      `json:"risk_level"`
	Reason         string         `json:"reason"`
	Summary        string         `json:"summary,omitempty"`
	Input          map[string]any `json:"input,omitempty"`
	Status         ApprovalStatus `json:"status"`
	DecisionReason string         `json:"decision_reason,omitempty"`
	RequestedAt    int64          `json:"requested_at"`
	DecidedAt      int64          `json:"decided_at,omitempty"`
}

type ApprovalDecision struct {
	ApprovalID string `json:"approval_id"`
	Approved   bool   `json:"approved"`
	Reason     string `json:"reason,omitempty"`
}

type ScheduleJob struct {
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	Prompt          string       `json:"prompt"`
	ScheduleType    ScheduleType `json:"schedule_type"`
	RunAt           int64        `json:"run_at,omitempty"`
	TimeOfDay       string       `json:"time_of_day,omitempty"`
	Weekday         int          `json:"weekday,omitempty"`
	IntervalSeconds int          `json:"interval_seconds,omitempty"`
	Timezone        string       `json:"timezone"`
	CatchupPolicy   string       `json:"catchup_policy"`
	Enabled         bool         `json:"enabled"`
	NextRunAt       int64        `json:"next_run_at,omitempty"`
	LastRunAt       int64        `json:"last_run_at,omitempty"`
	CreatedAt       int64        `json:"created_at"`
	UpdatedAt       int64        `json:"updated_at"`
}

type ScheduleInput struct {
	ID              string       `json:"id,omitempty"`
	Name            string       `json:"name"`
	Prompt          string       `json:"prompt"`
	ScheduleType    ScheduleType `json:"schedule_type"`
	RunAt           int64        `json:"run_at,omitempty"`
	TimeOfDay       string       `json:"time_of_day,omitempty"`
	Weekday         int          `json:"weekday,omitempty"`
	IntervalSeconds int          `json:"interval_seconds,omitempty"`
	Timezone        string       `json:"timezone"`
	CatchupPolicy   string       `json:"catchup_policy"`
	Enabled         bool         `json:"enabled"`
}

type ScheduleRun struct {
	ID           string `json:"id"`
	JobID        string `json:"job_id"`
	TaskID       string `json:"task_id"`
	ScheduledFor int64  `json:"scheduled_for"`
	Status       string `json:"status"`
	TriggerType  string `json:"trigger_type"`
	CreatedAt    int64  `json:"created_at"`
}

type ModelConfig struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Provider      string  `json:"provider"`
	BaseURL       string  `json:"base_url"`
	Model         string  `json:"model"`
	APIKeyRef     string  `json:"api_key_ref"`
	HasAPIKey     bool    `json:"has_api_key"`
	IsDefault     bool    `json:"is_default"`
	SupportsTools bool    `json:"supports_tools"`
	Temperature   float64 `json:"temperature"`
	MaxTokens     int     `json:"max_tokens"`
	CreatedAt     int64   `json:"created_at"`
	UpdatedAt     int64   `json:"updated_at"`
}

type ModelConfigInput struct {
	ID            string  `json:"id,omitempty"`
	Name          string  `json:"name"`
	Provider      string  `json:"provider"`
	BaseURL       string  `json:"base_url"`
	Model         string  `json:"model"`
	APIKey        string  `json:"api_key,omitempty"`
	ClearAPIKey   bool    `json:"clear_api_key,omitempty"`
	IsDefault     bool    `json:"is_default"`
	SupportsTools bool    `json:"supports_tools"`
	Temperature   float64 `json:"temperature"`
	MaxTokens     int     `json:"max_tokens"`
}

type ToolConfig struct {
	Name    string         `json:"name"`
	Enabled bool           `json:"enabled"`
	Config  map[string]any `json:"config,omitempty"`
}

type AgentSession struct {
	ID          string         `json:"id"`
	TaskID      string         `json:"task_id"`
	Adapter     string         `json:"adapter"`
	ExternalID  string         `json:"external_id,omitempty"`
	Status      string         `json:"status"`
	WorkingDir  string         `json:"working_dir,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	StartedAt   int64          `json:"started_at"`
	UpdatedAt   int64          `json:"updated_at"`
	CompletedAt int64          `json:"completed_at,omitempty"`
}

type Device struct {
	ID         string `json:"id"`
	DeviceName string `json:"device_name"`
	Platform   string `json:"platform"`
	DeviceType string `json:"device_type"`
	Status     string `json:"status"`
	LastSeenAt int64  `json:"last_seen_at,omitempty"`
	CreatedAt  int64  `json:"created_at"`
}

type Notification struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Kind      string `json:"kind"`
	TaskID    string `json:"task_id,omitempty"`
	Read      bool   `json:"read"`
	CreatedAt int64  `json:"created_at"`
}

// PermissionMode controls auto-approval level and directory scoping for
// non-CUA tools. High-risk commands always require explicit approval.
type PermissionMode string

const (
	PermissionModeL1   PermissionMode = "l1"
	PermissionModeL2   PermissionMode = "l2"
	PermissionModeL3   PermissionMode = "l3"
	PermissionModeL4   PermissionMode = "l4"
	PermissionModeFull PermissionMode = "full"
)

// CUAPermissionMode controls authorization for desktop and browser/Node CUA
// tools (including browser.evaluate).
type CUAPermissionMode string

const (
	CUAPermissionConversation CUAPermissionMode = "conversation"
	CUAPermissionFull         CUAPermissionMode = "full"
)

type AppSettings struct {
	AllowedDirectories []string          `json:"allowed_directories"`
	PermissionMode     PermissionMode    `json:"permission_mode"`
	CUAPermissionMode  CUAPermissionMode `json:"cua_permission_mode"`
	// AutoApproveL2 is kept for backward compatibility with older snapshots and
	// tests; it stays mirrored to (PermissionMode >= l2).
	AutoApproveL2      bool              `json:"auto_approve_l2"`
	MaxConcurrentTasks int               `json:"max_concurrent_tasks"`
	MaxTaskSteps       int      `json:"max_task_steps"`
	ASRProvider        string   `json:"asr_provider"`
	ASRCommand         string   `json:"asr_command"`
	ASRArgs            []string `json:"asr_args"`
	ASRTimeoutSeconds  int      `json:"asr_timeout_seconds"`
	WorkspaceRoot      string   `json:"workspace_root"`
	Theme              string   `json:"theme"`
	// MemoryAutoConsolidate defaults to true when absent. A pointer keeps
	// legacy stored settings (without the field) distinguishable from an
	// explicit opt-out.
	MemoryAutoConsolidate *bool `json:"memory_auto_consolidate,omitempty"`
	// HTTPProxy optionally overrides HTTP_PROXY/HTTPS_PROXY for web tools
	// (e.g. "http://127.0.0.1:7890" or "socks5://127.0.0.1:7890"). When empty,
	// web tools fall back to environment proxy variables.
	HTTPProxy string `json:"http_proxy,omitempty"`
	// NoProxy is an optional comma-separated list of hosts bypassing HTTPProxy.
	NoProxy string `json:"no_proxy,omitempty"`
}

// DetectedProxy describes a candidate local or system HTTP/SOCKS proxy found
// by probing environment variables, OS settings, and common local ports.
type DetectedProxy struct {
	URL    string `json:"url"`
	Label  string `json:"label"`
	Source string `json:"source"` // "system" | "env" | "port"
	Scheme string `json:"scheme"` // "http" | "https" | "socks5" | "socks5h"
}

type HealthStatus struct {
	Version          string `json:"version"`
	Status           string `json:"status"`
	DatabasePath     string `json:"database_path"`
	DataDirectory    string `json:"data_directory"`
	ActiveTasks      int    `json:"active_tasks"`
	PendingApprovals int    `json:"pending_approvals"`
	ToolsRegistered  int    `json:"tools_registered"`
	ModelConfigured  bool   `json:"model_configured"`
	ASRConfigured    bool   `json:"asr_configured"`
	StartedAt        int64  `json:"started_at"`
}

type DashboardSnapshot struct {
	Health        HealthStatus     `json:"health"`
	Conversations []Conversation   `json:"conversations"`
	Tasks         []Task           `json:"tasks"`
	Memories      []Memory         `json:"memories"`
	Schedules     []ScheduleJob    `json:"schedules"`
	Tools         []ToolDefinition `json:"tools"`
	Approvals     []Approval       `json:"approvals"`
	Models        []ModelConfig    `json:"models"`
	Settings      AppSettings      `json:"settings"`
	Notifications []Notification   `json:"notifications"`
}

// NewID returns a globally unique, sortable-enough identifier for a domain object.
func NewID(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		now := time.Now().UnixNano()
		return prefix + "_" + hex.EncodeToString([]byte(time.Now().String())) + hex.EncodeToString(b[:]) + string(rune(now%10))
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func NowMS() int64 { return time.Now().UnixMilli() }
