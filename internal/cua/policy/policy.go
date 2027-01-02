// Package policy enforces non-bypassable Computer Use authorization,
// sensitive target blocking, lifecycle audit hooks, and emergency stop controls.
//
// It is intentionally pure Go with zero Win32 UI dependencies so all policy
// logic can be unit-tested on any platform.
package policy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

// Action is the policy outcome for one Computer Use operation.
type Action string

const (
	ActionAllow           Action = "allow"
	ActionRequireApproval Action = "approve"
	ActionDeny            Action = "deny"
)

// OperationKind identifies a discrete desktop action.
type OperationKind string

const (
	OpListWindows OperationKind = "list_windows"
	OpInspectTree OperationKind = "inspect_tree"
	OpScreenshot  OperationKind = "screenshot"
	OpActivate    OperationKind = "activate"
	OpClick       OperationKind = "click"
	OpTypeText    OperationKind = "type_text"
	OpKeyCombo    OperationKind = "key_combo"
	OpScroll      OperationKind = "scroll"
	OpPaste       OperationKind = "paste"
	OpUIAInvoke   OperationKind = "uia_invoke"
	OpUIASetValue OperationKind = "uia_set_value"
	OpUIAToggle   OperationKind = "uia_toggle"
	OpUIAScroll   OperationKind = "uia_scroll"
)

// IsWrite reports whether kind mutates desktop state or focus.
func (k OperationKind) IsWrite() bool {
	switch k {
	case OpListWindows, OpInspectTree, OpScreenshot:
		return false
	default:
		return true
	}
}

// Target describes the target application, window, and optional UI control.
type Target struct {
	ProcessName  string `json:"process_name"`
	ProcessPath  string `json:"process_path,omitempty"`
	PID          uint32 `json:"pid,omitempty"`
	WindowTitle  string `json:"window_title,omitempty"`
	WindowClass  string `json:"window_class,omitempty"`
	HWND         uint64 `json:"hwnd,omitempty"`
	ControlType  string `json:"control_type,omitempty"`
	ControlName  string `json:"control_name,omitempty"`
	IsPassword   bool   `json:"is_password,omitempty"`
	IsElevated   bool   `json:"is_elevated,omitempty"`
	IsSecureDesk bool   `json:"is_secure_desk,omitempty"`
}

// Operation is the policy evaluation payload for one Computer Use action.
// Text is excluded from JSON serialization so raw user input is never logged
// accidentally.
type Operation struct {
	TaskID      string        `json:"task_id"`
	Kind        OperationKind `json:"kind"`
	Target      Target        `json:"target"`
	Text        string        `json:"-"`
	Keys        []string      `json:"keys,omitempty"`
	Background  bool          `json:"background"`
	RequestedAt time.Time     `json:"requested_at"`
}

// Decision is the non-bypassable outcome returned by Gate.
type Decision struct {
	Action     Action          `json:"action"`
	Risk       types.RiskLevel `json:"risk"`
	Rule       string          `json:"rule"`
	Reason     string          `json:"reason"`
	GrantScope string          `json:"grant_scope,omitempty"`
	Redacted   bool            `json:"redacted,omitempty"`
}

// AuditEvent is emitted to lifecycle hooks on operation submission and right
// before dispatch. TextSummary is always redacted for sensitive or long inputs.
type AuditEvent struct {
	Phase       string        `json:"phase"` // "submit" or "prepare"
	TaskID      string        `json:"task_id"`
	Kind        OperationKind `json:"kind"`
	Target      Target        `json:"target"`
	Keys        []string      `json:"keys,omitempty"`
	TextLength  int           `json:"text_length,omitempty"`
	TextSummary string        `json:"text_summary,omitempty"`
	Background  bool          `json:"background"`
	Decision    Decision      `json:"decision"`
	Timestamp   time.Time     `json:"timestamp"`
}

// Hooks receives sanitized lifecycle notifications.
type Hooks struct {
	OnSubmit  func(event AuditEvent)
	OnPrepare func(event AuditEvent)
}

