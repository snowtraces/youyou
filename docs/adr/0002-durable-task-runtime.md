# ADR-0002：以 SQLite 条件状态转换驱动的持久化任务运行时

- 状态：已接受（2026-12-30）

## 背景

任务可能在等待审批、长工具调用或模型请求期间遇到窗口关闭、进程退出或重启。
内存中的协程状态和外部 Agent 会话都不能作为事实来源。

## 决策

- `tasks.status` 是唯一事实来源；每次转换使用 `WHERE id=? AND status=?` 的条件更新，并在成功后先追加 `task_events` 再发布事件。
- `task_events` 由 SQLite 触发器保证只追加；`task_checkpoints` 保存当前步骤、已完成步骤引用和上下文快照。
- 规划阶段崩溃可安全回到 PENDING 重规划；只读且幂等步骤可自动重试；L2–L4 或有副作用步骤若执行中中断，则进入 `WAITING_INPUT`，禁止自动重复，必须由用户明确继续或取消。
- `WAITING_APPROVAL`、`PAUSED`、`WAITING_INPUT` 跨重启原样保留；审批记录、工具执行记录与 `execution_id` 一并持久化。
- 外部 Agent（Codex/DSH）通过 `internal/tool/external` Adapter 作为工具接入，核心不依赖其内部框架。

## 结果

- 崩溃恢复不依赖内存，重复执行风险由策略和安全默认值控制。
- 任务、步骤、事件、审批与通知可由 UI 重读恢复展示。
- SQLite 备份使用 `VACUUM INTO` 一致快照；恢复通过离线 `YOUYOU.exe restore` 子命令执行。
