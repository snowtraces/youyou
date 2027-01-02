// Package browserpolicy enforces authorization, sensitive target/page blocking,
// expression evaluation approval, and sanitized auditing for Browser, Electron,
// and Node.js CDP operations.
//
// It shares the process-wide emergency stop state with internal/cua/policy.Gate
// so one kill switch immediately halts both native desktop and browser actions.
package browserpolicy

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/snowtraces/youyou/internal/cua/cdp"
	"github.com/snowtraces/youyou/internal/cua/policy"
	"github.com/snowtraces/youyou/pkg/types"
)

// OperationKind identifies a discrete browser/Electron/Node operation.
type OperationKind string

const (
	OpListTargets OperationKind = "list_targets"
	OpSnapshot    OperationKind = "snapshot"
	OpScreenshot  OperationKind = "screenshot"
	OpConsole     OperationKind = "console"
	OpNetwork     OperationKind = "network"

	OpAttach   OperationKind = "attach"
	OpLaunch   OperationKind = "launch"
	OpNavigate OperationKind = "navigate"
	OpClick    OperationKind = "click"
	OpTypeText OperationKind = "type_text"
	OpSelect   OperationKind = "select"
	OpScroll   OperationKind = "scroll"
	OpKeyPress OperationKind = "key_press"
	OpNewTab   OperationKind = "new_tab"
	OpCloseTab OperationKind = "close_tab"
	OpEvaluate OperationKind = "evaluate"
)

// IsWrite reports whether kind mutates browser/runtime state.
func (k OperationKind) IsWrite() bool {
	switch k {
	case OpListTargets, OpSnapshot, OpScreenshot, OpConsole, OpNetwork:
		return false
	default:
		return true
	}
}

// Target describes the target CDP endpoint, runtime kind, and page context.
type Target struct {
	Endpoint    string         `json:"endpoint,omitempty"`
	IsLoopback  bool           `json:"is_loopback"`
	TargetID    string         `json:"target_id,omitempty"`
	TargetKind  cdp.TargetKind `json:"target_kind,omitempty"`
	URL         string         `json:"url,omitempty"`
	Title       string         `json:"title,omitempty"`
	DailyProf   bool           `json:"daily_profile,omitempty"`
	IsPassword  bool           `json:"is_password,omitempty"`
	ControlName string         `json:"control_name,omitempty"`
}

// Operation is the policy evaluation payload for one browser/Node action.
// Text and Expression are excluded from JSON serialization to prevent accidental
// secret leakage in logs.
type Operation struct {
	TaskID      string        `json:"task_id"`
	Kind        OperationKind `json:"kind"`
	Target      Target        `json:"target"`
	Text        string        `json:"-"`
	Expression  string        `json:"-"`
	RequestedAt time.Time     `json:"requested_at"`
}

// AuditEvent is emitted on submission and immediately before dispatch.
type AuditEvent struct {
	Phase       string            `json:"phase"`
	TaskID      string            `json:"task_id"`
	Kind        OperationKind     `json:"kind"`
	Target      Target            `json:"target"`
	TextLength  int               `json:"text_length,omitempty"`
	TextSummary string            `json:"text_summary,omitempty"`
	Decision    policy.Decision   `json:"decision"`
	Timestamp   time.Time         `json:"timestamp"`
}

// Hooks receives sanitized browser policy audit events.
type Hooks struct {
	OnSubmit  func(event AuditEvent)
	OnPrepare func(event AuditEvent)
}

// Grant represents a task-scoped one-time grant for a browser origin or target.
type Grant struct {
	TaskID      string    `json:"task_id"`
	Scope       string    `json:"scope"`
	Endpoint    string    `json:"endpoint,omitempty"`
	URL         string    `json:"url,omitempty"`
	GrantedAt   time.Time `json:"granted_at"`
}

// Gate coordinates browser/Electron/Node authorization, sensitive checks,
// expression evaluation gating, and emergency stop enforcement.
type Gate struct {
	desktopGate *policy.Gate

	mu     sync.RWMutex
	hooks  Hooks
	grants map[string]map[string]Grant // taskID -> scope -> Grant
}

