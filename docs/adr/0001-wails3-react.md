# ADR-0001：采用 Wails 3 + React（TypeScript + Vite）

- 状态：已接受（2026-12-30）
- 取代：TDD V1.0 的 Wails + Vue 3 选型

## 背景

产品需要 Windows 本地桌面壳、与 Go 运行时的进程内绑定以及实时事件。桌面 UI 不能直接
访问 SQLite 或工具实现，Runtime 也必须能在没有窗口时独立运行。

## 决策

- 桌面壳使用 Wails v3（当前 v3.2.0），Go Service Binding 暴露 `internal/api.Service`。
- 前端使用 React 19 + TypeScript + Vite，事件通过 `@wailsio/runtime` 订阅。
- Wails 生成 TypeScript 绑定到 `frontend/bindings/`，由脚本重新生成并提交，前端不手写 IPC 方法表。
- 关闭主窗口只隐藏到托盘并保留进程；Runtime 的任务由 SQLite 驱动，不依赖窗口存活。
- 同一个 `YOUYOU.exe` 的 `agent` 子命令与未来远程客户端复用同一个 API Service，在其上提供认证 HTTP + WebSocket Gateway。

## 结果

- React/TypeScript 生态可直接使用，同时保留 Go 原生能力。
- 前端只依赖生成的 API 和稳定的 `youyou:event` 事件信封。
- 真实构建与验证方式见 README；Wails CLI 版本固定在 v3.2.0。
