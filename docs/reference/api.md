# 呦呦 YOUYOU API 与事件协议

本文档随 `main` 分支维护，对应当前 `0.2.0` 实现（V1.5 设计基线，Wails 3 + React）。桌面 UI 通过 Wails 3 进程内绑定调用
`internal/api.Service`；`YOUYOU.exe agent` 无窗口模式与未来的远程客户端通过同一 Service
上方的认证 HTTP + WebSocket Gateway 访问。两种入口共享同一套 SQLite 数据、安全策略、
任务引擎和事件模型，不各自实现业务逻辑。

## 1. 事件信封

定义见 `pkg/events/events.go`：

```json
{
  "id": "evt_...",
  "type": "task.step.completed",
  "task_id": "task_...",
  "session_id": "conv_...",
  "timestamp": 1798600000000,
  "payload": {}
}
```

- 时间戳为 Unix 毫秒。
- 任务事件在发布前先追加到 `task_events`（只允许 INSERT，UPDATE/DELETE 由触发器拒绝）。
- 桌面：`Events.On("youyou:event", callback)`，事件信封位于 `callback.data`。
- 独立运行时：`GET /api/ws` 推送相同信封的 JSON 文本帧。
- 实时总线是尽力而为的展示加速层；UI 断线或重连后通过 `Dashboard`、`ListMessages`、
  `GetTaskDetail` 等读取 SQLite 事实来源，不依赖内存事件补偿。

主要事件类型：

| 分类 | 事件 |
|---|---|
| 任务生命周期 | `task.created`、`task.started`、`task.planned`、`task.running`、`task.waiting_approval`、`task.waiting_input`、`task.paused`、`task.resumed`、`task.retrying`、`task.checkpoint`、`task.recovered`、`task.completed`、`task.failed`、`task.cancelled` |
| AI 失败修复 | `task.repairing`（`step_id/round/max_rounds/error`）、`task.repaired`（`round/max_rounds/replaced_from_step_id/step_count`）、`task.reconciled`（`round/kept_remaining/remaining_step_count/reason`） |
| 步骤/工具 | `task.step.started`、`task.step.completed`、`task.step.failed`、`task.retrying`、`tool.started`、`tool.completed`、`tool.failed` |
| 审批 | `approval.requested`、`approval.approved`、`approval.rejected`、`approval.cancelled` |
| 对话/记忆 | `conversation.created`、`conversation.updated`、`conversation.deleted`、`message.created`、`memory.created`、`memory.updated`、`memory.deleted` |
| 调度/通知 | `schedule.triggered`、`schedule.skipped`、`schedule.run_updated`、`notification.created` |
| 语音 | `voice.progress`（`payload.progress`：`kind/label/current/total`）、`voice.assets`（`payload.status/error`） |

审批/拒绝等关键动作必须调用 API 再读取最新状态，不能仅依赖事件文本。

## 2. Wails 3 绑定

绑定由 `wails3 generate bindings -clean -ts -i` 生成到
`frontend/bindings/github.com/snowtraces/youyou/internal/api/service.ts`，React 只
import 生成的方法，不直接访问 SQLite 或 Go 内部包。

### 2.1 查询

| 方法 | 说明 |
|---|---|
| `Dashboard()` | 返回 `Health/Conversations/Tasks/Memories/Schedules/Tools/Approvals/Models/Settings/Notifications` 快照 |
| `Health()` | 版本、运行状态、数据库路径、活动任务数、待审批数、工具数量、模型/ASR 配置状态 |
| `ListTools()` | 工具名称、描述、输入/输出 Schema、风险等级、超时、启用状态 |
| `ListDevices()` | 预留的远程设备列表（Android P2） |
| `Workspace()` | 工作区根目录（默认 `~/.youyou/workspace`） |

### 2.2 对话

