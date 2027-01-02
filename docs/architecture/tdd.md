# 呦呦 YOUYOU — 技术设计文档（TDD）

- **文档版本：** V1.5（设计基线）
- **技术栈：** Go + SQLite + Wails 3 + React（TypeScript + Vite）
- **目标平台：** Windows 10/11 x64
- **架构类型：** 本地模块化单体 + 同进程持久化 Worker（另有独立 Gateway 运行模式）
- **文档状态：** 设计基线，随 `main` 演进

> 阅读说明：本文保留了早期架构方案、评估过程与后续规划，不等同于逐条已交付清单。当前可运行
> 范围以 [README](../../README.md) 和 [路线图](../project/roadmap.md) 为准；数据库结构以 `migrations/*.sql`
> 与 `internal/storage` 为准；Browser、UI Automation、Android、Provider 级模型路由等未实现能力
> 在文中按规划理解。文档索引见 [docs/README.md](../README.md)。

**修订记录：** V1.5（2026-12-30）新增会话级工作区绑定与任务级工作区快照，默认工作区改为 `~/.youyou/workspace/{会话 id}`；安全校验按任务工作区隔离；对话输入改为 Enter 发送、Shift+Enter 换行。V1.4（2026-12-30）产品更名为呦呦 / YOUYOU，模块路径、可执行文件 `YOUYOU.exe`、应用标识、事件通道 `youyou:event`、数据目录、数据库文件 `youyou.db` 与 Credential Manager 前缀更新；代码、配置与文件命名统一使用 `YOUYOU` / `youyou`；界面文案精简，只保留功能/状态/必要校验与风险提示。V1.3 优化审批、PowerShell 无窗口、工作区与调度工具；V1.2 合并为单 exe 多模式；V1.1 调整为 Wails 3 + React；V1.0 为初稿。

---

## 1. 技术架构目标

### 1.1 核心目标

构建一个长期运行的本地 Agent Runtime，实现：

- 对话管理。
- Agent 任务规划。
- 工具注册与调用。
- 外部 Agent 集成。
- 任务持久化。
- 执行事件记录。
- Checkpoint 与任务恢复。
- 记忆管理。
- 定时调度。
- 操作审批。
- 后续 Android 远程接入。

### 1.2 架构原则

**原则一：Runtime 与 UI 分离**

桌面 UI 只是控制和展示层，Agent Runtime 必须能够独立运行。

**原则二：任务驱动，而非请求驱动**

Agent 的执行过程必须围绕持久化 Task 展开，而不是一次 HTTP 请求或一次函数调用。

**原则三：工具统一抽象**

Shell、Browser、Codex、DSH、MCP 等统一接入 Tool Adapter。

**原则四：外部 Agent 不侵入核心**

Codex 和 DSH 作为独立执行单元，主系统只负责任务委派、状态跟踪和结果整合。

**原则五：数据优先持久化**

关键状态变化必须先写入数据库，再向 UI 推送事件。

**原则六：单机优先**

首版不引入微服务、Redis、PostgreSQL、Temporal 等额外基础设施。

---

## 2. 总体架构

```mermaid
flowchart TB
    UI[Wails 3 Desktop UI / React]
    API[Go API / Event Gateway]
    RT[Agent Runtime]
    PLAN[Planner]
    MODEL[Model Gateway]
    MEM[Memory Service]
    TASK[Task Engine]
    SCHED[Scheduler]
    SEC[Security / Approval]
    REG[Tool Registry]
    DB[(SQLite)]
    WORKER[Execution Worker]

    UI <-->|IPC / Events| API
    API --> RT
    RT --> PLAN
    RT --> MODEL
    RT --> MEM
    RT --> TASK
    RT --> SEC
    RT --> REG
    TASK --> WORKER
    WORKER --> REG
    SCHED --> TASK
    TASK --> DB
    MEM --> DB
    API --> DB

    REG --> SHELL[PowerShell / Shell]
    REG --> FS[FileSystem]
    REG --> BROWSER[Playwright / CDP]
    REG --> CODEX[Codex Adapter]
    REG --> DSH[DSH Adapter]
    REG --> MCP[MCP Client]
    REG --> UIAUTO[Windows UI Automation]
```

> 上图中的 Browser 与 Windows UI Automation 是预留/规划中的 Adapter，当前版本未注册；
> 现由 `internal/app.Core` 创建任务引擎并在同进程运行 Worker，外部 Codex/DSH 才是独立子进程。

### 2.1 运行模式

第一版为单可执行文件多模式，内部仍保持模块化单体与清晰进程/模块边界：

- `YOUYOU.exe`（默认或 `desktop`）：Wails 3 桌面 UI + 内嵌完整 Agent Runtime。
- `YOUYOU.exe agent`：无窗口独立 Runtime + 认证 HTTP/WebSocket Gateway，不创建 Wails 窗口，也不需要 Node。
- `YOUYOU.exe backup|restore|integrity`：离线 SQLite 数据工具；不启动 UI 或 Runtime。
- Execution Worker：可先内嵌于 Core，耗时或不可信执行再拆独立进程。
- SQLite：统一存储。
- 外部 Agent：Codex、DSH 仍以独立子进程方式运行。

