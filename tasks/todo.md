# Tasks: youyou-computer-use

> 依据：[tasks/plan.md](plan.md) 及已批准的 5 份模块 Spec
> 执行约定：每个任务完成后运行对应验证命令并勾选；遵循 TDD（先写失败测试再实现）。

## Phase 1: 基础层（`cua-policy` & `cua-vision`，可并行）

- [x] Task: 实现 `cua-policy` 核心契约、任务级一次性授权与急停开关
  - Acceptance: `Target`、`Operation`、`Decision`、`GrantStore`（按 `TaskID + 归一化 ProcessPath/ProcessName`）、`RevokeTask`、`SetEmergencyStop`、`WithTaskID`/`TaskIDFromContext` 可用且并发安全。
  - Verify: `go test ./internal/cua/policy/... -count=1 -v`
  - Files: `internal/cua/policy/policy.go`, `internal/cua/policy/grant.go`, `internal/cua/policy/policy_test.go`

- [x] Task: 实现 `cua-policy` 敏感目标/危险快捷键拦截与审计脱敏钩子
  - Acceptance: `IsPassword`/`IsSecureDesk`/`IsElevated`/敏感进程窗口拦截、危险快捷键分级（Deny vs L4）、`operation-submit` 与 `operation-prepare` 钩子触发顺序正确且敏感输入不输出明文。
  - Verify: `go test ./internal/cua/policy/... -count=1 -v && go vet ./internal/cua/policy/...`
  - Files: `internal/cua/policy/sensitive.go`, `internal/cua/policy/policy.go`, `internal/cua/policy/policy_test.go`

- [x] Task: 扩展 `internal/model` 多模态 `Message` 支持（向后兼容纯文本）
  - Acceptance: `Parts` 为空时 `MarshalJSON` 字节级保持 `"content": "<string>"`；非空时输出 OpenAI-compatible `[{"type":"text",...},{"type":"image_url",...}]`；新增 `ErrVisionUnsupported` 错误识别。
  - Verify: `go test ./internal/model/... -count=1 -v`
  - Files: `internal/model/provider.go`, `internal/model/openai.go`, `internal/model/openai_test.go`

- [x] Task: 实现 `internal/model/image.go` 纯标准库图像缩放压缩与预算控制
  - Acceptance: 按 `ImageBudget`（默认长边 1280、512 KiB、JPEG 质量 80，可选 PNG）完成缩放与编码，返回精确 `ScaleX`/`ScaleY` 与 `DataURL`，超限自动降质/缩小。
  - Verify: `go test ./internal/model/... -count=1 -v && go vet ./internal/model/...`
  - Files: `internal/model/image.go`, `internal/model/image_test.go`

## Phase 2: Windows 原语层（`cua-backend`）

- [x] Task: 定义 `cua-backend` 跨平台接口、坐标归一化与非 Windows 占位
  - Acceptance: `Backend` 接口、`WindowInfo`/`UITreeSnapshot`/`CaptureResult`/`ActionResult` 结构体、DPI 归一化换算、`element_id` 短生命周期缓存与过期检测（`ErrElementStale`）完成。
  - Verify: `go test ./internal/cua/backend/... -count=1 -v`
  - Files: `internal/cua/backend/backend.go`, `internal/cua/backend/backend_other.go`, `internal/cua/backend/backend_test.go`

- [x] Task: 实现 Windows 窗口枚举、进程信息/提权检测与窗口激活
  - Acceptance: 可枚举可见顶层窗口并填充进程名、归一化路径、PID、HWND、标题、类名、提权标记与 DPI 缩放；`ActivateWindow` 受 `cua-policy.Gate` 门控。
  - Verify: `go vet ./internal/cua/backend/... && go test ./internal/cua/backend/... -count=1`
  - Files: `internal/cua/backend/win32_windows.go`, `internal/cua/backend/backend_windows.go`