| 方法 | 说明 |
|---|---|
| `ListConversations(limit)` / `GetConversation(id)` | 会话列表/详情（消息数、最近消息、`workspace` 有效路径、`workspace_is_default`） |
| `CreateConversation(title)` | 新建会话；空标题为「新对话」；默认创建并绑定 `<workspace_root>/<会话 id>` |
| `UpdateConversation(id, title, pinned)` | 重命名、置顶 |
| `DeleteConversation(id)` | 删除历史会话；由该会话创建的任务继续存在（`conversation_id` 置空） |
| `PickWorkspaceFolder(initialDir)` | 桌面端打开文件夹选择器，返回绝对路径；取消返回空字符串；Agent 模式返回不支持错误 |
| `SetConversationWorkspace(id, workspace)` | 将一个已存在的文件夹绑定到会话；仅影响之后创建的任务 |
| `ResetConversationWorkspace(id)` | 恢复默认工作区 `<workspace_root>/<会话 id>`（目录不存在时重建） |
| `ListMessages(conversationID, limit)` | 按时间顺序返回历史消息 |
| `SendMessage({conversation_id?, content})` | 持久化用户消息并创建独立 `Task`（快照会话当前工作区到 `task.workspace`），立即返回 `user_message` + `task`；助手回复由任务完成事件/`ListMessages` 获取 |
| `CreateTaskFromMessage(messageID)` | 将历史消息转为独立任务；若已有任务则返回其当前任务 |
| `SearchMessages(query, limit)` | SQLite FTS5 trigram 搜索，低于 3 字符回退 LIKE |

`SendMessage` 必须由任务引擎异步执行，不等待模型/工具完成，因此关闭窗口或请求返回
不会终止任务。

### 2.3 任务与审批

| 方法 | 说明 |
|---|---|
| `CreateTask({title, description, source?, conversation_id?, task_type?, model_config_id?})` | 创建 PENDING 任务；有关联会话时快照会话工作区，否则默认 `<workspace_root>/<task id>` |
| `ListTasks(limit, status, conversationID)` | `status` 支持空/`all`、`active`、单个或逗号分隔的状态名 |
| `GetTaskDetail(id)` | 任务、步骤、事件、审批、工具执行记录 |
| `OpenTaskGeneratedFile(taskID, path, reveal)` | 仅桌面模式：打开任务成功生成的文件，或 `reveal=true` 时在文件夹中定位；只允许 `GetTaskDetail` 返回的 `generated_files` 且仍位于任务授权目录内，Agent 模式返回“不支持”错误 |
| `CancelTask(id)` / `PauseTask(id)` / `ResumeTask(id)` | 取消、暂停、继续；不符合状态机时返回错误 |
| `ListApprovals(status, limit)` | 审批列表；`status` 可为 `pending/approved/rejected/cancelled` 或空 |
| `DecideApproval({approval_id, approved, reason?})` | 将待审批记录持久化为 approved/rejected，并恢复/终结任务 |

持久化任务状态：

`PENDING → PLANNING → RUNNING → {WAITING_APPROVAL, WAITING_INPUT, RETRYING, PAUSED, COMPLETED, FAILED, CANCELLED}`；
`WAITING_APPROVAL/WAITING_INPUT/PAUSED → RUNNING` 或 `→ CANCELLED`。详细转移及恢复语义见
[tdd.md](../architecture/tdd.md) 5.2。

### 2.4 记忆

| 方法 | 说明 |
|---|---|
| `ListMemories(filter)` | `{query?, memory_type?, scope_id?, status?, limit?}`；默认仅 active 且未过期；`status:"all"` 包含归档/过期 |
| `CreateMemory(input)` / `UpdateMemory(input)` / `DeleteMemory(id)` | 记忆 CRUD；创建必须带 `source_type`，来源与创建时间不可为空 |
| `GetMemoryForest()` | 返回分层记忆树（作用域画像 L3、主题卡 L2、原子事实 L1）与旧版平铺的 `task/session` 记录 |
| `UpdateMemoryNode(nodeID, status, pinned)` | 归档/恢复主题或画像卡、锁定/解锁摘要（锁定后自动汇总不覆盖；删除/更正其下事实会强制失效） |
| `RebuildMemoryNode(nodeID)` | 清空目标卡片（含根画像）摘要并立即排队重建 |

记忆类型：`user/project/task/session/experience`。`importance` 为 0–5。长期事实叶写入
`memories` 与 FTS5 索引，额外带 `topic_key`（固定主题）与 `subject_key`（归并线索）。补丁
`0004_memory_tree.sql` 新增 `memory_nodes`（L2/L3 派生摘要卡）、`memory_batches`（自动沉淀批次/水位线）、
`memory_candidates`（自动决策审计）、`memory_sources`（多来源证据）与 `memory_revisions`（旧版本）；
删除事实会级联清理其来源与修订并立即使相关摘要失效重建。