单 exe 的 CLI 模式由 `internal/cli` 解析。0.1.0 的 Windows 发布构建使用 GUI 子系统，避免 Explorer 双击时先创建控制台导致黑窗闪现（见 [ADR-0004](../adr/0004-gui-subsystem-release.md)）；CLI 模式优先使用继承的管道/文件句柄，交互调用时再 `AttachConsole` 到父终端。PowerShell 脚本请通过管道或捕获获取输出，例如 `.\YOUYOU.exe version | Out-String`；开发构建仍使用 Console 子系统便于看日志。不要一开始就把 Worker 拆成多个微服务，模块边界清晰即可。

### 2.2 进程关系

```text
呦呦 YOUYOU
│
├── YOUYOU.exe（单可执行文件、多模式）
│   ├── 默认 / desktop：Wails 3 + React + 内嵌 Runtime
│   ├── agent：API Gateway + Agent Runtime + Task Engine + Scheduler
│   │   + Memory Service + Tool Registry + SQLite（无窗口）
│   └── backup / restore / integrity：离线数据工具（不启动 Runtime）
│
├── codex.exe / codex CLI
│
├── DSH Process
│
└── Browser Process
```

实际交付为一个 `YOUYOU.exe`；`agent` 子命令保留 Runtime 完全独立运行的能力，便于无窗口部署和未来远程接入。

---

## 3. 技术选型

| 模块 | 方案 | 说明 |
|---|---|---|
| 后端 | Go | 核心 Runtime |
| 桌面 | Wails 3 | Windows 桌面应用与服务绑定 |
| 前端 | React + TypeScript + Vite | UI；通过 Wails 3 生成的绑定调用 Go Service，通过 `@wailsio/runtime` 订阅事件 |
| 数据库 | SQLite | 本地持久化 |
| 全文检索 | SQLite FTS5 | 记忆及历史搜索 |
| 数据访问 | database/sql + Repository | 控制数据库访问 |
| 日志 | slog | 结构化日志 |
| 配置 | SQLite 设置 + JSON 文件 | 当前未使用 YAML 配置 |
| ASR | sherpa-onnx | 本地语音识别 |
| 模型接口 | OpenAI-compatible API | 本地/云端统一 |
| 浏览器 | Playwright / CDP（规划） | 当前未提供可用 Adapter |
| Windows 控制 | UI Automation（规划） | 当前未提供可用 Adapter |
| Shell | os/exec + PowerShell | 命令执行 |
| MCP | MCP Client | 外部工具协议 |
| Codex | CLI Adapter（App Server / SDK 为规划） | 外部编程 Agent；当前无交互式审批通道 |
| DSH | 独立进程 Adapter | DeepSeek Harness |

具体 Go 库、版本及 Windows 兼容性在技术选型冻结前进行验证。

---

## 4. 核心模块设计

### 4.1 API Gateway

负责：

- 接收前端请求。
- 管理对话。
- 创建任务。
- 查询任务。
- 取消任务。
- 审批操作。
- 推送实时事件。

桌面端优先使用 Wails 3 的 Go Service Binding 和事件机制。绑定代码由 `wails3 generate bindings` 生成到前端仓库的绑定目录；React 组件不直接访问 SQLite 或工具实现，只调用绑定暴露的业务 Service 并订阅运行时事件。

未来 Android 接入时，通过同一套业务 Service 增加 HTTP + WebSocket Gateway。

不要让 HTTP Handler 直接调用数据库或执行工具。

### 4.2 Agent Runtime

Agent Runtime 是系统核心编排模块。

职责：

1. 接收用户输入。
2. 构建 Agent Context。
3. 读取历史会话。
4. 检索相关记忆。
5. 选择模型。
6. 规划任务。
7. 调用工具。
8. 处理工具结果。
9. 决定继续、等待、重试或结束。
10. 持久化执行状态。

建议抽象：

```go
type Agent interface {
    Run(ctx context.Context, input AgentInput) (*AgentResult, error)
}

type AgentInput struct {
    TaskID     string
    SessionID  string
    UserInput  string
    Context    AgentContext
}

type AgentResult struct {
    Status  string
    Content string
    Events  []AgentEvent
}
```

Agent 不直接操作数据库，应通过 TaskService、MemoryService、ToolRegistry 等接口访问系统能力。

### 4.3 Planner

负责将用户需求转化为执行计划。

第一版不需要复杂的多 Agent 自主协商。

建议采用：

```text
用户输入
   ↓
意图识别
   ↓
任务复杂度判断
   ↓
执行策略选择
   ├── 直接回答
   ├── 单工具调用
   ├── 多步骤计划
   └── 委派外部 Agent
```

规划结果建议结构化：

```json
{
  "goal": "分析项目代码变更",
  "steps": [
    {
      "id": "step-1",
      "type": "tool",
      "tool": "shell.git_status",
      "input": {
        "path": "D:/projects/demo"
      }
    },
    {
      "id": "step-2",
      "type": "tool",
      "tool": "filesystem.read",
      "input": {
        "path": "..."
      }
    }
  ]
}
```

