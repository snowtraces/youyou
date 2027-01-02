# Spec: cua-tools（统一 Computer Use 工具契约）

> 所属倡议：[CAPABILITY-MAP-cua.md](CAPABILITY-MAP-cua.md)
> 模块 ID：`cua-tools`
> 依赖：`cua-policy`, `cua-backend`
> 状态：**已批准**（2027-01-02）

## Objective

将 `cua-backend` 的原生桌面操控能力封装为符合 `internal/tool.Tool` 契约的 `computer.*` 工具集，统一注册到 `internal/tool.Registry`，并无缝接入现有审批流（支持 App/窗口级一次性授权）。

工具列表（首期最小完备集）：
| 工具名 | 职责 | 基础风险 | 幂等性 |
|---|---|---|---|
| `computer.list_windows` | 枚举可见顶层窗口（进程名、PID、HWND、标题、边界、DPI） | L0 | 是 |
| `computer.inspect_tree` | 读取目标窗口的 UI Automation 结构化控件树（推荐优先使用） | L1 | 是 |
| `computer.screenshot` | 对目标窗口/区域/全屏截图，返回尺寸元数据与缩放后图片引用（供 `cua-runtime` 注入视觉模型） | L1 | 是 |
| `computer.element_action` | 对 UIA 控件执行 `invoke` / `set_value` / `toggle` / `scroll`（后台优先，最稳妥） | L2（需 App 一次性授权） | 否 |
| `computer.click` | 按归一化/窗口坐标点击（左/右/双击），仅在 UIA 不可用时兜底 | L2（需 App 一次性授权） | 否 |
| `computer.type_text` | 输入文本（优先前台/后台安全派发，敏感输入框拦截） | L2（需 App 一次性授权） | 否 |
| `computer.key_combo` | 发送快捷键组合（危险快捷键拦截或升级 L4） | L2（危险键升级 L4/拒绝） | 否 |
| `computer.scroll` | 在指定窗口/坐标滚动 | L2（需 App 一次性授权） | 否 |
| `computer.activate_window` | 激活指定窗口至前台（仅在必须使用前台焦点时调用） | L2（需 App 一次性授权） | 否 |

## Tech Stack

- 语言：Go 1.26.0
- 复用包：`internal/tool`、`internal/security`、`internal/cua/policy`、`internal/cua/backend`、`pkg/types`
- 测试框架：Go 标准库 `testing`

## Commands

```powershell
# 运行本模块与工具注册表单元测试
go test ./internal/tool/... ./internal/cua/tools/... -count=1 -v

# 静态检查
go vet ./internal/tool/... ./internal/cua/tools/...

# 全量回归验证
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

## Project Structure

```text
internal/cua/tools/
  tools.go        # NewAll(backend, gate) 构造全部 computer.* 工具适配器
  schema.go       # 严格的 JSON Schema 定义（additionalProperties: false）
  preview.go      # 实现 tool.Previewer 接口，生成审批卡片可读预览文本（敏感内容脱敏）
  tools_test.go   # Schema 校验、风险分级、Preview 脱敏、非可信标记与 Fake Backend 端到端测试