自动沉淀默认开启（`AppSettings.memory_auto_consolidate`，缺省为 true；`nil` 兼容旧设置视为开启）。
用户发起的 `chat`/`conversation` 任务终态后按会话入队（静默 120 秒且无活跃任务才执行，`schedule:*`
任务与系统简报不参与），后台用默认模型抽取候选并经证据校验、敏感信息过滤、自动写入规则与同作用域
归并；只有用户明示且 high/long_term/importance≥3 的 `user`/`project`，或已验证成功任务且 high 的
`experience` 会自动入库，推断/低置信/临时内容只记审计原因、不写入事实。事实变化会标记主题卡与
画像卡 `dirty`，按作用域去抖重建（手动重建即时生效）；摘要仅可压缩 active 事实并校验 `fact_ids` /
`topic_keys` 覆盖，失败保持 dirty 不注入旧摘要。

召回改为分层渐进披露：规划器只注入干净的作用域画像（L3）与最多两张按关键词命中的主题摘要（L2），
常规预算 ≤1200 字符、硬上限沿用 2400；不默认平铺 L1 事实。模型可用只读 `memory.read(node_id)`
下钻主题下的 active 事实（最多 8 条 / ≤1200 字符），仅限用户与当前项目作用域；dirty/归档的节点不会注入。
没有摘要的新/旧手工记忆仍回退到旧版平铺事实注入。

### 2.5 定时任务

| 方法 | 说明 |
|---|---|
| `ListSchedules()` | 所有任务 |
| `SaveSchedule(input)` | `id` 为空创建，否则更新；类型 `once/daily/weekly/interval` |
| `DeleteSchedule(id)` / `SetScheduleEnabled(id, enabled)` | 删除/启停 |
| `ListScheduleRuns(jobID, limit)` | 触发、跳过及最终完成状态历史 |
| `RunScheduleNow(jobID)` | 立即创建一次手动触发任务，不移动下次计划时间 |

`ScheduleInput` 字段：`name, prompt, schedule_type, run_at（once 的毫秒时间戳）,
time_of_day（HH:MM）, weekday（0=周日…6=周六）, interval_seconds, timezone,
catchup_policy（all/skip/latest）, enabled`。

### 2.6 工具、模型与设置

| 方法 | 说明 |
|---|---|
| `SetToolEnabled(name, enabled)` | 切换启用并写回 `tool_configs`；禁用工具不能被新计划使用，旧计划执行时也会重新校验 |
| `ListModels()` / `SaveModel(input)` / `DeleteModel(id)` / `SetDefaultModel(id)` | 模型配置 CRUD；`api_key` 只写不读，绑定结果只有 `has_api_key` |
| `TestModel(id)` | 用当前配置发一次最小 Chat Completion，返回模型文本或错误 |
| `GetSettings()` / `SaveSettings(input)` | 读取/原子保存设置并刷新安全策略与语音 provider |

模型供应商目前为 `openai-compatible`，配置字段：`name, base_url, model, api_key,
clear_api_key, is_default, supports_tools, temperature, max_tokens`。API Key 存入
Windows Credential Manager（target `YOUYOU/model/<id>`），数据库只保存引用。

设置字段：`allowed_directories, auto_approve_l2, max_concurrent_tasks,
max_task_steps, asr_provider（sensevoice/command/disabled）, asr_command, asr_args,
asr_timeout_seconds, workspace_root（只读，启动时确定）, theme`。
`auto_approve_l2` 默认 `true`：普通本地写入、构建与常规 Shell 命令自动执行；删除、安装、
系统配置修改、发布、外部发送等 L3/L4 操作仍逐次审批，敏感系统/凭据路径与越权目录始终拒绝。
将其设为 `false` 可恢复每次 L2 审批。`workspace_root` 固定为 `~/.youyou/workspace`（可由
`YOUYOU_WORKSPACE` 覆盖），不从旧设置读取；`allowed_directories` 只包含额外授权目录（最多 20 个），
不再自动包含工作区根目录；旧版本设置中被隐式加入的 `default_workspace` 会在读取时移除并写回。
`max_concurrent_tasks/max_task_steps` 的修改在下次启动时生效；
安全目录、AutoApproveL2 和语音 provider 立即生效。

