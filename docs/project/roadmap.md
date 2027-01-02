# 路线图

本文件区分“当前可验证能力”与仍属规划的方向，不构成交付时间承诺。产品背景见
[PRD](../architecture/prd.md)，设计基线见 [TDD](../architecture/tdd.md)，最新验证范围见 [VALIDATION](validation.md)。

## 当前可用（0.2.0）

- Windows 桌面、Windows 托盘与单实例；单个 `YOUYOU.exe` 同时支持 `agent`、`backup`、`restore`、`integrity`。
- 记忆主动沉淀与分层记忆树（作用域画像 → 主题卡 → 原子事实）、`memory.read` 只读下钻；网页正文读取 `web.fetch` 与本地代理自动探测。
- 持久化任务状态机、步骤/事件/审批记录、Checkpoint、暂停/恢复/取消、幂等重试、崩溃恢复保护、交付物契约与验收、基于证据的续规划和有限次 AI 失败修复；步骤耗时与 Token 使用统计、流式输出与实时执行动态。
- FileSystem、PowerShell/Shell、Codex/DSH CLI Adapter、MCP stdio、内置调度工具与多引擎网页搜索。
- OpenAI-compatible 模型配置、连接测试、长期记忆、定时任务、Windows 通知。
- SenseVoice 本地语音资源校验/下载与推理、命令型 ASR 和本机录音链路。
- 认证 HTTP + WebSocket Gateway（本机回环默认）、SQLite 备份/恢复/完整性检查。

## 规划中

以下条目来自早期 PRD/TDD，尚未随 `0.2.0` 交付：

| 方向 | 现状 | 可能的下一步 |
|---|---|---|
| Browser 自动化（Playwright/CDP） | 未提供可用 Adapter | 评估受控浏览器工具、下载/权限边界与审计记录 |
| Windows UI Automation | 未提供可用 Adapter | 限定可操作窗口/控件范围，加入高风险操作审批 |
| Android / 远程客户端 | 无客户端 | 在 Gateway 上增加 TLS、设备配对与撤权，再实现移动端 |
| 外部 Agent 深度集成 | CLI 子进程 | Codex 交互式审批通道、DSH 原生 session/resume |
| 模型能力 | 非流式 Chat、按任务/默认模型选择 | UI token 流式展示、Provider 级 failover、embedding/检索增强 |
| 语音体验 | 整段 WAV、本地 SenseVoice | 真实设备长语音基准、VAD/流式与更多可用平台 |
| 桌面分发 | 单 exe | 代码签名、MSIX/NSIS 安装器、自动更新与可回滚发布 |
| 开源协作 | GitHub Issue/PR + Windows CI | 更多端到端 UI 测试、公开路线图讨论与安全报告演练 |

新的优先级应结合实际 Issue 和维护者带宽确定；欢迎在 Issue 中说明使用场景、复现步骤与验收标准。
