# Spec: cua-runtime（任务闭环、视觉复核与前端授权交互）

> 所属倡议：[CAPABILITY-MAP-cua.md](CAPABILITY-MAP-cua.md)
> 模块 ID：`cua-runtime`
> 依赖：`cua-vision`, `cua-tools`
> 状态：**已批准**（2027-01-02）

## Objective

将 `cua-policy`、`cua-vision`、`cua-backend`、`cua-tools` 集成进 `youyou` 的核心组合根 `internal/app.Core`、规划器 `internal/agent/planner`、任务引擎 `internal/task` 以及 React 前端，形成完整的 **“观察 → 授权 → 执行 → UIA/视觉复核”** 持久化任务闭环。

参考 Codex 与 DSH 的运行时实践：
- **有限闭环护栏**：防止死循环点击、失控高频操作和无限重试。
- **UIA 优先提示词引导**：规划器默认先调用 `computer.inspect_tree`，仅在 UIA 无法识别/定位时再调用 `computer.screenshot` + 坐标动作，显著降低 token 消耗与误操作率。
- **视觉自动降级**：若当前模型不支持图片（捕获 `model.ErrVisionUnsupported`），自动回退到纯 UIA 文本观察模式并向用户发出清晰提示。
- **可视化可控**：任务运行期间在 UI 展示当前授权应用列表、一键**急停（Emergency Stop）**按钮以及可选的操作前目标窗口预览图。

## Tech Stack

- 后端：Go 1.26.0（`internal/app`、`internal/task`、`internal/agent/planner`、`internal/api`）
- 前端：React 19 + TypeScript + Vite（`frontend/src/`）
- 事件通道：复用现有 `internal/bus` 与 `youyou:event` WebSocket/Wails 通道

## Commands

```powershell
# 后端全量测试（含 internal/bus）
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1

# 前端类型检查与构建
cd frontend
npm run typecheck
npm run build
```

## Project Structure

```text
internal/app/core.go                  # 装配 cua-policy Gate、cua-backend、cua-tools 并注册到 Registry
internal/task/                        # 注入 cua-policy TaskID 上下文、任务结束清理授权与临时截图、审批联动 GrantApp
internal/agent/planner/prompts.go     # 补充 CUA 规划约束（UIA 优先、不可信桌面内容警告、操作后复核）
internal/agent/planner/               # 支持将 computer.screenshot 产物通过 cua-vision 编码为多模态消息
internal/api/service.go               # 暴露 CUA 状态/急停/授权列表/撤销 Wails API（并在 frontend/bindings 同步）
frontend/src/
  components/                         # 任务详情中的 CUA 授权徽章与急停按钮、一次性授权审批文案
  pages/Settings*                     # 安全设置中新增 Computer Use 总开关与保留截图开关
```

## 接口与行为契约

### 1. API 新增方法（`internal/api.Service`）

- `GetCUAStatus() (CUAStatus, error)`：返回是否启用、后端可用性、急停状态、当前活跃授权列表。
- `SetCUAEmergencyStop(active bool, reason string) error`：触发或解除全局急停开关，同时广播 `cua:estop` 事件。
- `RevokeCUAGrant(taskID, scope string) error`：手动撤销某个任务内对某应用的授权。
- `GrantCUAApp(taskID string, target policy.Target) error`：由审批卡片“允许本任务操作此应用”动作调用（与 `ApproveTaskAction` 联动，不绕过审批状态机）。

### 2. 闭环与频率护栏默认值

| 参数 | 默认值 | 说明 |
|---|---|---|
| 单任务连续 CUA 写操作上限 | 20 步 | 超出后暂停任务并请求用户确认继续 |
| 单次操作最小间隔 | 150 ms | 防止高频连点压垮目标应用 |
| 同一动作连续失败重试上限 | 2 次 | 超过 2 次仍失败则停止并附带最新 UIA/截图状态上报 |
| `ErrElementStale` 自动重观察 | 最多 1 次 | 仅允许重新 `inspect_tree` 定位，不盲目重放点击 |
| 任务结束清理 | 立即 | 任务进入终态（Completed/Failed/Cancelled）时自动 `RevokeTask` 并清理临时截图 |

### 3. 前端体验约束

- 审批卡片明确区分普通工具审批与 **“应用级一次性授权”**（展示目标进程名、路径、窗口标题以及“本任务后续对该应用的普通操作将不再逐次确认；密码框与高危操作仍会拦截”）。
- 任务运行栏在涉及 `computer.*` 操作时显示醒目的 **急停按钮**。
- 设置页中增加 Computer Use 开关（默认关闭，需用户显式启用）。

## Code Style

- 遵循仓库现有约定：所有关键状态先写 SQLite 或持久化状态，再发 `internal/bus` 事件。
- 所有用户可见中文文案简洁、克制，准确提示权限与风险边界。
- 涉及跨文件改动时保持最小侵入，不重构无关的 Task Engine 或 Planner 逻辑。

## Testing Strategy

- 后端测试：
  - `internal/task` 新增 CUA 审批联动 `GrantApp`、终态自动 `RevokeTask`、步数护栏与急停中止测试。
  - `internal/agent/planner` 新增多模态截图注入与 `ErrVisionUnsupported` 自动降级纯 UIA 模式测试。
  - `internal/api` 新增 `GetCUAStatus`、`SetCUAEmergencyStop`、`RevokeCUAGrant` 单元测试。
- 前端验证：
  - `npm run typecheck` 与 `npm run build` 全绿。
  - `?mock=1` 预览验证一次性授权审批卡片、急停按钮与设置开关布局正常。

## Boundaries

- **Always**：
  - 任务进入终态时必须撤销该任务全部 CUA 授权并清理临时截图缓存。
  - 每次审批、授权、撤销、急停均记录事件/日志（敏感内容脱敏）。
  - 保持现有非 CUA 任务的规划与执行行为完全不变。
- **Ask first**：
  - 新增 SQLite 迁移表（如要持久化历史 CUA 审计表）。
  - 将 `computer.*` 默认改为开启状态。
  - 注册 Windows 全局系统热键。
- **Never**：
  - 在未收到用户审批的情况下由模型自动调用 `GrantCUAApp`。
  - 在没有 UIA/视觉复核证据时把连续失败的桌面动作标记为任务完成。

## Success Criteria

- [ ] 全量回归 `pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1` 通过。
- [ ] 在 Windows 真机启用 Computer Use 与支持视觉的模型后，完成端到端验收场景：
  1. 对未授权应用（如 `notepad.exe`）发起操作 → 弹出一次性授权审批 → 批准后同任务后续输入不再逐次弹窗。
  2. 尝试向密码框输入或发送禁止快捷键 → 被 `cua-policy` 拦截并记录脱敏审计。
  3. 切换至不支持视觉的模型 → 自动降级为纯 UIA 文本观察模式并继续完成控件操作。
  4. 任务运行中点击“急停” → 后续桌面写操作立即停止。
  5. 任务完成后 → 授权自动失效，临时截图清理。

## Open Questions

1. **审计持久化**：一期 CUA 审计事件是否直接复用现有 `task_events` 与 JSON Lines 日志（零数据库迁移），还是单独建一张 `cua_audit_logs` 表？
   - *默认倾向*：直接复用 `task_events` + `desktop.log`，保持零表结构变更。
2. **连续操作上限**：单任务默认 20 步 CUA 写操作后暂停确认，是否符合预期？
   - *默认倾向*：默认 20 步，后续可在设置中按需开放配置。
