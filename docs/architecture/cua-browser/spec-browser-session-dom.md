# Spec: browser-session & browser-dom（会话管理与语义操作引擎）

> 所属倡议：[capability-map.md](capability-map.md)
> 模块 ID：`browser-session`、`browser-dom`
> 依赖：`cdp-protocol`, `browser-policy`
> 状态：**已实现**（2027-01-02）

## Objective

在 `internal/cua/browser/` 中提供统一的浏览器 / Electron / Node.js 会话管理与高阶语义操作原语：

- **`browser-session`**：
  - 发现本地与远程 CDP 端点上的所有目标（Browser / Electron / Node）。
  - 自动探测本机 Chrome / Edge 路径及用户日常 Profile 目录，支持受控启动（复用日常 Profile 或隔离临时目录）与附着已有调试端口。
  - 任务结束自动清理订阅、会话缓存及由本程序启动的浏览器子进程。
- **`browser-dom`**：
  - 通过 `Accessibility.getFullAXTree` 生成有界语义快照并分配短引用 `ref`（如 `r1`, `r2`），失效返回 `ErrRefStale`。
  - 支持 `Navigate`、`ClickRef`、`TypeRef`（自动检测 `password` 字段并受策略拦截）、`Scroll`、`KeyPress`、`Screenshot`、`ConsoleEntries`、`NetworkFailures`。
  - 支持 `Evaluate`（兼容 Browser、Electron 与 Node.js `--inspect`），每次调用必须经过 `browserpolicy.Gate` 的 `Submit`/`Prepare` 门禁。

## Commands

```powershell
go vet ./internal/cua/browser/...
go test ./internal/cua/browser/... -count=1 -v
```
