# Implementation Plan: youyou-computer-use

> 依据：[docs/cua/CAPABILITY-MAP-cua.md](../docs/cua/CAPABILITY-MAP-cua.md) 及已批准的 5 份模块 Spec
> 目标：在不破坏现有运行时与单 `YOUYOU.exe` 分发的前提下，增量交付原生 Windows Computer Use 能力。

## 1. 阶段划分与依赖关系

```mermaid
flowchart LR
    P1["Phase 1: 基础层（可并行）<br/>cua-policy + cua-vision"] --> P2["Phase 2: Windows 原语层<br/>cua-backend"]
    P2 --> P3["Phase 3: 工具契约层<br/>cua-tools"]
    P3 --> P4["Phase 4: 运行时与 UI 集成<br/>cua-runtime"]
```

- **Phase 1（可并行）**
  - `cua-policy`：纯 Go 安全门禁、任务级一次性授权、敏感目标/危险快捷键拦截、审计脱敏钩子、急停开关。
  - `cua-vision`：`internal/model` 多模态 `Message` 扩展、纯标准库双线性缩放 + JPEG/PNG 编码、`ErrVisionUnsupported` 错误识别。
- **Phase 2（依赖 `cua-policy`）**
  - `cua-backend`：跨平台接口与 `_other.go` 占位、Win32 窗口枚举/DPI/截图、单一 STA `LockOSThread` UIA COM 封装、后台优先键鼠派发、真机门控集成测试。
- **Phase 3（依赖 `cua-policy` + `cua-backend`）**
  - `cua-tools`：9 个 `computer.*` 工具、严格 JSON Schema、脱敏 `Previewer`、非可信标记、`TaskID` 上下文校验。
- **Phase 4（依赖 `cua-vision` + `cua-tools`）**
  - `cua-runtime`：接入 `internal/app.Core`（默认关闭开关）、`internal/task` 审批联动与终态清理、规划器 UIA 优先与视觉自动降级、Wails API 暴露、React 设置/审批/急停 UI。

## 2. 关键风险与缓解策略

| 风险 | 影响 | 缓解策略 |
|---|---|---|
| COM 多线程/句柄泄漏导致崩溃 | 桌面进程稳定性 | UIA 统一路由到单一 `runtime.LockOSThread()` STA worker；所有 Win32/GDI/COM 对象严格 `defer` 释放 |
| 大 DOM 窗口（Electron/浏览器）遍历卡死 | UI 无响应/超时 | `InspectTree` 强制 `MaxDepth=5`、`MaxNodes=250`、`Timeout=5s` |
| 多屏高 DPI 缩放下坐标点击偏移 | 误点其他按钮 | 截图与点击同时返回/接受物理像素与归一化坐标，测试覆盖 125%/150%/200% |
| 密码框或敏感凭据泄露进日志/模型 | 安全与隐私风险 | UIA 读取时即屏蔽 `IsPassword` 的 `Value`；`cua-policy` 对 `type_text`/`paste` 脱敏且拒绝写入密码框 |
| 现有纯文本模型被多模态 JSON 格式破坏 | 回归现有对话功能 | `Message.MarshalJSON` 在 `len(Parts)==0` 时严格输出 `"content": "<string>"`，并用单元测试断言字节级兼容 |
| 现有 CI 无真实桌面会话 | 测试不稳定 | 逻辑与门禁全部用 Fake/Mock 跑默认 `go test`；真机 Win32/UIA 测试受 `YOUYOU_CUA_INTEGRATION=1` 门控 |

## 3. 验证检查点

- **Checkpoint 1（Phase 1 完成）**：`go test ./internal/cua/policy/... ./internal/model/... -count=1` 全绿。
- **Checkpoint 2（Phase 2 完成）**：`go test ./internal/cua/backend/... -count=1` 与 `go vet ./internal/cua/...` 全绿（Windows 真机额外跑一次 `YOUYOU_CUA_INTEGRATION=1`）。
- **Checkpoint 3（Phase 3 完成）**：`go test ./internal/tool/... ./internal/cua/tools/... -count=1` 全绿。
- **Checkpoint 4（Phase 4 完成）**：`pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1` 全绿 + `?mock=1` 前端验证 + 真机 5 项端到端场景验收。