// NewGate constructs a browser policy Gate linked to an optional native CUA Gate.
func NewGate(desktopGate *policy.Gate, hooks Hooks) *Gate {
	return &Gate{
		desktopGate: desktopGate,
		hooks:       hooks,
		grants:      make(map[string]map[string]Grant),
	}
}

// ScopeFor computes a normalized task-scoped grant key from target.
func ScopeFor(target Target) string {
	if raw := strings.TrimSpace(target.URL); raw != "" {
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return fmt.Sprintf("origin|%s://%s", strings.ToLower(u.Scheme), strings.ToLower(u.Host))
		}
	}
	ep := strings.ToLower(strings.TrimSpace(target.Endpoint))
	if ep != "" && target.TargetID != "" {
		return fmt.Sprintf("target|%s|%s", ep, strings.TrimSpace(target.TargetID))
	}
	if ep != "" {
		return "endpoint|" + ep
	}
	return ""
}

// GrantTarget records a one-time task-scoped grant for ordinary page interactions.
// It never bypasses password blocking, sensitive browser pages, or evaluate approval.
func (g *Gate) GrantTarget(taskID string, target Target) (Grant, bool) {
	tid := strings.TrimSpace(taskID)
	scope := ScopeFor(target)
	if tid == "" || scope == "" {
		return Grant{}, false
	}
	grant := Grant{
		TaskID:    tid,
		Scope:     scope,
		Endpoint:  target.Endpoint,
		URL:       target.URL,
		GrantedAt: time.Now().UTC(),
	}
	g.mu.Lock()
	if g.grants[tid] == nil {
		g.grants[tid] = make(map[string]Grant)
	}
	g.grants[tid][scope] = grant
	g.mu.Unlock()
	return grant, true
}

// RevokeTask removes all browser grants owned by taskID.
func (g *Gate) RevokeTask(taskID string) int {
	tid := strings.TrimSpace(taskID)
	g.mu.Lock()
	n := len(g.grants[tid])
	delete(g.grants, tid)
	g.mu.Unlock()
	return n
}

// ListGrants returns active browser grants (optionally filtered by scope/taskID).
func (g *Gate) ListGrants(scopeID string) []Grant {
	filter := strings.TrimSpace(scopeID)
	g.mu.RLock()
	out := make([]Grant, 0)
	for tid, byScope := range g.grants {
		if filter != "" && tid != filter {
			continue
		}
		for _, gr := range byScope {
			out = append(out, gr)
		}
	}
	g.mu.RUnlock()
	return out
}

// RevokeGrant removes a single browser grant within scopeID.
func (g *Gate) RevokeGrant(scopeID, scope string) bool {
	tid := strings.TrimSpace(scopeID)
	scope = strings.TrimSpace(scope)
	if tid == "" || scope == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	byScope := g.grants[tid]
	if byScope == nil {
		return false
	}
	if _, ok := byScope[scope]; !ok {
		return false
	}
	delete(byScope, scope)
	if len(byScope) == 0 {
		delete(g.grants, tid)
	}
	return true
}

// HasGrant checks whether taskID has an active grant matching target.
func (g *Gate) HasGrant(taskID string, target Target) bool {
	tid := strings.TrimSpace(taskID)
	scope := ScopeFor(target)
	if tid == "" || scope == "" {
		return false
	}
	g.mu.RLock()
	_, ok := g.grants[tid][scope]
	g.mu.RUnlock()
	return ok
}

// Submit evaluates an operation at submission time and emits OnSubmit.
func (g *Gate) Submit(ctx context.Context, op Operation) policy.Decision {
	return g.check("submit", ctx, op)
}

// Prepare re-evaluates an operation immediately before dispatch and emits OnPrepare.
func (g *Gate) Prepare(ctx context.Context, op Operation) policy.Decision {
	return g.check("prepare", ctx, op)
}