- [x] Task: 实现 Windows 截图（`PrintWindow` + `BitBlt` 兜底）与键鼠输入（后台优先/前台兜底）
  - Acceptance: 支持目标窗口/区域/全屏 PNG 截图；`Background=true` 失败时返回 `ErrBackgroundUnsupported` 而不强抢焦点；所有 Win32/GDI 句柄成对释放；派发前经过 `Gate.Submit`/`Gate.Prepare`。
  - Verify: `go vet ./internal/cua/backend/... && go test ./internal/cua/backend/... -count=1`
  - Files: `internal/cua/backend/capture_windows.go`, `internal/cua/backend/input_windows.go`, `internal/cua/backend/backend_windows.go`

- [x] Task: 实现单一 STA worker 的 UI Automation COM 封装与门控集成测试
  - Acceptance: 所有 UIA COM 调用运行在单一 `LockOSThread` STA worker；默认 `MaxDepth=5`、`MaxNodes=250`、`Timeout=5s`；读取阶段屏蔽 `IsPassword` 的 `Value`；支持 `Invoke`/`SetValue`/`Toggle`/`Scroll`。
  - Verify: `go test ./internal/cua/backend/... -count=1 -v`（真机可额外设置 `YOUYOU_CUA_INTEGRATION=1` 运行集成测试）
  - Files: `internal/cua/backend/uia_windows.go`, `internal/cua/backend/integration_windows_test.go`

## Phase 3: 工具契约层（`cua-tools`）

- [x] Task: 实现 9 个 `computer.*` 工具、严格 Schema、脱敏 `Previewer` 与非可信标记
  - Acceptance: 全部工具通过 `tool.Registry.Register`；`additionalProperties: false` 生效；读工具幂等且标记 `untrusted: true`；写工具实现脱敏 `Preview()` 且缺失 `TaskID` 时拒绝执行。
  - Verify: `go test ./internal/tool/... ./internal/cua/tools/... -count=1 -v && go vet ./internal/cua/tools/...`
  - Files: `internal/cua/tools/tools.go`, `internal/cua/tools/schema.go`, `internal/cua/tools/preview.go`, `internal/cua/tools/tools_test.go`

## Phase 4: 运行时与前端集成（`cua-runtime`）

- [x] Task: 在 `internal/app.Core` 与 `internal/task` 接入 CUA 开关、授权联动与终态清理
  - Acceptance: 默认关闭 `computer.*` 工具；任务执行时注入 `TaskID` 上下文；审批通过后按 `grant_scope` 联动 `GrantApp`；连续写操作达 20 步暂停；任务终态立即 `RevokeTask` 并清理临时截图。
  - Verify: `go test ./internal/app/... ./internal/task/... -count=1 -v`
  - Files: `internal/app/core.go`, `internal/task/engine.go`, `internal/task/execute.go`, `internal/task/actions.go`

- [x] Task: 在规划器中补充 UIA 优先提示词、多模态截图注入与 `ErrVisionUnsupported` 自动降级
  - Acceptance: 规划器优先引导 `computer.inspect_tree`；截图通过 `cua-vision` 缩放编码后作为多模态消息回传；遇到 `ErrVisionUnsupported` 自动降级为纯 UIA 文本模式并提示。
  - Verify: `go test ./internal/agent/planner/... -count=1 -v`
  - Files: `internal/agent/planner/prompts.go`, `internal/agent/planner/planner.go`, `internal/agent/planner/planner_test.go`

- [x] Task: 暴露 CUA 状态/急停/撤销 Wails API 并同步前端 UI（设置开关、一次性授权卡片、急停按钮）
  - Acceptance: `GetCUAStatus`、`SetCUAEmergencyStop`、`RevokeCUAGrant` 可用且有测试；前端类型检查与构建通过；`?mock=1` 预览下审批卡片、急停按钮与设置开关正常显示。
  - Verify: `pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1`
  - Files: `internal/api/service.go`, `internal/api/service_test.go`, `frontend/src/api/types.ts`, `frontend/src/components/`, `frontend/src/pages/`