### 2.7 通知与语音

| 方法 | 说明 |
|---|---|
| `ListNotifications(limit)` / `MarkNotificationRead(id)` | 通知持久化与已读状态 |
| `VoiceStatus()` | 当前 mode、模型/运行库是否通过完整性校验、DataDir 与字节数 |
| `PrepareVoice()` | 后台校验/下载本地 SenseVoice 资源，返回是否本次启动；进度通过事件发送 |
| `TranscribeAudio(audioBase64)` | base64 编码的 16-bit PCM WAV（mono/stereo、设备原始采样率、≤32 MiB）→ 本地文本 |

语音识别独立于 Agent Runtime。SenseVoice 模型/运行库来源与 SHA-256 见
[voice.md](../guides/voice.md)。录音不保存、不上传；识别结果只填入输入框，由用户修改后确认发送。

### 2.8 Agent 内置工具（调度、只读查询与网页搜索）

除 Shell/FileSystem/Codex/DSH/MCP 外，Registry 还注册：

| 工具 | 风险 | 说明 |
|---|---|---|
| `schedule.create` | L1 | 在 呦呦 YOUYOU 内置调度器创建 once/daily/weekly/interval 任务；接受 `name, prompt, schedule_type, time_of_day, weekday, interval_seconds, run_at(RFC3339), timezone, catchup_policy, enabled` |
| `schedule.list` | L0 | 列出内置定时任务、下次执行与提示词 |
| `schedule.set_enabled` | L1 | 通过 `id` 启停任务 |
| `schedule.delete` | L2 | 删除内置定时任务 |
| `memory.list` | L0 | 只读查询持久化记忆事实；支持 `query, memory_type, scope_id, status, since_hours, limit`，用于每日简报等场景 |
| `memory.read` | L0 | 只读下钻分层记忆节点；输入 `node_id`（来自注入的画像/主题块），作用域限定为用户级 + 当前项目，返回节点摘要与 active 事实（主题卡最多 8 条 / ≤1200 字符）或主题索引（画像卡）；不能写记忆 |
| `task.list` | L0 | 只读查询任务；支持 `unfinished_only（默认 true）, since_hours, limit`，返回状态/错误/结果预览 |
| `web.search` | L1 | 无需 API Key 的公开网页搜索。`engine` 支持 `auto/so/bing/anysearch/exa/keenable/firecrawl/duckduckgo`；`auto` 顺序为 360 搜索（`so.com`）→ Bing → AnySearch → Exa MCP → Keenable MCP → Firecrawl → DuckDuckGo，并为每个引擎设置独立时间预算（6/8/7/7/5/5/4 秒）。相关性校验要求至少单条结果命中首词、全部非年份数字词且覆盖率 ≥ 50%；低相关时不再对 Bing 同词重复重试，直接切换保留主题与显式约束的简化候选或下一个引擎。网页 GET 请求内置自洽浏览器档案、会话 `CookieJar` 与首次首页预热。结果标记为不可信数据，不视为已读取正文 |

生产构建内嵌 IANA 时区数据，`Asia/Shanghai`、`UTC` 等名称可直接使用。Agent 不再需要也不应使用
Windows Task Scheduler 或脚本模拟内置调度。

## 3. 独立 Agent Gateway

`YOUYOU.exe agent` 模式启动完整 Core，不需要 Node 或 Wails 窗口（同一单 exe 的默认
模式是桌面应用）：

```powershell
$env:YOUYOU_AGENT_ADDR = "127.0.0.1:8787"
$env:YOUYOU_AGENT_TOKEN = "at-least-16-characters-long-token"
.\bin\YOUYOU.exe agent
```

未设置 `YOUYOU_AGENT_TOKEN` 时，首次运行在 `<dataDir>/agent.token` 生成 64 位十六进制随机令牌。
默认仅监听 `127.0.0.1:8787`。

### 3.1 鉴权

除 `/api/ws?token=` 外均使用请求头：

```http
Authorization: Bearer <token>
```

也接受 `X-Youyou-Token: <token>`；WebSocket 握手可用 `?token=<token>`。令牌常量时间比较。
Gateway 不提供 TLS 终止；本机默认回环监听。未来远程访问必须通过 TLS 反向代理/受信隧道，
并增加设备配对授权，不能直接暴露到公网。