func (g *Gate) check(phase string, ctx context.Context, op Operation) policy.Decision {
	if strings.TrimSpace(op.TaskID) == "" {
		op.TaskID = policy.ScopeIDFromContext(ctx)
	}
	if op.RequestedAt.IsZero() {
		op.RequestedAt = time.Now().UTC()
	}

	decision := g.evaluate(op)

	g.mu.RLock()
	hooks := g.hooks
	g.mu.RUnlock()

	ev := buildAuditEvent(phase, op, decision)
	if phase == "submit" && hooks.OnSubmit != nil {
		hooks.OnSubmit(ev)
	} else if phase == "prepare" && hooks.OnPrepare != nil {
		hooks.OnPrepare(ev)
	}
	return decision
}

func (g *Gate) evaluate(op Operation) policy.Decision {
	isWrite := op.Kind.IsWrite()
	scope := ScopeFor(op.Target)

	// 1. Shared emergency stop immediately blocks every mutating operation.
	if isWrite && g.desktopGate != nil {
		if es := g.desktopGate.EmergencyStop(); es.Active {
			reason := "Computer Use 急停已激活，已拒绝浏览器/Node 操作"
			if es.Reason != "" {
				reason += "：" + es.Reason
			}
			return policy.Decision{
				Action:     policy.ActionDeny,
				Risk:       types.RiskL4,
				Rule:       "browser.estop.active",
				Reason:     reason,
				GrantScope: scope,
				Redacted:   true,
			}
		}
	}

	// 2. Write operations require a task ID for authorization scoping.
	if isWrite && strings.TrimSpace(op.TaskID) == "" {
		return policy.Decision{
			Action:   policy.ActionDeny,
			Risk:     types.RiskL3,
			Rule:     "browser.task_id.missing",
			Reason:   policy.ErrTaskIDRequired.Error(),
			Redacted: shouldRedact(op),
		}
	}

	// 3. Hard block password inputs and browser credential/password manager pages.
	if op.Target.IsPassword && (op.Kind == OpTypeText || op.Kind == OpKeyPress) {
		return policy.Decision{
			Action:     policy.ActionDeny,
			Risk:       types.RiskL4,
			Rule:       "browser.sensitive.password",
			Reason:     "检测到密码输入框，已拒绝自动输入",
			GrantScope: scope,
			Redacted:   true,
		}
	}
	if isSensitiveBrowserURL(op.Target.URL) {
		return policy.Decision{
			Action:     policy.ActionDeny,
			Risk:       types.RiskL4,
			Rule:       "browser.sensitive.page",
			Reason:     "目标页面属于浏览器密码/凭据管理敏感页面，已拒绝操作",
			GrantScope: scope,
			Redacted:   true,
		}
	}

	// 4. Read-only observations.
	if !isWrite {
		risk := types.RiskL1
		if op.Kind == OpListTargets {
			risk = types.RiskL0
		}
		return policy.Decision{
			Action:     policy.ActionAllow,
			Risk:       risk,
			Rule:       "browser.read.observe",
			Reason:     "只读浏览器/目标观察自动放行",
			GrantScope: scope,
		}
	}

	// 5. Full CUA permission mode skips normal write approvals (including evaluate).
	mode := types.CUAPermissionConversation
	if g.desktopGate != nil {
		mode = g.desktopGate.Mode()
	}
	if mode == types.CUAPermissionFull {
		return policy.Decision{
			Action:     policy.ActionAllow,
			Risk:       types.RiskL2,
			Rule:       "browser.mode.full",
			Reason:     "CUA 完全权限模式自动放行",
			GrantScope: scope,
			Redacted:   shouldRedact(op),
		}
	}

	// 6. Runtime.evaluate / Node code execution follows conversation-scoped CUA approval.
	if op.Kind == OpEvaluate {
		risk := types.RiskL3
		rule := "browser.evaluate.approval"
		reason := "首次执行 JS / Node 表达式，需授予当前对话操作权限"
		if isHighRiskExpression(op.Expression) {
			risk = types.RiskL4
			rule = "browser.evaluate.high_risk"
			reason = "首次执行涉及 Cookie/存储/系统进程/环境变量等高危表达式，需授予当前对话操作权限"
		}
		if !op.Target.IsLoopback && op.Target.Endpoint != "" {
			reason += "（远程调试端点）"
		}
		if g.HasGrant(op.TaskID, op.Target) {
			return policy.Decision{
				Action:     policy.ActionAllow,
				Risk:       risk,
				Rule:       "browser.grant.hit.evaluate",
				Reason:     "命中当前对话浏览器/Node 授权",
				GrantScope: scope,
				Redacted:   true,
			}
		}
		return policy.Decision{
			Action:     policy.ActionRequireApproval,
			Risk:       risk,
			Rule:       rule,
			Reason:     reason,
			GrantScope: scope,
			Redacted:   true,
		}
	}

	// 7. Launching/attaching with daily user profile follows conversation-scoped grant.
	if op.Target.DailyProf && (op.Kind == OpLaunch || op.Kind == OpAttach) {
		if g.HasGrant(op.TaskID, op.Target) {
			return policy.Decision{
				Action:     policy.ActionAllow,
				Risk:       types.RiskL3,
				Rule:       "browser.grant.hit.daily_profile",
				Reason:     "命中当前对话日常浏览器 Profile 授权",
				GrantScope: scope,
				Redacted:   shouldRedact(op),
			}
		}
		return policy.Decision{
			Action:     policy.ActionRequireApproval,
			Risk:       types.RiskL3,
			Rule:       "browser.daily_profile.approval",
			Reason:     "即将复用日常浏览器 Profile（含已有登录态/Cookie），需授予当前对话操作权限",
			GrantScope: scope,
			Redacted:   shouldRedact(op),
		}
	}

	// 8. Conversation-scoped grant for ordinary browser/Electron interactions.
	if g.HasGrant(op.TaskID, op.Target) {
		return policy.Decision{
			Action:     policy.ActionAllow,
			Risk:       types.RiskL2,
			Rule:       "browser.grant.hit",
			Reason:     "命中当前对话浏览器/目标授权",
			GrantScope: scope,
			Redacted:   shouldRedact(op),
		}
	}

	reason := "首次操作该站点或调试目标，需授予当前对话操作权限"
	if !op.Target.IsLoopback && op.Target.Endpoint != "" {
		reason += "（远程调试端点）"
	}
	return policy.Decision{
		Action:     policy.ActionRequireApproval,
		Risk:       types.RiskL2,
		Rule:       "browser.grant.required",
		Reason:     reason,
		GrantScope: scope,
		Redacted:   shouldRedact(op),
	}
}

func isSensitiveBrowserURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	if u == "" {
		return false
	}
	for _, pat := range []string{
		"chrome://settings/passwords",
		"chrome://password-manager",
		"edge://settings/passwords",
		"edge://wallet",
		"brave://settings/passwords",
		"brave://password-manager",
		"chrome://settings/cookies",
		"edge://settings/cookies",
	} {
		if strings.HasPrefix(u, pat) {
			return true
		}
	}
	return false
}

func isHighRiskExpression(expr string) bool {
	lower := strings.ToLower(expr)
	for _, kw := range []string{
		"document.cookie",
		"localstorage",
		"sessionstorage",
		"indexeddb",
		"process.env",
		"child_process",
		"require(",
		"fs.",
		"globalThis.process",
		"process.mainmodule",
	} {
		if strings.Contains(lower, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

func shouldRedact(op Operation) bool {
	return op.Target.IsPassword || op.Text != "" || op.Expression != ""
}

func buildAuditEvent(phase string, op Operation, decision policy.Decision) AuditEvent {
	textLen := len([]rune(op.Text))
	if op.Kind == OpEvaluate {
		textLen = len([]rune(op.Expression))
	}
	summary := ""
	if op.Target.IsPassword {
		summary = "[已屏蔽密码输入]"
	} else if op.Kind == OpEvaluate && textLen > 0 {
		summary = fmt.Sprintf("[已脱敏表达式，%d 字符]", textLen)
	} else if textLen > 0 {
		summary = fmt.Sprintf("[已脱敏文本，%d 字符]", textLen)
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
		TextLength:  textLen,
		TextSummary: summary,
		Decision:    decision,
		Timestamp:   time.Now().UTC(),
	}
}
