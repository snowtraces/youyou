# 呦呦 YOUYOU

> 有所呼，应有所应。始于鹿鸣，终于行动。

**Windows 本地优先的个人 AI Agent 工作台** — 用 Go Runtime 驱动持久化任务，以 Wails 3 + React 提供桌面界面。

[![CI](https://github.com/snowtraces/youyou/actions/workflows/ci.yml/badge.svg)](https://github.com/snowtraces/youyou/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/snowtraces/youyou?label=release)](https://github.com/snowtraces/youyou/releases/latest)
[![License](https://img.shields.io/github/license/snowtraces/youyou)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Wails](https://img.shields.io/badge/Wails-3.2.0-DF0000)](https://v3.wails.io/)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](https://react.dev/)
[![Platform](https://img.shields.io/badge/Windows-10%20%7C%2011-0078D4?logo=windows&logoColor=white)](#环境要求)

![呦呦 YOUYOU 工作台](frontend/screenshots/dashboard-light.png)

> 截图使用前端 `?mock=1` 演示数据，不代表真实数据库或真实工具执行结果。

呦呦 YOUYOU 不只是一个聊天框。每条输入都会落成可追踪、可暂停、可恢复的持久化
任务，由独立 Worker 规划、调用工具、请求审批、重试并恢复；关闭主窗口后，任务仍在
托盘中继续执行。记忆、定时任务、本地语音、外部 Codex/DSH、MCP 工具和桌面通知共享
同一套 SQLite 数据与安全边界。

> **项目状态：** 当前为 `0.2.0`，仅支持并验证 Windows 10/11 x64。Browser 自动化、
> Windows UI Automation 与 Android 客户端尚未实现，详见[已知边界](#已知边界)。

## 核心能力

| 模块 | 能力 |
|---|---|
| 对话 | 多轮历史、Markdown/代码块、会话重命名/置顶/删除、全文搜索、消息转独立任务、会话级工作区 |
| Agent Runtime | 意图路由、离线确定性指令、OpenAI 兼容模型规划、交付物契约与验收、执行计划校验、多步骤执行、基于真实证据的有限次续规划、工具失败后的有限次 AI 修复 |
| 持久任务 | 10 个状态、SQLite 步骤/事件/审批/工具记录、Checkpoint、暂停/恢复/取消、幂等重试、崩溃恢复保护 |
| 安全审批 | L0–L4 风险分级、L2 默认自动放行且可关闭、L3/L4 审批持久化、高危命令拦截、任务级工作区隔离 |
| 工具 | FileSystem、PowerShell/Shell、Codex/DSH Adapter、MCP stdio、内置调度工具、网页搜索多引擎回退与网页正文读取 `web.fetch` |
| 记忆与自动化 | 五类长期记忆、默认开启的自动沉淀（证据校验、去重归并、自动重建摘要）、分层记忆树（作用域画像 → 主题卡 → 原子事实）、FTS5 搜索、渐进披露与 `memory.read` 只读下钻、单次/每日/每周/间隔定时任务、运行历史和 Windows Toast 通知 |
| 模型与语音 | 多模型配置与连接测试；SenseVoice 本地推理（按需下载校验）或自定义命令型 ASR |
| 桌面与运行时 | 托盘、单实例、深浅主题、响应式布局；同一个 exe 提供桌面、无窗口 Agent Gateway 和数据维护模式 |

## 环境要求

- Windows 10/11 x64，已安装 WebView2 Runtime（Windows 11 通常自带）
- Go **1.26+**
- Node.js **22.12+** 与 npm（Vite 8 要求 `^20.19.0 || >=22.12.0`）
- PowerShell 7（`pwsh`）
- Wails CLI **v3.2.0**；`scripts/build.ps1` 在缺失时会自动安装固定版本

## 快速开始

### 下载并运行（推荐）

从 [GitHub Releases](https://github.com/snowtraces/youyou/releases/latest) 下载
`youyou-v0.2.0-windows-amd64.exe`，可重命名为 `YOUYOU.exe`，然后双击运行。发布包未做
代码签名，Windows SmartScreen 可能提示“无法识别的应用”，请先核对发布页的 SHA-256；
发布页也提供版本说明与校验值。发布版使用 GUI 子系统，双击不会弹出控制台窗口；脚本调用
`version`、`backup` 等 CLI 子命令时请用管道捕获输出（例如 `YOUYOU.exe version | Out-String`）。

### 从源码构建

```powershell
git clone https://github.com/snowtraces/youyou.git
cd youyou
pwsh -ExecutionPolicy Bypass -File .\scripts\build.ps1
.\bin\YOUYOU.exe
```

构建产物为单个 `bin\YOUYOU.exe`。无论是下载的发布包还是本地构建，首次启动后：

1. 打开「设置 → 模型」，添加任意 OpenAI 兼容端点，保存并测试。
2. 在对话页顶部选择工作区文件夹。未选择时使用 `~/.youyou/workspace/<会话 id>`；内置文件工具的权限限定在当前任务工作区及额外授权目录内。
3. 可选：在「设置 → 语音」准备 SenseVoice 资源（首次约 250 MiB，带 SHA-256 校验）或配置本地命令型 ASR。
4. 在对话页输入任务。涉及写入、删除或命令执行时，右侧任务详情会展示步骤和审批卡片。

### 不配置模型也能用

以下确定性指令适合验证本地工具链路（请先选择项目工作区）：

```text
读取文件 README.md
查看目录 .
在 src 中搜索 task
执行命令 Get-ChildItem -Force
记住：我的后端主要使用 Java 和 Go。
/tool filesystem.read {"path":"README.md"}
```

`/tool <工具名> <JSON>` 仍经过工具注册、Schema、风险分级和审批，不会绕过安全策略。

## 运行模式

```powershell
.\bin\YOUYOU.exe                   # 默认：桌面应用
.\bin\YOUYOU.exe desktop           # 同上，显式模式
.\bin\YOUYOU.exe agent             # 无窗口 Core + 认证 HTTP/WebSocket Gateway
.\bin\YOUYOU.exe backup <目标.db>  # SQLite 一致性备份
.\bin\YOUYOU.exe integrity         # 数据库完整性检查
.\bin\YOUYOU.exe restore <备份.db> # 恢复备份（先关闭所有桌面/agent 进程）
.\bin\YOUYOU.exe help              # 全部用法与环境变量
```

独立 Agent Gateway 示例：

```powershell
$env:YOUYOU_AGENT_ADDR = "127.0.0.1:8787"
$env:YOUYOU_AGENT_TOKEN = "replace-with-at-least-16-random-characters"
.\bin\YOUYOU.exe agent
```

接口与鉴权细节见 [docs/reference/api.md](docs/reference/api.md#3-独立-agent-gateway)。

## 数据与密钥

| 内容 | 位置 |
|---|---|
| 数据根目录 | `%APPDATA%\YOUYOU`（可由 `YOUYOU_DATA_DIR` 覆盖） |
| SQLite 主库 | `%APPDATA%\YOUYOU\youyou.db` |
| 日志 | `%APPDATA%\YOUYOU\logs\desktop.log`（JSON Lines） |
| 本地语音资源 | `%APPDATA%\YOUYOU\voice` |
| MCP 配置 | `%APPDATA%\YOUYOU\mcp.json`（见 [MCP 配置](docs/reference/api.md#4-mcp-配置)） |
| Gateway 令牌 | `YOUYOU_AGENT_TOKEN`；未设置时使用或生成 `<数据目录>\agent.token` |
| 模型 API Key | Windows Credential Manager，目标名 `YOUYOU/model/<model-id>`；SQLite 只保存引用 |

其他环境变量：

- `YOUYOU_WORKSPACE`：工作区根目录，默认 `~/.youyou/workspace`。
- `YOUYOU_AGENT_ADDR`：Agent Gateway 监听地址，默认 `127.0.0.1:8787`。
- `YOUYOU_DEBUG_PORT`、`YOUYOU_SMOKE_MS`：仅用于开发调试或自动化冒烟，不应在生产环境启用。

SQLite 使用 WAL、外键、版本化迁移与只追加任务事件。备份使用一致性快照；恢复前必须关闭
所有 `YOUYOU.exe` 桌面与 Agent 进程。详见 [数据备份与恢复](docs/reference/api.md#5-数据备份与恢复)。

## 安全与隐私

- **本地优先不等于离线。** 使用云端模型时，任务上下文会发送给所选模型服务；`web.search`
  会把查询发送给当前搜索服务及其备选引擎；`web.fetch` 会直接请求检索结果或页面内链接指向的
  公网地址，并把提取出的正文作为不可信数据交回模型。
- **审批不是由模型决定的。** 工具注册表确定基础风险，安全策略独立校验路径、命令和审批条件。
  普通 L2 操作（本地写入、构建、常规命令）默认自动放行，可在「设置 → 安全」关闭
  “自动通过普通 L2 操作”；L3/L4 操作必须审批，L4 每次执行单独审批。
- **Shell、Codex、DSH 不是操作系统沙箱。** 内置 FileSystem 会按任务工作区与额外授权目录
  校验真实路径，但外部进程仍以当前用户权限运行，不自动提权。不要让它执行来源不明的指令。
- **语音隐私分模式。** SenseVoice 在本机推理；命令型 ASR 会把临时 WAV 交给用户配置的程序，
  该程序自身的联网与存储行为不受本项目控制。详见 [语音说明](docs/guides/voice.md)。
- **Gateway 仅适合回环或受信网络。** 它使用 Bearer 鉴权，默认只监听 `127.0.0.1`，不提供 TLS，
  不要直接暴露到公网。

完整模型与漏洞报告流程见 [SECURITY.md](SECURITY.md)。

## 架构

```mermaid
flowchart LR
    UI["Wails 3 / React<br/>frontend"] -->|Wails Binding| API["internal/api.Service"]
    Remote["YOUYOU.exe agent / 远程客户端"] -->|Bearer HTTP + WebSocket| GW["internal/gateway"]
    GW --> API
    API --> CORE["internal/app.Core"]
    CORE --> CHAT["Chat Runtime"]
    CORE --> ENGINE["Task Engine"]
    CORE --> SCHED["Scheduler"]
    CORE --> VOICE["Voice Manager"]
    ENGINE --> PLAN["Planner / Model Gateway"]
    ENGINE --> REG["Tool Registry"]
    ENGINE --> SEC["Security Service"]
    ENGINE --> DB[(SQLite + FTS5)]
    MEM["Memory Service"] --> DB
    REG --> LOCAL["FileSystem / Shell / Codex / DSH / MCP / web.search / web.fetch"]
    CORE --> BUS["Event Bus"] -->|youyou:event / WebSocket| UI
```

- `internal/app.Core` 不依赖 Wails，桌面与 `agent` 模式复用同一套运行时。
- 关键状态先写 SQLite 再发事件；UI 断线后从数据库重读即可恢复。
- 设计背景见[技术设计](docs/architecture/tdd.md)与 [ADR](docs/adr/README.md)。

```text
main.go                       单 exe 入口与桌面窗口装配
internal/
  agent/{planner,runtime}/    规划、执行、修复与结果整理
  api/, gateway/              Wails 绑定与认证 HTTP/WebSocket
  app/, bus/, cli/            Core 组合根、事件总线、CLI 参数解析
  cua/{backend,policy,tools}/ 原生 Windows 桌面操控（UIA/Win32/授权）
  credential/, settings/      凭据存储、应用设置与代理探测
  model/, modelconfig/        模型网关、多模态图像处理与配置服务
  memory/, notification/      分层记忆树与系统通知
  task/, scheduler/           持久任务引擎与定时调度器
  security/, workspace/       风险策略、审批与工作区约束
  tool/                       内置工具、外部 Agent、MCP 与网页搜索
  storage/, voice/            SQLite 存储与本地语音
pkg/                          公共可复用包（events, readability, types）
frontend/                     React 19 + TypeScript + Vite
migrations/                   SQLite 版本化迁移
build/                        Wails 3 构建模板与平台资源
scripts/                      构建、发版与测试脚本
docs/                         产品、架构、指南、参考、ADR 与验证文档
```

## 开发与测试

```powershell
# Go 包测试、Bus 独立测试、前端 typecheck 与生产构建
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1

# Go 静态检查
go vet ./internal/... ./pkg/...

# 前端 Mock 预览（不会读写 SQLite）
cd frontend
npm ci
npm run typecheck
npm run preview
# 打开 http://127.0.0.1:5180/?mock=1
```

`scripts/test.ps1` 不会运行浏览器端到端测试，也不调用真实大模型、语音资源或外部 Agent 账号。
完整构建、绑定生成、提交规范与 PR 检查清单见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 已知边界

- **平台：** 当前仅验证 Windows 10/11 x64；没有 macOS、Linux 或 Android 客户端。
- **构建模板：** `build/` 中保留了 Wails 3 生成的其他平台脚手架，未纳入 CI 或支持范围，
  不代表已验证的跨平台构建。
- **工具：** Browser（Playwright/CDP）与 Windows UI Automation 尚未实现；Codex/DSH Adapter 通过
  独立 CLI 子进程接入，未实现交互式审批通道或原生 session resume。
- **模型与语音：** 仅 OpenAI-compatible Chat Completions；没有向量检索、Provider 级 failover
  或 UI token 流式展示。SenseVoice 真实模型准确率未纳入自动测试，命令型 ASR 由用户自行配置。
- **桌面分发：** 提供单个可执行文件，未生成签名安装包、MSIX/NSIS 或自动更新。
- **其他：** Gateway 无内置 TLS/设备配对；`web.search` 依赖第三方服务，不保证 SLA；
  `max_concurrent_tasks` 与 `max_task_steps` 修改后需重启生效。

更完整的路线与历史设计见 [docs/project/roadmap.md](docs/project/roadmap.md)、[PRD](docs/architecture/prd.md)、[TDD](docs/architecture/tdd.md)。

## 文档

| 文档 | 内容 |
|---|---|
| [docs/README.md](docs/README.md) | 文档索引与阅读路径 |
| [docs/reference/api.md](docs/reference/api.md) | Wails 方法、事件、Gateway 与 MCP 协议 |
| [docs/guides/voice.md](docs/guides/voice.md) | 本地语音架构、资源校验与隐私边界 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 开发环境、代码规范、提交与 PR 流程 |
| [SECURITY.md](SECURITY.md) | 漏洞报告与安全模型 |
| [CHANGELOG.md](CHANGELOG.md) | 版本与重要变更记录 |
| [docs/guides/release.md](docs/guides/release.md) | 版本一致性、质量门禁、发布构建与 GitHub Release 流程 |
| [docs/project/validation.md](docs/project/validation.md) | 验证范围、命令与未覆盖项 |
| [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) | 第三方归属与许可说明 |

## 贡献与许可

欢迎通过 Issue 报告问题和提出建议，通过 Pull Request 提交修复；参与前请阅读
[CONTRIBUTING.md](CONTRIBUTING.md)。安全问题请按 [SECURITY.md](SECURITY.md) 私下报告，不要公开提交漏洞细节。

本项目采用 [MIT License](LICENSE)。SenseVoice、sherpa-onnx 等第三方组件遵循各自许可，
详见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