注意：

- 规划结果需要 Schema 校验。
- 工具名称必须来自注册表。
- 模型不能自行定义权限。
- 执行过程中允许重新规划。
- 每个步骤都应记录状态。

### 4.3.1 交付物契约与续规划（当前实现）

文件类任务的计划包含 `deliverable`：最终交付文件的相对路径和可验收的内容要求。系统在步骤全部
执行完后、生成最终回复前，会把**真实工具输出**以及从磁盘直接读取的**交付物内容快照**交给续规划
器，由它决定是否追加步骤（例如用 `web.fetch` 读取搜索命中的正文、补取年度数据、重写报告并回读
核验）。续规划默认最多 6 轮，追加步骤仍受 20 步总上限和工具输入校验约束，轮次随计划持久化。
最终整理器同样收到交付物契约、实际内容与续规划结论；占位符、空文件或未完成的交付物必须如实
说明，不能因为写入成功或步骤状态为 `COMPLETED` 就宣称完成。最终回复前引擎还会对不存在、为空
或仍含占位符/写作说明的交付物追加不可绕过的警示。所有规划类模型调用的系统上下文都
直接带有当前时间。

### 4.4 Model Gateway

统一封装模型调用。

建议接口：

```go
type ModelProvider interface {
    Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error)
    Stream(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
}
```

支持：

- 本地 OpenAI 兼容服务。
- 云端 OpenAI 兼容服务。
- Qwen。
- DeepSeek。
- 其他兼容模型。

模型配置：

```json
{
  "id": "local-qwen",
  "name": "Local Qwen",
  "provider": "openai-compatible",
  "base_url": "http://127.0.0.1:8000/v1",
  "model": "qwen",
  "api_key_ref": "local-qwen-key"
}
```

API Key 不应明文写入普通配置文件或数据库，应使用 Windows Credential Manager 等安全存储方式。

模型路由策略：

| 场景 | 策略 |
|---|---|
| 普通问答 | 轻量模型 |
| 任务规划 | 具备工具调用能力的模型 |
| 复杂推理 | 高能力模型 |
| 编程任务 | 优先委派 Codex |
| DSH 专属任务 | 委派 DSH |

模型路由由系统策略控制，不由模型自行决定。

---

## 5. Task Engine 设计

### 5.1 核心原则

Task 是系统执行的基本单位。

一个 Task 可以包含多个 Step，一个 Step 可以调用一个工具，也可以委派给外部 Agent。

```text
Task
 ├── Step 1
 ├── Step 2
 ├── Step 3
 └── Result
```

### 5.2 状态机

```mermaid
stateDiagram-v2
    [*] --> PENDING
    PENDING --> PLANNING
    PLANNING --> RUNNING
    PLANNING --> FAILED
    RUNNING --> WAITING_APPROVAL
    RUNNING --> WAITING_INPUT
    RUNNING --> RETRYING
    RUNNING --> COMPLETED
    RUNNING --> FAILED
    WAITING_APPROVAL --> RUNNING
    WAITING_APPROVAL --> CANCELLED
    WAITING_INPUT --> RUNNING
    WAITING_INPUT --> CANCELLED
    RETRYING --> RUNNING
    RETRYING --> FAILED
    RUNNING --> PAUSED
    PAUSED --> RUNNING
    PENDING --> CANCELLED
    RUNNING --> CANCELLED
```

终态：

- COMPLETED
- FAILED
- CANCELLED

PAUSED、WAITING_APPROVAL、WAITING_INPUT 均为可继续的非终态。

实现补充（MVP）：

- 为保证用户可取消任意未终结任务，允许 `PLANNING → CANCELLED`、`PAUSED → CANCELLED`、`RETRYING → CANCELLED`、`RETRYING → PAUSED`。
- `PLANNING → PENDING` 仅用于启动恢复：规划阶段尚未产生工具副作用，可安全重置后重新规划。
- 所有任务状态转换通过 SQLite 条件更新（`WHERE id=? AND status=?`）完成，成功后先追加 `task_*` 事件，再通过统一事件总线推送给 UI/WebSocket。
- Worker 在进程异常退出后：只读且幂等的步骤自动恢复；正在执行且属于 L2–L4 或有副作用的步骤转 `WAITING_INPUT`，不自动重复执行，必须由用户明确选择继续或取消。`WAITING_APPROVAL`、`PAUSED`、`WAITING_INPUT` 原样跨重启保留。

### 5.3 任务执行流程

```text
Create Task
    ↓
Persist Task
    ↓
Planner
    ↓
Persist Plan
    ↓
Worker Claim Task
    ↓
Execute Step
    ↓
Persist Step Result
    ↓
Create Checkpoint
    ↓
Continue / Wait / Retry
    ↓
Task Completed
```

关键要求：

**数据库是任务状态的事实来源，内存中的执行对象不是。**

每次状态转换都必须持久化。

### 5.4 Checkpoint

Checkpoint 保存恢复任务所需的最小状态：

