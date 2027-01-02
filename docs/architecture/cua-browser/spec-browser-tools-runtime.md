# Spec: browser-tools & browser-runtime（工具适配器与运行时集成）

> 所属倡议：[capability-map.md](capability-map.md)
> 模块 ID：`browser-tools`、`browser-runtime`
> 依赖：`browser-dom`, `browser-session`, `browser-policy`
> 状态：**已实现**（2027-01-02）

## Objective

- **`browser-tools`**（`internal/cua/browsertools`）：将 `internal/cua/browser.Manager` 封装为 14 个 `browser.*` 工具，严格 JSON Schema（`additionalProperties: false`）、非可信内容标记（`untrusted: true`）、`Previewer` 脱敏预览与 `ScreenshotStore` 复用。
- **`browser-runtime`**：
  - 在 `internal/app/core.go` 注册全部 `browser.*` 工具（安全默认禁用，用户在工具/设置页一键开启）。
  - 复用 `CUAGate` 的全局急停开关；任务终态自动调用 `BrowserGate.RevokeTask` 与 `BrowserMgr.CloseTask`。
  - 在 `internal/app/core.go` 的 `SetApprovalGranter` 中联动 `browser.*` 审批授信（普通操作授予站点/目标一次性授权；`browser.evaluate` 仍保持每次显式审批）。
  - 在 `internal/agent/planner/vision.go` 中同时识别 `browser.screenshot` 与 `computer.screenshot` 的最新 `screenshot_id` 以注入多模态模型。