### 3.2 响应信封

```json
{"ok": true, "data": {}}
{"ok": false, "error": "错误说明"}
```

HTTP 状态：`200/201/202` 成功，`400` 参数/业务错误，`401` 未认证，`404` 不存在，`409` 状态冲突。

### 3.3 端点

所有路径以 `/api` 开头：

| 方法与路径 | 对应操作 |
|---|---|
| `GET /health`, `GET /dashboard` | 健康/完整快照 |
| `GET /conversations`, `POST /conversations`, `GET /conversations/{id}`, `DELETE /conversations/{id}` | 会话列表/创建/详情/删除 |
| `PUT /conversations/{id}/workspace`, `DELETE /conversations/{id}/workspace` | 绑定工作区 body `{workspace}` / 恢复默认工作区 |
| `GET /conversations/{id}/messages` | 历史消息 |
| `POST /messages` | 发送消息（202，立即返回任务） |
| `GET /tasks`, `POST /tasks`, `GET /tasks/{id}` | 任务列表/创建/详情 |
| `POST /tasks/{id}/cancel`, `/pause`, `/resume` | 任务控制 |
| `GET /approvals`, `POST /approvals/{id}/decision` | 审批列表/决定，body `{approved, reason}` |
| `GET /memories`, `POST /memories`, `PUT /memories`, `DELETE /memories/{id}` | 记忆 CRUD；GET 支持 query/memory_type/scope_id/status/limit |
| `GET /schedules`, `POST /schedules`, `DELETE /schedules/{id}` | 定时任务 |
| `POST /schedules/{id}/enabled`, `GET /schedules/{id}/runs`, `POST /schedules/{id}/run` | 启停/历史/立即执行 |
| `GET /tools`, `POST /tools/{name}/enabled` | 工具列表/启停 body `{enabled}` |
| `GET /models`, `POST /models`, `DELETE /models/{id}`, `POST /models/{id}/default`, `POST /models/{id}/test` | 模型配置 |
| `GET /settings`, `PUT /settings` | 设置 |
| `GET /notifications`, `POST /notifications/{id}/read` | 通知 |
| `GET /devices` | 预留设备 |
| `GET /voice/status`, `POST /voice/prepare`, `POST /voice/transcribe` | 语音；transcribe body `{audio_base64}` |
| `GET /ws`（WebSocket） | 实时事件流 |

示例：

```powershell
$h = @{ Authorization = "Bearer $env:YOUYOU_AGENT_TOKEN" }
$task = Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8787/api/messages `
  -Headers $h -ContentType application/json -Body '{"content":"读取文件 README.md"}'
Invoke-RestMethod -Uri ("http://127.0.0.1:8787/api/tasks/" + $task.data.task.id) -Headers $h
```

## 4. MCP 配置

MCP Server 通过 `<dataDir>/mcp.json` 配置，在 Core 启动时连接并发现工具：

```json
{
  "servers": [
    {
      "name": "files",
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "D:/work/demo"],
      "risk_level": 2,
      "enabled": true
    }
  ]
}
```

工具映射为 `mcp.<server>.<remoteTool>`，输入 Schema 直接来自 `tools/list`，
结果强制标记 `metadata.untrusted=true`。`risk_level` 缺省为 2（L2，默认受
`auto_approve_l2` 自动放行策略控制；设为 3 才保证逐次审批）；
Server 启动命令来自用户本地配置，模型不能修改。连接失败只记录日志，不阻塞主程序启动。

## 5. 数据备份与恢复

同一个 `YOUYOU.exe` 的离线数据子命令无需启动 UI/Runtime：

```powershell
.\bin\YOUYOU.exe backup D:\backups\youyou-2026-12-30.db
.\bin\YOUYOU.exe integrity
```

恢复前必须关闭所有桌面/agent 模式进程：

```powershell
.\bin\YOUYOU.exe restore D:\backups\youyou-2026-12-30.db
```

`backup` 使用 `VACUUM INTO` 生成包含 WAL 已提交内容的一致快照，并在落盘前打开快照执行
`PRAGMA integrity_check`。`restore` 先验证备份，再备份当前数据库为
`youyou.db.pre-restore-<时间>.bak`，最后替换主库并清理 `-wal/-shm`。