- 当前任务状态。
- 当前步骤 ID。
- 已完成步骤。
- 已完成步骤的输出引用。
- 外部 Agent 会话 ID。
- 必要的上下文快照。
- 最近一次成功持久化时间。

不能假定外部 Agent 的进程可以无条件恢复。

恢复策略：

1. 内部可恢复任务：从 Checkpoint 继续。
2. 外部 Agent 仍在运行：重新连接并查询状态。
3. 外部 Agent 已退出：根据能力判断能否继续。
4. 无法安全恢复：标记为待人工处理，不自动重复执行有副作用的步骤。

### 5.5 幂等和重试

工具调用应区分：

- 只读操作。
- 可重复操作。
- 有副作用操作。
- 不可逆操作。

重试前必须判断操作是否安全。

建议每次工具调用具有唯一 `execution_id`，用于关联请求、结果和重试记录。

对于外部 Agent、发布、文件写入等操作，不能仅靠“再次执行”来恢复。

普通安全重试耗尽后，工具返回的执行失败可进入独立 AI 失败分析与修复流程，默认最多修复 2 轮。AI 先只生成修复动作；动作成功后，再结合其实际输出判断原后续步骤是否仍适用：仍适用则保留，不适用才生成替代后续计划。已完成步骤及其结果保留，不重复执行。修复动作和替代计划都必须重新通过工具注册、启用状态及输入 Schema 校验，执行时仍走原安全策略和审批流程。恢复边界随计划持久化，以支持审批等待和进程恢复。

AI 修复只处理工具执行返回的失败结果；安全策略拒绝、审批拒绝、工作区校验或持久化等内部错误不交由模型改写。未配置可用模型、修复结果无效、修复调用失败或达到轮数上限时，任务以失败结束并保留错误信息。

### 5.6 会话工作区与任务隔离

**根目录与默认工作区**

- 工作区根目录默认为 `~/.youyou/workspace`（`os.UserHomeDir()` 下的 `.youyou/workspace`）；开发/部署可用
  `YOUYOU_WORKSPACE` 覆盖整个根目录。它不再是单一全局工作目录。
- 每个会话 (`conversations`) 保存有效工作区路径 `workspace` 与是否由用户显式选择
  `workspace_selected`。未选择时默认路径为 `<根目录>/<会话 id>`，并在创建会话或首次访问时自动创建目录。
- 非会话任务（如定时任务）默认 `<根目录>/<任务 id>`，以保持并发任务互不共享可写目录。
- 用户自定义工作区必须是一个已存在的真实文件夹；不能是磁盘根、系统目录、敏感/凭据目录，也不能位于工作区
  根目录内部或作为根目录的父目录；符号链接与 NTFS 联接目录会被拒绝（Go 的 `EvalSymlinks` 不解析联接，
  因此用 `Lstat` 的 symlink/irregular 模式显式识别）。自定义选择不回写 `AllowedDirectories`，只授权给该会话的任务。
- 删除会话不删除工作区目录；恢复默认会重新创建被删除的默认目录。

**绑定与快照**

- 会话工作区由 `SetConversationWorkspace` / `ResetConversationWorkspace` 修改；桌面端通过
  `PickWorkspaceFolder`（Wails 文件夹选择器）选取路径。Agent 模式没有图形选择器，客户端直接传路径。
- 创建任务时（聊天发送、历史消息转任务、定时触发、普通 API 创建）把当时有效的工作区写入 `tasks.workspace`。
  任务一旦创建，工作区不可再由模型或会话设置改变；切换会话工作区只影响之后新建的任务。审批恢复、暂停恢复、
  重试、崩溃恢复都使用任务上的快照。
- 绑定路径在任务规划/执行及每个步骤执行前通过 `ValidateBound` 重新校验：自定义目录若被删除、替换为
  符号链接/联接或指向系统位置即失败；托管默认目录缺省时重建，但解析结果必须仍直接位于根目录下。
  发送消息前也会先校验会话工作区，避免先写入无任务的消息。
- 旧数据库通过 `0003_workspace_bindings.sql` 增加字段；旧会话/任务在读取或首次执行时按上述规则惰性回填，
  不需要迁移时知道用户主目录。
- Planner 用户提示包含当前任务工作区；离线帮助说明相对路径的解析基准。

**执行期安全边界（内置文件工具与默认工作目录）**

- Worker 执行步骤时以 `security.WithWorkspace(ctx, task.Workspace)` 派生作用域，再执行
  `EvaluateFor` 与 `Registry.Execute`。工具适配器用同一作用域调用 `ResolveAllowedPathFor`，
  因此并发的多个会话不会共享或覆盖“当前工作区”。
- 相对路径与空路径都基于任务工作区解析；任务工作区对本次调用隐式授权，全局额外授权目录保持原有语义，
  系统敏感目录/凭据目录和越权路径仍由安全策略独立拒绝。
- 安全策略的 `AllowedDirectories` 只保存额外授权目录，不包含全局工作区根；作用域策略的有效允许根是
  “额外授权目录 + 当前任务工作区”，因此同一根目录下不同会话的默认目录不能互相访问。
