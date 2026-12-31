# 架构决策记录

ADR 记录已接受且难以逆转的设计选择。新决策追加新编号，不删除历史记录；若旧决策被取代，
请在旧文件顶部标注并在新 ADR 中说明。

| ADR | 状态 | 决策 |
|---|---|---|
| [0001](0001-wails3-react.md) | 已接受 | 桌面采用 Wails 3 + React（TypeScript + Vite），Go Service Binding 暴露 API |
| [0002](0002-durable-task-runtime.md) | 已接受 | SQLite 条件状态转换驱动持久化任务、审批与崩溃恢复 |
| [0003](0003-single-executable-modes.md) | 已接受 | 单个 `YOUYOU.exe` 提供桌面、Agent Gateway 与数据维护模式 |

背景与权衡见各 ADR；当前可运行范围以 [README](../../README.md) 为准。
