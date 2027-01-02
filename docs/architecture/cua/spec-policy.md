# Spec: cua-policy（Computer Use 策略与一次性授权）

> 所属倡议：[capability-map.md](capability-map.md)
> 模块 ID：`cua-policy`
> 依赖：无（基础模块）
> 状态：**已批准**（2027-01-02）

## Objective

为 `youyou` 的原生 Windows Computer Use 提供**独立、非模型可绕过**的安全策略与授权边界。参考 DSH `dsh-computer-use` 的 App/窗口级授权与 `operation-submit` / `operation-prepare` 生命周期钩子，同时无缝复用 `youyou` 现有的 [internal/security](../../../internal/security/policy.go) L0–L4 风险模型。

用户故事与验收目标：
1. 用户在一个任务中首次操控某个桌面应用（如 `notepad.exe`）时，仅需审批一次即可授权该任务在当前会话内继续对该应用执行普通 UI 操作（L1/L2），避免每点击一次都弹窗打断。
2. 授权绑定**任务 ID + 目标进程标识（归一化路径/可执行文件名 + PID 或窗口句柄族）**，任务结束或取消后自动失效，绝不跨任务泄露授权。
3. 密码输入框、系统凭据/安全对话框、UAC、锁屏、任务管理器提权界面以及系统敏感快捷键（如 `Ctrl+Alt+Del`、`Win+R`、`Win+X` 等）无论是否已授权目标应用，均被拦截（拒绝或升级为 L4 逐次审批）。
4. 每次 CUA 操作在提交和派发前都会触发统一的审计钩子，记录脱敏摘要（**绝不明文记录密码框或敏感输入内容**）。
5. 提供进程级全局急停开关（Emergency Stop），触发后立即拒绝后续所有 CUA 写操作并允许 `cua-backend` 中止正在派发的输入。

## Tech Stack

- 语言：Go 1.26.0（标准库为主）
- 复用包：`internal/security`、`pkg/types`
- 测试框架：Go 标准库 `testing`（`go test`）

## Commands

```powershell
# 运行本模块与安全策略单元测试
go test ./internal/security/... ./internal/cua/policy/... -count=1 -v

# 静态检查
go vet ./internal/security/... ./internal/cua/...

# 全量回归验证（含后端、internal/bus 与前端 typecheck/build）
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

## Project Structure

```text
internal/cua/policy/
  policy.go          # 核心契约：TargetApp, Operation, Decision, GrantStore, Hooks, Gate
  sensitive.go       # 敏感进程/窗口标题/控件类型（Password）/危险快捷键规则
  grant.go           # 任务级一次性授权存储（内存并发安全 + 可选事件回调）
  policy_test.go     # 授权隔离、敏感拦截、急停开关、审计脱敏单元测试
```

> 说明：`cua-policy` 保持纯 Go、无 Win32 UI 依赖，可在任意平台直接通过 `go test` 验证核心策略逻辑。后续 `cua-backend` 负责将真实窗口/控件元数据采集并填入 `Operation`。

## 接口边界契约（供 `cua-backend` 与 `cua-tools` 调用）

```go
// Package policy enforces non-bypassable Computer Use authorization,
// sensitive target blocking, lifecycle hooks, and emergency stop controls.
package policy

import (
	"context"
	"time"

	"github.com/snowtraces/youyou/pkg/types"
)

type Action string

const (
	ActionAllow           Action = "allow"
	ActionRequireApproval Action = "approve"
	ActionDeny            Action = "deny"
)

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
)

// Target 描述本次 CUA 操作的目标应用、窗口与可选控件信息。
type Target struct {
	ProcessName  string `json:"process_name"`  // 如 "notepad.exe"
	ProcessPath  string `json:"process_path"`  // 归一化绝对路径，尽量由 backend 填充
	PID          uint32 `json:"pid"`
	WindowTitle  string `json:"window_title"`
	WindowClass  string `json:"window_class"`
	HWND         uint64 `json:"hwnd"`
	ControlType  string `json:"control_type,omitempty"`
	IsPassword   bool   `json:"is_password,omitempty"`
	IsElevated   bool   `json:"is_elevated,omitempty"`
	IsSecureDesk bool   `json:"is_secure_desk,omitempty"`
}

type Operation struct {
	TaskID      string        `json:"task_id"`
	Kind        OperationKind `json:"kind"`
	Target      Target        `json:"target"`
	Text        string        `json:"-"`               // 原始输入文本，仅在 prepare 校验时可见，禁止直接进日志
	Keys        []string      `json:"keys,omitempty"`  // 组合键，如 ["ctrl", "c"]
	Background  bool          `json:"background"`      // 是否为后台非抢占模式
	RequestedAt time.Time     `json:"requested_at"`
}