// EmergencyState reports the current process-wide emergency stop state.
type EmergencyState struct {
	Active    bool      `json:"active"`
	Reason    string    `json:"reason,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// ErrEmergencyStop is returned when an operation is blocked by the kill switch.
var ErrEmergencyStop = errors.New("Computer Use 急停已激活，已阻止操作")

// ErrTaskIDRequired is returned when a write operation lacks a task context.
var ErrTaskIDRequired = errors.New("缺少任务 ID，拒绝执行 Computer Use 写操作")

type taskIDContextKey struct{}
type scopeIDContextKey struct{}

// WithTaskID binds a task ID to ctx for Computer Use policy checks.
func WithTaskID(ctx context.Context, taskID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, taskIDContextKey{}, strings.TrimSpace(taskID))
}

// TaskIDFromContext extracts the task ID bound by WithTaskID.
func TaskIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(taskIDContextKey{}).(string)
	return strings.TrimSpace(id)
}

// WithScopeID binds a conversation-scoped authorization key (falling back to
// task ID when a task has no conversation) for CUA grants.
func WithScopeID(ctx context.Context, scopeID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, scopeIDContextKey{}, strings.TrimSpace(scopeID))
}

// ScopeIDFromContext extracts the authorization scope ID bound by WithScopeID,
// falling back to TaskIDFromContext when unset.
func ScopeIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, _ := ctx.Value(scopeIDContextKey{}).(string); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return TaskIDFromContext(ctx)
}

// Gate coordinates conversation-scoped app grants, CUA permission mode
// (conversation vs full), sensitive target blocking, emergency stop controls,
// and audit hooks. It is safe for concurrent use.
type Gate struct {
	grants *GrantStore

	mu    sync.RWMutex
	mode  types.CUAPermissionMode
	estop EmergencyState
	hooks Hooks
}

// NewGate constructs a Gate with a fresh GrantStore in conversation mode.
func NewGate(hooks Hooks) *Gate {
	return &Gate{
		grants: NewGrantStore(),
		mode:   types.CUAPermissionConversation,
		hooks:  hooks,
	}
}

// SetMode sets the shared CUA permission mode (conversation or full).
func (g *Gate) SetMode(mode types.CUAPermissionMode) {
	switch strings.ToLower(strings.TrimSpace(string(mode))) {
	case string(types.CUAPermissionFull):
		mode = types.CUAPermissionFull
	default:
		mode = types.CUAPermissionConversation
	}
	g.mu.Lock()
	g.mode = mode
	g.mu.Unlock()
}

// Mode returns the current CUA permission mode.
func (g *Gate) Mode() types.CUAPermissionMode {
	g.mu.RLock()
	mode := g.mode
	g.mu.RUnlock()
	if mode == "" {
		return types.CUAPermissionConversation
	}
	return mode
}

// SetHooks replaces the lifecycle audit hooks.
func (g *Gate) SetHooks(hooks Hooks) {
	g.mu.Lock()
	g.hooks = hooks
	g.mu.Unlock()
}

// SetEmergencyStop toggles the global Computer Use kill switch.
func (g *Gate) SetEmergencyStop(active bool, reason string) EmergencyState {
	state := EmergencyState{
		Active:    active,
		Reason:    strings.TrimSpace(reason),
		UpdatedAt: time.Now().UTC(),
	}
	g.mu.Lock()
	g.estop = state
	g.mu.Unlock()
	return state
}

// EmergencyStop returns the current emergency stop state.
func (g *Gate) EmergencyStop() EmergencyState {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.estop
}

// GrantApp grants one-time task-scoped authorization for normal UI actions on
// the target app. Sensitive controls and dangerous shortcuts remain blocked.
func (g *Gate) GrantApp(taskID string, target Target) (Grant, error) {
	return g.grants.GrantApp(taskID, target)
}

// RevokeGrant removes a specific grant scope within a task.
func (g *Gate) RevokeGrant(taskID, scope string) bool {
	return g.grants.Revoke(taskID, scope)
}

// RevokeTask removes all grants owned by taskID.
func (g *Gate) RevokeTask(taskID string) int {
	return g.grants.RevokeTask(taskID)
}

// ListGrants returns all active grants (optionally filtered by taskID).
func (g *Gate) ListGrants(taskID string) []Grant {
	return g.grants.List(taskID)
}

// ScopeFor returns the normalized grant scope key for taskID and target.
func ScopeFor(taskID string, target Target) (string, error) {
	return normalizeGrantKey(taskID, target)
}

// Submit evaluates an operation when first submitted and emits OnSubmit.
func (g *Gate) Submit(ctx context.Context, op Operation) Decision {
	return g.check("submit", ctx, op)
}

// Prepare re-evaluates an operation immediately before dispatching native input
// and emits OnPrepare. Callers must abort dispatch if Decision.Action != ActionAllow.
func (g *Gate) Prepare(ctx context.Context, op Operation) Decision {
	return g.check("prepare", ctx, op)
}

func (g *Gate) check(phase string, ctx context.Context, op Operation) Decision {
	if strings.TrimSpace(op.TaskID) == "" {
		op.TaskID = ScopeIDFromContext(ctx)
	}
	if op.RequestedAt.IsZero() {
		op.RequestedAt = time.Now().UTC()
	}

	g.mu.RLock()
	estop := g.estop
	mode := g.mode
	hooks := g.hooks
	g.mu.RUnlock()
	if mode == "" {
		mode = types.CUAPermissionConversation
	}

	decision := g.evaluate(op, estop, mode)
	event := buildAuditEvent(phase, op, decision)

	switch phase {
	case "submit":
		if hooks.OnSubmit != nil {
			hooks.OnSubmit(event)
		}
	case "prepare":
		if hooks.OnPrepare != nil {
			hooks.OnPrepare(event)
		}
	}
	return decision
}

func (g *Gate) evaluate(op Operation, estop EmergencyState, mode types.CUAPermissionMode) Decision {
	isWrite := op.Kind.IsWrite()
	scope, _ := normalizeGrantKey(op.TaskID, op.Target)

	// 1. Global emergency stop immediately blocks every mutating operation.
	if isWrite && estop.Active {
		reason := "Computer Use 急停已激活，已拒绝写操作"
		if estop.Reason != "" {
			reason = reason + "：" + estop.Reason
		}
		return Decision{
			Action:     ActionDeny,
			Risk:       types.RiskL4,
			Rule:       "cua.estop.active",
			Reason:     reason,
			GrantScope: scope,
			Redacted:   shouldRedactText(op),
		}
	}

	// 2. Write operations require a valid task id for authorization scoping.
	if isWrite && strings.TrimSpace(op.TaskID) == "" {
		return Decision{
			Action:   ActionDeny,
			Risk:     types.RiskL3,
			Rule:     "cua.task_id.missing",
			Reason:   ErrTaskIDRequired.Error(),
			Redacted: shouldRedactText(op),
		}
	}

	// 3. Hard block sensitive desktops, elevated windows, and password controls.
	if rule, reason, blocked := checkSensitiveTarget(op); blocked {
		return Decision{
			Action:     ActionDeny,
			Risk:       types.RiskL4,
			Rule:       rule,
			Reason:     reason,
			GrantScope: scope,
			Redacted:   true,
		}
	}

	// 4. Read-only observations.
	switch op.Kind {
	case OpListWindows:
		return Decision{
			Action: ActionAllow,
			Risk:   types.RiskL0,
			Rule:   "cua.read.windows",
			Reason: "只读窗口枚举自动放行",
		}
	case OpInspectTree, OpScreenshot:
		return Decision{
			Action:     ActionAllow,
			Risk:       types.RiskL1,
			Rule:       "cua.read.observe",
			Reason:     "非敏感窗口的只读 UIA/截图观察自动放行",
			GrantScope: scope,
		}
	}

	// 5. Key combination classification overrides app grants for hard-deny combos.
	if op.Kind == OpKeyCombo {
		if action, risk, rule, reason, hit := classifyKeyCombo(op.Keys); hit {
			if action == ActionDeny || mode != types.CUAPermissionFull {
				return Decision{
					Action:     action,
					Risk:       risk,
					Rule:       rule,
					Reason:     reason,
					GrantScope: scope,
					Redacted:   shouldRedactText(op),
				}
			}
		}
	}

	// 6. Full CUA permission skips normal write approvals.
	if mode == types.CUAPermissionFull {
		return Decision{
			Action:     ActionAllow,
			Risk:       types.RiskL2,
			Rule:       "cua.mode.full",
			Reason:     fmt.Sprintf("CUA 完全权限模式自动放行（%s）", displayTargetName(op.Target)),
			GrantScope: scope,
			Redacted:   shouldRedactText(op),
		}
	}

	// 7. Check conversation-scoped app grant.
	if scope != "" && g.grants.Has(op.TaskID, op.Target) {
		return Decision{
			Action:     ActionAllow,
			Risk:       types.RiskL2,
			Rule:       "cua.grant.hit",
			Reason:     fmt.Sprintf("命中对话级应用授权（%s）", displayTargetName(op.Target)),
			GrantScope: scope,
			Redacted:   shouldRedactText(op),
		}
	}

	// 8. First write operation against an ungranted app requires conversation approval.
	return Decision{
		Action:     ActionRequireApproval,
		Risk:       types.RiskL2,
		Rule:       "cua.grant.required",
		Reason:     fmt.Sprintf("首次操作应用 %s，需授予当前对话操作权限", displayTargetName(op.Target)),
		GrantScope: scope,
		Redacted:   shouldRedactText(op),
	}
}

func displayTargetName(t Target) string {
	name := strings.TrimSpace(t.ProcessName)
	if name == "" {
		name = strings.TrimSpace(t.WindowTitle)
	}
	if name == "" {
		return "未知应用"
	}
	return name
}

func shouldRedactText(op Operation) bool {
	if op.Target.IsPassword {
		return true
	}
	switch op.Kind {
	case OpTypeText, OpPaste, OpUIASetValue:
		return op.Text != ""
	default:
		return false
	}
}

func buildAuditEvent(phase string, op Operation, decision Decision) AuditEvent {
	// Never leak raw typed/pasted content into audit events; record length only.
	textLen := len([]rune(op.Text))
	summary := ""
	if textLen > 0 {
		if op.Target.IsPassword {
			summary = "[已屏蔽密码输入]"
		} else {
			summary = fmt.Sprintf("[已脱敏文本，%d 字符]", textLen)
		}
	}
	target := op.Target
	if target.IsPassword {
		target.ControlName = "[密码控件]"
	}
	return AuditEvent{
		Phase:       phase,
		TaskID:      op.TaskID,
		Kind:        op.Kind,
		Target:      target,
		Keys:        append([]string(nil), op.Keys...),
		TextLength:  textLen,
		TextSummary: summary,
		Background:  op.Background,
		Decision:    decision,
		Timestamp:   time.Now().UTC(),
	}
}