- 写入/删除的根保护检查使用作用域策略，防止删除任务工作区或任一授权根。
- 外部 Agent（Codex/DSH）的默认 `working_dir` 与 Shell 工具默认工作目录同样来自任务作用域。
- 边界：上述路径强制只覆盖 `filesystem.*` 与各适配器的默认/显式工作目录。Shell/Codex/DSH 等可执行任意
  命令或具备自身工具系统的进程没有 OS 级沙箱，仍以当前 Windows 用户权限运行，命令自身可通过 `..` 或
  绝对路径访问该用户可访问的其他目录；需要强隔离时应在后续版本引入受限令牌/容器/AppContainer 等进程级
  边界，不能把“默认工作目录受限”当作文件系统隔离承诺。

**输入行为**

- 对话输入框：`Enter` 发送；`Shift+Enter` 换行。输入法组词期间（`isComposing` 或 keyCode 229）的
  `Enter` 只确认候选，不触发发送。

---

## 6. Tool Adapter 设计

### 6.1 统一接口

```go
type Tool interface {
    Name() string
    Description() string
    InputSchema() json.RawMessage
    RiskLevel() RiskLevel

    Execute(
        ctx context.Context,
        input json.RawMessage,
    ) (*ToolResult, error)
}

type ToolResult struct {
    Success bool
    Output  string
    Data    json.RawMessage
    Error   string
}
```

工具执行前必须经过：

```text
Agent
  ↓
Tool Registry
  ↓
Schema Validation
  ↓
Security Policy
  ↓
Approval Check
  ↓
Tool Adapter
  ↓
Persist Result
```

### 6.2 PowerShell Adapter

职责：

- 执行 PowerShell 命令。
- 设置工作目录。
- 配置环境变量。
- 设置超时时间。
- 获取 stdout / stderr。
- 支持取消。
- 记录退出码。

普通命令采用 `os/exec`。

需要交互式终端时再考虑 Windows ConPTY。

不能将模型生成的命令直接以管理员权限执行。

### 6.3 FileSystem Adapter

提供：

- 文件读取。
- 文件搜索。
- 目录遍历。
- 文件写入。
- 文件修改。
- 文件删除。

必须支持目录访问范围限制。

写入操作应支持变更预览和审批策略。

### 6.4 Browser Adapter

第一版建议优先采用 Playwright。

通过浏览器自动化完成：

- 页面访问。
- 内容提取。
- 点击。
- 输入。
- 下载。
- 页面截图。

浏览器内容视为不可信输入。

不能让网页内容直接控制本地命令执行权限。

### 6.5 Windows UI Automation Adapter

后续支持：

- 窗口枚举。
- 控件识别。
- 控件操作。
- 文本读取。
- 应用程序启动。

优先使用 Windows UI Automation，不把坐标点击作为默认方案。

### 6.6 Codex Adapter

优先级：

1. Codex App Server。
2. Codex SDK。
3. `codex exec` 自动化入口。

需要封装：

```go
type ExternalAgent interface {
    Start(ctx context.Context, req AgentRequest) (*AgentSession, error)
    Send(ctx context.Context, sessionID string, input string) error
    GetStatus(ctx context.Context, sessionID string) (*AgentStatus, error)
    Cancel(ctx context.Context, sessionID string) error
}
```

App Server 是实验性接口，必须隔离版本差异，保留 CLI 降级能力。

### 6.7 DSH Adapter

DSH 通过独立进程运行。

Adapter 负责：

- 生命周期管理。
- 进程启动。
- 健康检查。
- 请求发送。
- 事件接收。
- 结果解析。
- 异常恢复。

不要把 DSH 内部插件框架移植到 Go。

协议层应独立设计，以便未来 DSH 升级时不影响 Agent Runtime。

### 6.8 MCP Client

支持 MCP 工具发现和调用。

建议将 MCP Server 的工具映射为统一 Tool Registry 中的工具。

必须统一处理：

- 工具 Schema。
- 超时。
- 错误。
- 权限。
- 审批。
- 执行日志。

MCP Server 不能自动获得本地文件和命令的全部权限。

---

## 7. Memory Service 设计

### 7.1 记忆架构

```text
Memory
 ├── User Memory
 ├── Project Memory
 ├── Task Memory
 ├── Session Memory
 └── Experience Memory
```

第一版采用：

- SQLite 普通表。
- SQLite FTS5。
- 元数据过滤。
- 关键词检索。

后续再引入向量检索，不提前增加复杂度。

### 7.2 记忆写入流程

```text
Conversation / Task
       ↓
Memory Candidate
       ↓
Importance Evaluation
       ↓
User Confirmation / Policy
       ↓
Memory Repository
       ↓
SQLite + FTS5
```

长期记忆必须有来源和创建时间。

对于不确定信息，不能直接当成事实保存。

### 7.3 记忆检索流程

```text
User Input
   ↓
Extract Context Keywords
   ↓
FTS5 Search
   ↓
Metadata Filter
   ↓
Rank
   ↓
Build Agent Context
```