type Decision struct {
	Action     Action          `json:"action"`
	Risk       types.RiskLevel `json:"risk"`
	Rule       string          `json:"rule"`
	Reason     string          `json:"reason"`
	GrantScope string          `json:"grant_scope,omitempty"` // 命中的一次性授权标识
	Redacted   bool            `json:"redacted,omitempty"`    // 审计摘要是否已脱敏
}
```

### 风险与授权矩阵

| 操作类型 | 未授权目标 | 已授权目标（同任务） | 敏感窗口/控件/高危键 |
|---|---|---|---|
| `list_windows` | Allow (L0) | Allow (L0) | 仅返回非敏感标识，不读取敏感正文 |
| `inspect_tree` / `screenshot` | Allow (L1) | Allow (L1) | 敏感安全桌面/UAC/凭据窗口 → Deny 或 L4 |
| `activate` / `scroll` / `click` / `uia_invoke` | RequireApproval (L2，请求 App 级授权) | Allow (L2) | 提权窗口/敏感进程 → Deny |
| `type_text` / `paste` / `uia_set_value` | RequireApproval (L2，请求 App 级授权) | Allow (L2) | `IsPassword=true` 或敏感输入框 → Deny |
| `key_combo`（普通编辑键） | RequireApproval (L2，请求 App 级授权) | Allow (L2) | `Ctrl+Alt+Del`、`Win+L` 等 → Deny；`Win+R`、`Alt+F4` 等 → L4 审批 |

## Code Style

遵循 `internal/security/policy.go` 现有风格：
- 并发安全使用 `sync.RWMutex`，锁内不做外部回调。
- 路径和进程名比较在 Windows 上使用大小写不敏感归一化（`strings.ToLower` + `filepath.Clean`）。
- 决策原因 `Reason` 使用简洁中文，规则名 `Rule` 使用点分小写英文（如 `cua.grant.hit`、`cua.deny.password_field`、`cua.estop.active`）。

```go
// GrantApp records a task-scoped one-time authorization for the target app.
func (s *GrantStore) GrantApp(taskID string, target Target) (Grant, error) {
	key, err := normalizeGrantKey(taskID, target)
	if err != nil {
		return Grant{}, err
	}
	grant := Grant{
		Scope:       key,
		TaskID:      strings.TrimSpace(taskID),
		ProcessName: strings.ToLower(strings.TrimSpace(target.ProcessName)),
		ProcessPath: normalizePath(target.ProcessPath),
		GrantedAt:   time.Now().UTC(),
	}
	s.mu.Lock()
	s.grants[key] = grant
	s.mu.Unlock()
	return grant, nil
}
```

## Testing Strategy

- 单元测试文件：`internal/cua/policy/policy_test.go`
- 必测场景：
  1. 首次写操作返回 `ActionRequireApproval`，`GrantApp` 后同任务同应用放行。
  2. 不同 `TaskID` 或不同 `ProcessName` / `ProcessPath` 不会复用授权。
  3. `RevokeTask` 后授权立即失效。
  4. `IsPassword=true`、`IsSecureDesk=true`、`IsElevated=true` 或敏感进程/窗口标题（如 KeePass、1Password、Windows Security、Credential UI）即使已授权也必须被拒绝或升级审批。
  5. 危险快捷键矩阵校验（禁止级 vs L4 逐次审批级 vs 普通编辑键）。
  6. 急停开关 `EmergencyStop(true)` 后，所有写操作立即 `ActionDeny`（rule: `cua.estop.active`），且恢复后正常。
  7. `operation-submit` / `operation-prepare` 钩子触发顺序正确，且 `type_text` / `paste` 的文本摘要在敏感/长文本情况下正确脱敏，不泄露明文密码。

## Boundaries

- **Always**：
  - 每次派发 CUA 动作前必须通过 `Gate.Submit` 与 `Gate.Prepare`。
  - 审计事件中的敏感输入内容强制脱敏（只记录长度/类型，不记录明文）。
  - 保持纯 Go 实现，零新增第三方依赖。
- **Ask first**：
  - 新增持久化的跨任务“信任应用白名单”（本期仅任务级内存授权）。
  - 放宽敏感进程或提权窗口默认拦截规则。
- **Never**：
  - 允许模型输出或 tool input JSON 自带 `risk_level` / `skip_approval` 字段来绕过策略。
  - 在 `cua-policy` 中直接执行 Win32 键鼠输入或截图。

## Success Criteria

- [ ] `internal/cua/policy` 可独立编译并通过全部单元测试（`go test ./internal/cua/policy/... -count=1` 全绿）。
- [ ] 任务级一次性授权、撤销、敏感目标拦截、危险快捷键分级、急停开关、审计脱敏 6 类核心场景均有覆盖测试。
- [ ] 现有 `internal/security` 测试与 `scripts/test.ps1` 回归无破坏。

## Open Questions

1. **进程级授权粒度**：一次性授权是否以 `TaskID + 归一化 ProcessPath`（无路径时回退 `ProcessName`）为准，允许操作该应用的多个窗口（例如弹窗对话框）？
   - *默认倾向*：允许同一应用进程族的普通子窗口，但提权/敏感对话框仍单独拦截。
2. **急停触发入口**：急停开关除 UI 按钮外，是否需要同时预留全局热键（例如 `Ctrl+Shift+Esc` 或 `Pause`）供 `cua-backend` 绑定？
   - *默认倾向*：本模块只提供 `SetEmergencyStop(bool, reason)` API，热键绑定留到 `cua-backend` / `cua-runtime` 确认。
