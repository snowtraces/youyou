# Changelog

本项目遵循 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/) 的组织方式；
日期使用本地日期，版本号在产品发布前随 `main` 演进。

## [0.1.0] - 2026-12-31

首个公开版本。Windows x64 单文件发行版包含桌面工作台、Agent Gateway 与数据维护模式。

### Added

- 发布流程、版本一致性检查与单文件发布产物校验；版本资源与 CLI/健康检查统一为 `0.1.0`。

### Changed

- 按开源项目惯例重组 README、贡献指南、安全策略、API/语音/设计文档与验证记录，删除重复的
  PRD/TDD 副本，并清理私人路径、内部运行记录与演示/真实截图的混淆。
- Go 源码统一经 `gofmt` 格式化，CLI 帮助中的默认工作区说明与实际行为一致。
- 网页搜索回退链为每个引擎设置独立时间预算，工具超时调整为 45 秒，避免单个慢响应耗尽整次回退。
- `frontend/package.json` 声明 Node/npm 版本范围并统一包版本；移除 npm 不支持的 `.npmrc` 选项，
  锁文件改用官方 npm registry 地址，保留原有依赖版本。
- 将搜索查询候选、分词、相关性与约束校验拆分到 `internal/tool/websearch/query.go`，让
  `search.go` 聚焦工具入口、回退链与各引擎 HTTP 解析。

### Fixed

- Windows 发布版改用 GUI 子系统，修复 Explorer 双击时先创建控制台而闪现黑窗的问题；
  同一个 exe 的 CLI 模式通过继承管道或 `AttachConsole` 保留输出与命令能力。
- `web.search` 不再删除用户显式写出的 `site:`、引号短语、排除词或“官方/政府”等主题词；
  可安全切分的查询才生成简化候选，无法可靠切分的长中文词不会被粗暴截断。
- 搜索结果相关性改用拉丁词边界与中文二元组，保留 IPv6/GPT-4/ISO 27001 等版本标识，并要求主题
  锚点及数字标识匹配；`latest` 等噪声词不能单独放行无关结果。
- 搜索引擎错误详情统一限长，避免上游错误正文绕过响应大小预算；Firecrawl `success:false`
  不再被误报为成功但无结果。

### Documentation

- 补充 `CONTRIBUTING.md`、`SECURITY.md`、Issue/PR 模板与 Windows CI。

## 开发里程碑（`0.1.0` 之前）

### V1.5 — 会话工作区与输入行为

- 会话绑定工作区文件夹；任务创建时快照工作区，文件工具、重试与崩溃恢复沿用快照。
- Enter 发送、Shift+Enter 换行；输入法组词期间不误发送。

### V1.4 — 品牌与界面精简

- 统一使用 **呦呦 / YOUYOU** 命名、`youyou:event` 事件通道与 `%APPDATA%\YOUYOU` 数据目录。
- 界面移除营销式装饰，只保留功能、数据、状态和必要的校验/风险提示。

### V1.3 — 审批与调度

- 普通 L2 操作默认自动放行，可在设置中关闭；L3/L4 仍必须审批。
- 新增内置 `schedule.*` 工具、只读 `memory.list`/`task.list`；Shell 子进程隐藏控制台窗口。

### V1.2 — 单可执行文件

- 桌面、Agent Gateway 与 `backup`/`restore`/`integrity` 合并到单个 `YOUYOU.exe`。

### V1.1 — Wails 3 + React

- 桌面壳与前端迁移到 Wails v3.1.0、React 18、TypeScript 与 Vite。

### V1.0 — 本地 Agent MVP

- 持久化任务运行时、模型网关、工具注册与审批、SQLite 存储、记忆、调度、通知和本地语音。