需要限制注入 Agent 的记忆数量和总 Token 数量。

---

## 8. Scheduler 设计

第一版使用 Go 内置调度器。

不引入独立任务调度平台。

定时任务执行流程：

```text
Scheduler
   ↓
Load Due Jobs
   ↓
Create Task
   ↓
Task Engine
   ↓
Execute
   ↓
Persist Result
   ↓
Desktop Notification
```

调度规则必须持久化。

应用重启后重新加载未执行的调度计划。

需要明确错过触发时间后的处理策略：

- 立即补执行。
- 跳过本次。
- 仅执行最新一次。

由每个任务配置决定。

Agent 通过内置 `schedule.create/list/set_enabled/delete` 工具管理 呦呦 YOUYOU 自己的持久化调度器；
不使用 Windows Task Scheduler、`schtasks` 或 `Register-ScheduledTask`。只读 `memory.list` 与
`task.list` 工具让定时简报可以读取真实持久化数据，而不是臆造内容。

---

## 9. SQLite 数据设计

> 实现以 `migrations/*.sql` 为唯一 Schema 来源。下文 DDL 是设计阶段的示例，字段可能少于
> 当前迁移（例如 `tasks` 的 `task_type/model_config_id/tools_json`、`task_steps` 的
> `title/risk_level/attempt`、`memories` 的 `valid_until/access_count`）。不要据此编写迁移或查询；
> 请直接查阅仓库迁移文件与 Repository 代码。

### 9.1 核心表

| 表名 | 说明 |
|---|---|
| conversations | 会话 |
| messages | 消息 |
| tasks | 任务 |
| task_steps | 任务步骤 |
| task_events | 任务事件 |
| task_checkpoints | 检查点 |
| tool_executions | 工具执行记录 |
| approvals | 审批记录 |
| memories | 记忆 |
| scheduled_jobs | 定时任务 |
| model_configs | 模型配置 |
| tool_configs | 工具配置 |
| agent_sessions | 外部 Agent 会话 |
| devices | 设备信息 |

V1.5 的 `0003_workspace_bindings.sql` 为 `conversations` 增加
`workspace TEXT NOT NULL DEFAULT ''` 与 `workspace_selected INTEGER NOT NULL DEFAULT 0`，为 `tasks`
增加 `workspace TEXT NOT NULL DEFAULT ''`。`conversations.workspace` 保存有效路径，`workspace_selected`
区分用户选择与默认工作区；`tasks.workspace` 是创建时的快照。

### 9.2 tasks

```sql
CREATE TABLE tasks (
    id TEXT PRIMARY KEY,
    conversation_id TEXT,
    title TEXT NOT NULL,
    description TEXT,
    status TEXT NOT NULL,
    source TEXT NOT NULL,
    workspace TEXT NOT NULL DEFAULT '',
    current_step_id TEXT,
    plan_json TEXT,
    checkpoint_json TEXT,
    result_json TEXT,
    error_message TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    started_at INTEGER,
    completed_at INTEGER
);
```

### 9.3 task_steps

```sql
CREATE TABLE task_steps (
    id TEXT PRIMARY KEY,
    task_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    step_type TEXT NOT NULL,
    tool_name TEXT,
    status TEXT NOT NULL,
    input_json TEXT,
    output_json TEXT,
    error_message TEXT,
    execution_id TEXT,
    started_at INTEGER,
    completed_at INTEGER,
    FOREIGN KEY(task_id) REFERENCES tasks(id)
);
```

### 9.4 task_events

```sql
CREATE TABLE task_events (
    id TEXT PRIMARY KEY,
    task_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    payload_json TEXT,
    created_at INTEGER NOT NULL,
    FOREIGN KEY(task_id) REFERENCES tasks(id)
);
```

事件表采用追加写入，不允许直接覆盖历史事件。

### 9.5 memories

```sql
CREATE TABLE memories (
    id TEXT PRIMARY KEY,
    memory_type TEXT NOT NULL,
    scope_id TEXT,
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    source_type TEXT,
    source_id TEXT,
    importance INTEGER DEFAULT 0,
    status TEXT DEFAULT 'active',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
```

### 9.6 数据库约束

- 开启 WAL。
- 启用外键。
- 为高频查询字段建立索引。
- FTS5 用于记忆和消息全文搜索。
- 通过 Repository 层统一写入。
- 使用有限数量的数据库连接。
- 对长事务进行控制。
- 数据库迁移使用版本管理。

SQLite 的写入并发能力有限，不能让多个模块各自随意维护写连接和长事务。

---

## 10. 事件系统

系统内部使用统一事件模型。

```go
type Event struct {
    ID        string          `json:"id"`
    Type      string          `json:"type"`
    TaskID    string          `json:"task_id,omitempty"`
    SessionID string          `json:"session_id,omitempty"`
    Timestamp int64           `json:"timestamp"`
    Payload   map[string]any  `json:"payload,omitempty"`
}
```

事件类型示例：

