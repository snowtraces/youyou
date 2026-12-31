# youyou v0.1.0

发布日期：2026-12-31

呦呦 YOUYOU 首个公开版本。它是一个 Windows 本地优先的个人 AI Agent 工作台：把对话、任务、
工具调用、审批、记忆和定时执行统一在本地 SQLite 运行时上，并通过单个可执行文件提供桌面、
无窗口 Agent Gateway 与数据维护模式。

## 首个版本包含

- **持久化任务运行时**：每条输入落成可追踪任务，支持规划、多步骤工具调用、Checkpoint、
  暂停/恢复/取消、幂等重试、崩溃恢复保护，以及工具失败后的有限次 AI 修复。
- **本地工具与外部 Agent**：内置 FileSystem、PowerShell/Shell、`schedule.*` 与只读
  `memory.list`/`task.list`；通过独立子进程接入 Codex/DSH CLI 和 MCP stdio Server。
- **安全审批与工作区边界**：L0–L4 风险分级，L2 默认自动放行且可关闭，L3 必须审批，
  L4 每次执行单独审批；内置文件工具按任务工作区与额外授权目录校验真实路径。
- **模型、记忆与自动化**：支持 OpenAI-compatible 端点、多模型配置与连接测试；五类长期记忆、
  FTS5 搜索；单次/每日/每周/间隔定时任务、运行历史与 Windows Toast 通知。
- **本地语音**：SenseVoice 模型按需下载并校验 SHA-256，可在 Windows x64 本机推理；也支持
  自定义命令型 ASR。音频不用于云端识别请求。
- **桌面与独立运行时**：Wails 3 + React 桌面工作台、托盘、单实例、深浅主题；同一个 exe 的
  `agent` 模式提供 Bearer 鉴权的 HTTP/WebSocket Gateway，`backup`/`restore`/`integrity`
  提供离线数据生命周期工具。
- **网页搜索容错**：`web.search` 在 Bing 低相关时保留用户显式查询约束并有限重试/简化，
  按顺序回退 AnySearch、Exa MCP、Keenable MCP、Firecrawl 与 DuckDuckGo；结果按词边界和
  版本标识校验相关性，不把无关结果当作当前证据。

## 开源首发整理

- 补齐 README、贡献指南、安全策略、CHANGELOG、文档索引、路线图、验证记录、Issue/PR 模板、
  Windows CI 与 Dependabot。
- 去除重复的 PRD/TDD 副本、私人本机路径、旧内部审查记录和含真实用户信息的截图。
- 统一 Go 格式与 CLI 帮助，修正 API、MCP 审批与语音默认目录等文档漂移。
- Windows 版本资源、CLI 版本与前端包版本统一为 `0.1.0`。

## 首次使用与升级

- 这是首个公开版本，没有更早的公开版本需要迁移。
- 数据目录沿用 `%APPDATA%\YOUYOU`；若你使用过开发构建，升级前请先退出全部 `YOUYOU.exe`
  进程并用 `YOUYOU.exe backup <目标.db>` 备份数据库。
- 首次运行后，在「设置 → 模型」配置任意 OpenAI 兼容端点，并在对话页顶部选择工作区文件夹。
- 未配置模型时仍可使用 README 列出的确定性本地指令。
- 发布包**未做代码签名**，Windows SmartScreen 可能提示“无法识别的应用”；请先核对下方
  SHA-256 再运行。
- 发布版使用 Windows GUI 子系统，Explorer 双击不会先弹出控制台窗口。脚本调用 `version`、
  `backup`、`integrity` 等子命令时请通过 PowerShell 管道捕获输出，例如
  `YOUYOU.exe version | Out-String`；不要在脚本里依赖裸调用同步等待。

## 系统要求与已知边界

- Windows 10/11 x64，需要 WebView2 Runtime（Windows 11 通常自带）。
- 当前仅验证 Windows；Browser 自动化、Windows UI Automation 与 Android 客户端尚未实现。
- Shell、Codex、DSH、MCP 或命令型 ASR 可执行本机命令；它们不是操作系统级沙箱，请只启用你
  信任的工具与配置。
- Gateway 默认监听 `127.0.0.1`，不提供 TLS 或设备配对，不能直接暴露到公网。
- 完整边界见仓库 [README](https://github.com/snowtraces/youyou/blob/v0.1.0/README.md) 与
  [SECURITY.md](https://github.com/snowtraces/youyou/blob/v0.1.0/SECURITY.md)。

## 发布产物

- `youyou-v0.1.0-windows-amd64.exe`，大小 **22,233,088 B（约 21.20 MiB）**
- SHA-256：`42C8DE4874889B7A7243B95168A26F8B48F01D42C1FCA5781C30246F3750BB03`

产物为单个可执行文件，已嵌入桌面与 CLI 所需代码和前端资源；无需安装其他 exe。WebView2
Runtime 由系统提供，SenseVoice 模型/运行库仅在用户触发语音准备时按需下载。

完整变更见仓库 `CHANGELOG.md` 的 `0.1.0` 小节；发布构建与校验流程见 `docs/release.md`。