```

## 接口边界契约（与 `internal/tool` 和 `internal/task` 协同）

1. **统一输入校验**：所有工具 `InputSchema()` 强制 `"additionalProperties": false`，拒绝模型塞入未知字段（如 `risk_level`、`skip_approval`、`force`）。
2. **非可信标记**：`computer.list_windows`、`computer.inspect_tree`、`computer.screenshot` 的 `ToolResult.Metadata` 必须携带：
   ```go
   map[string]any{
       "untrusted":    true,
       "content_kind": "desktop-ui-content",
   }
   ```
   防止窗口标题/网页内容/应用文本中的 Prompt Injection 被模型误当作系统指令。
3. **Previewer 实现**：所有写工具实现 `tool.Previewer`，在审批卡片中清晰展示目标应用名、窗口标题、动作类型及脱敏参数（如 `向记事本（notepad.exe）控件 e12 写入文本（12 字符）`）。
4. **一次性授权联动**：工具层在 `ToolResult.Data` 与审批元数据中附带规范化的 `grant_scope`（来自 `cua-policy`），使 `cua-runtime` / 任务引擎在用户点击“允许此任务操作该应用”时自动调用 `gate.GrantApp(taskID, target)`。
5. **任务上下文传递**：工具通过 `ctx` 提取当前 `TaskID`（与 `security.WithWorkspace` 对称，在 `cua-policy` 或 `cua-tools` 中提供 `WithTaskID(ctx, taskID)`）；缺失 `TaskID` 时拒绝执行写操作。

## Code Style

遵循 `internal/tool/filesystem/filesystem.go` 与 `internal/tool/external/agent.go` 风格：
- 每个工具实现 `tool.Tool`、`tool.IdempotentTool`（读工具 true、写工具 false）、`tool.Previewer`（写工具）。
- 失败时返回 `ToolResult{Success: false, Error: "..."}` 而非中断整个任务引擎，让规划器能根据错误（如 `ErrElementStale`、`ErrBackgroundUnsupported`）自动重新观察或降级。

## Testing Strategy

- 单元测试：`internal/cua/tools/tools_test.go`
- 必测场景：
  1. 全部 9 个工具通过 `tool.Registry.Register` 的 Schema 编译校验，无重名、无缺失描述。
  2. 传入多余字段（如 `{"hwnd":1,"skip_approval":true}`）被 `Registry.Validate` 拦截。
  3. 读工具返回 `Metadata["untrusted"] == true` 且 `Idempotent() == true`；写工具 `Idempotent() == false`。
  4. `type_text` 的 `Preview()` 对长文本或疑似凭据输出长度/脱敏摘要，不暴露敏感明文。
  5. `ctx` 缺少 `TaskID` 时，写工具明确返回拒绝错误，不会调用 `backend`。

## Boundaries

- **Always**：
  - 所有工具名统一使用 `computer.` 前缀。
  - 所有输入 Schema 强制 `additionalProperties: false`。
  - 所有桌面观测结果标记 `untrusted: true`。
- **Ask first**：
  - 新增涉及系统级操作（如关机、注册表、服务管理）的 `computer.*` 工具。
  - 将 `computer.*` 写工具标记为可自动重试（`Idempotent() == true`）。
- **Never**：
  - 在 `cua-tools` 中绕过 `cua-policy.Gate` 直接操作 `backend`。
  - 在 `ToolResult.Output` 中直接塞入数 MB 的 base64 原始图片（图片字节通过受控内存/临时缓存句柄交给 `cua-runtime` 走 `cua-vision`）。

## Success Criteria

- [ ] `internal/cua/tools` 全部 9 个工具可注册进 `internal/tool.Registry`。
- [ ] `go test ./internal/cua/tools/... -count=1` 全部通过。
- [ ] 风险等级、非可信标记、Preview 脱敏、多余字段拦截与 `TaskID` 必填约束均有测试覆盖。

## Open Questions

1. **工具开关默认状态**：`computer.*` 工具集是否默认注册并在「工具」页可见，但默认处于**关闭（或需用户在设置中启用 Computer Use）**状态，以降低初次使用误触发桌面操作风险？
   - *默认倾向*：默认注册且可在设置/工具页一键开启，默认关闭，开启后对当前桌面生效。
2. **截图临时存储**：`computer.screenshot` 生成的图片是仅保存在内存中供当前任务步骤消费（任务结束即清理），还是同时保留脱敏缩略图在 `%APPDATA%\YOUYOU\cua-cache\<task-id>\` 供任务详情回放？
   - *默认倾向*：默认仅在任务运行期间保留受控临时截图供 `cua-vision` 与 UI 实时查看，任务完成后自动清理（可配置保留用于排障）。