```text
task.created
task.started
task.planned
task.step.started
task.step.completed
task.waiting_approval
task.waiting_input
task.paused
task.completed
task.failed
task.cancelled

tool.started
tool.completed
tool.failed

agent.started
agent.event
agent.completed

approval.requested
approval.approved
approval.rejected

memory.created
memory.updated
```

事件需要先持久化，再通知 UI。

这样 UI 断线或重新打开时，可以通过事件记录恢复任务展示状态。

---

## 11. 安全设计

### 11.1 权限控制

所有工具执行必须经过统一 Security Service。

不能由模型直接决定是否需要审批。

MVP 实现中 `AutoApproveL2` 默认开启：普通本地写入、构建与常规 Shell 命令自动放行，减少逐次打断；
可在设置中关闭恢复每次 L2 审批。删除、安装、部署、发布、外部发送等 L3/L4 操作始终要求审批；凭据/
系统敏感路径、越权目录与系统任务计划/服务/注册表修改被拒绝或提升到 L3。模型输出不能修改该策略。

### 11.2 命令执行

- 默认普通用户权限。
- 禁止默认管理员权限。
- 工作目录受限。
- 高危命令拦截。
- 超时限制。
- 支持取消。
- 记录完整命令及执行结果。

桌面应用内启动的 PowerShell/cmd 子进程统一设置 Windows `HideWindow` 与 `CREATE_NO_WINDOW`，避免弹出
可见控制台窗口；stdout/stderr 仍通过管道捕获并进入工具执行记录。

### 11.3 文件访问

- 配置允许访问的目录。
- 禁止默认访问系统敏感目录。
- 文件删除必须审批。
- 大批量修改必须展示影响范围。
- 写入操作尽量提供 Diff。
- 默认工作区根目录为 `~/.youyou/workspace`（`YOUYOU_WORKSPACE` 可覆盖根目录）；每个会话未选择文件夹时
  绑定 `<根目录>/<会话 id>`，无会话任务绑定 `<根目录>/<任务 id>`。历史启动路径（cwd、`bin` 的父项目）
  不再决定会话工作区。
- 会话绑定与任务快照、并发执行期作用域隔离的详细设计见 5.6。
- 额外授权目录只保存用户明确添加的目录（最多 20 个），不再隐式把根工作区写入列表；所有会话均可访问这些
  授权目录，但相对路径仍优先在各自任务工作区内解析。
- 用户选择的自定义工作区需为既有目录，且不能是磁盘根、系统目录、敏感/凭据目录、工作区根目录本身或它的
  子目录/父目录。
- `filesystem.write` 写入 `.ps1/.psm1/.psd1` 时自动补 UTF-8 BOM（已有则不重复），避免 Windows
  PowerShell 5.1 将中文脚本按 ANSI 解析而语法报错；普通文本文件仍按原内容/原编码写入。

### 11.4 密钥管理

模型 API Key 和其他凭证使用 Windows Credential Manager 等系统安全能力。

数据库只存储凭证引用，不存储明文密钥。

### 11.5 外部内容隔离

浏览器页面、文件内容、MCP 返回值和外部 Agent 输出均属于不可信数据。

它们可以作为任务上下文，但不能修改系统权限策略、审批规则或安全配置。

---

## 12. Android 预留设计

第一版不开发 Android 客户端，但从数据和 API 设计上预留设备接入。

### 12.1 设备模型

devices 表：

```sql
CREATE TABLE devices (
    id TEXT PRIMARY KEY,
    device_name TEXT NOT NULL,
    platform TEXT NOT NULL,
    device_type TEXT NOT NULL,
    status TEXT NOT NULL,
    last_seen_at INTEGER,
    created_at INTEGER NOT NULL
);
```

### 12.2 接入架构

```text
Android Client
     |
     | HTTPS / WebSocket
     |
Go API Gateway
     |
Agent Runtime
     |
Task Engine
     |
Windows Local Tools
```

PC 是唯一 Agent Runtime 和任务执行主体。

Android 只负责：

- 发送任务。
- 查看任务。
- 接收通知。
- 审批操作。
- 查看执行结果。

未来远程访问必须增加设备身份认证、TLS 和授权机制，不能直接暴露本地控制接口。

---

## 13. 项目目录结构

```text
youyou/
├── main.go                      # 单 exe 多模式入口：默认桌面；agent/backup/restore/integrity 转交 internal/cli
├── frontend/
│   ├── src/
│   │   ├── api/                 # real/mock 适配器与共享类型
│   │   ├── components/          # Shell、任务详情、审批、Markdown、语音等
│   │   ├── hooks/
│   │   ├── lib/
│   │   ├── pages/               # 工作台/对话/任务/定时/记忆/工具/设置
│   │   └── store/
│   ├── bindings/                # wails3 generate bindings 生成
│   ├── index.html
│   ├── package.json
│   ├── tsconfig.json
│   └── vite.config.ts
│
├── internal/
│   ├── api/                     # Wails Service 与桌面文件动作
│   ├── app/                     # 组合根，不依赖 Wails
│   ├── cli/                     # 多模式入口、控制台附着与数据工具
│   ├── agent/{planner,runtime}/ # 规划、执行修复与结果整理
│   ├── gateway/                 # 认证 HTTP + WebSocket 运行时
│   ├── task/, scheduler/        # 持久任务引擎与内置调度
│   ├── tool/                    # Registry、Shell、FileSystem、external、MCP、schedule、records、websearch
│   ├── security/, workspace/    # 风险策略、审批与工作区约束
│   ├── storage/, memory/        # SQLite 与记忆
│   ├── voice/, credential/      # 本地语音与 Credential Manager
│   └── settings/, model/, modelconfig/, notification/, bus/
│
├── pkg/
│   ├── types/
│   └── events/
│
├── migrations/
├── scripts/                     # build/test 脚本
├── docs/
│   ├── README.md
│   ├── adr/
│   ├── architecture/
│   │   ├── prd.md
│   │   ├── tdd.md
│   │   └── cua/
│   ├── guides/
│   ├── reference/
│   └── project/
│
├── build/                       # Wails 3 图标、Windows 资源与打包配置
└── go.mod
```

---

## 14. 开发阶段

### 阶段一：基础工程

- Go 项目初始化。
- Wails 3 + React（TypeScript + Vite）。
- SQLite。
- Repository。
- 日志系统。
- 基础配置。
- 桌面主界面。

交付：可运行的 Windows 桌面程序。

### 阶段二：Agent Runtime

- Model Gateway。
- Agent Runtime。
- Planner。
- Tool Registry。
- 对话持久化。
- 工具调用。

交付：能够理解用户任务并调用本地工具。

### 阶段三：Task Engine

- Task 状态机。
- Task Step。
- Event Log。
- Checkpoint。
- 任务取消。
- 异常恢复。

交付：能够长期运行和恢复的任务系统。

### 阶段四：外部工具集成

- PowerShell。
- FileSystem。
- Codex。
- DSH。
- MCP。

交付：具备实际 PC 工作能力。

### 阶段五：语音、记忆和主动任务

- 本地 ASR。
- Memory Service。
- FTS5。
- Scheduler。
- 桌面通知。
- 审批中心。

交付：具备持续记忆和主动执行能力。

### 阶段六：稳定性

- 异常恢复测试。
- 权限测试。
- 长任务测试。
- 外部进程异常测试。
- 数据库并发测试。
- Windows 安装与升级测试。

---

## 15. 关键技术风险

| 风险 | 影响 | 应对 |
|---|---|---|
| Codex App Server 变化 | 集成不稳定 | Adapter 隔离，保留 CLI |
| DSH 协议变化 | 集成不稳定 | 独立进程、协议适配 |
| SQLite 写入竞争 | 任务数据异常 | Repository、短事务 |
| Agent 无限循环 | 资源消耗 | 步数、Token、时间预算 |
| 外部进程异常 | 任务中断 | 进程监控、状态恢复 |
| 模型工具调用不规范 | 执行失败 | Schema 校验、重试 |
| Prompt Injection | 本地操作风险 | 不可信输入隔离、权限策略 |
| Windows UI Automation 不稳定 | 操作失败 | 优先 API 和 Playwright |

---

## 16. 测试要求

### 单元测试

- Task 状态转换。
- Planner 结果校验。
- Tool Registry。
- 权限策略。
- Memory 检索。
- Scheduler 规则。

### 集成测试

- SQLite 持久化。
- 模型 API。
- PowerShell。
- FileSystem。
- Codex。
- DSH。
- MCP。

### 故障恢复测试

重点验证：

1. 任务执行中强制关闭程序。
2. 外部 Agent 进程意外退出。
3. 模型请求超时。
4. 工具执行超时。
5. 等待审批时重启。
6. 数据库写入失败。
7. 重复收到任务事件。

### 安全测试

- 高危命令审批。
- 文件越权访问。
- 恶意网页指令。
- MCP 工具越权。
- API Key 泄漏。
- 远程接口未授权访问。

---

## 17. 架构决策记录（ADR）

已接受、可独立追溯的决策放在 [`docs/adr/`](../adr/README.md)：

- [ADR-0001：Wails 3 + React](../adr/0001-wails3-react.md)
- [ADR-0002：SQLite 条件状态转换驱动的持久化任务运行时](../adr/0002-durable-task-runtime.md)
- [ADR-0003：单可执行文件多模式](../adr/0003-single-executable-modes.md)

“任务作为执行核心”“不采用微服务”“PC 作为唯一 Runtime”“Codex/DSH 外部进程化”等早期原则
保留在本文架构原则与 ADR-0002/0003 中，不再保留未落盘的重复编号清单。

---

## 18. 第一版架构验收标准

1. UI 与 Runtime 业务逻辑分离。
2. 所有任务状态变化可以追溯。
3. 任务执行不依赖聊天窗口存活。
4. 系统重启后能够识别未完成任务。
5. 工具调用经过统一权限检查。
6. Codex 和 DSH 不侵入核心业务。
7. 模型可以独立替换。
8. SQLite 数据可以迁移、备份和恢复。
9. 所有关键事件可以通过统一事件协议推送。
10. 后续 Android 接入不需要重写 Agent Runtime。
