# 验证记录

本文记录最近一次在维护者环境可复现的检查，不等同于对所有 Windows 配置、第三方服务或
真实模型行为的保证。功能边界见 [README](../../README.md#已知边界)，安全模型见 [SECURITY.md](../../SECURITY.md)。

## 环境

- 日期：2027-01-01
- 系统：Windows 11 x64
- Go：1.26.4（`windows/amd64`）
- Node.js / npm：22.19.0 / 11.12.1
- Wails CLI：v3.2.0

## 自动化检查

| 检查 | 命令 | 结果 |
|---|---|---|
| Go 测试（`internal/...`、`pkg/...`）与 Bus 独立测试 | `pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1` | 通过 |
| 前端类型检查与生产构建 | 同上（`tsc --noEmit`、`vite build --mode production`） | 通过 |
| Go 静态检查 | `go vet ./internal/... ./pkg/...` | 通过 |
| Go 格式检查 | 对跟踪的 `*.go` 运行 `gofmt -l` | 无输出 |
| 生产依赖审计 | `npm audit --omit=dev --registry=https://registry.npmjs.org` | 0 vulnerabilities |
| Wails 桌面构建 | `pwsh -ExecutionPolicy Bypass -File .\scripts\build.ps1` | 通过，产出 `bin\YOUYOU.exe` |
| 0.2.0 发布构建 | `pwsh -ExecutionPolicy Bypass -File .\scripts\build-release.ps1 -Version 0.2.0` | 通过，产出 `dist\youyou-v0.2.0-windows-amd64.exe` |

`scripts/test.ps1` 需要已安装的依赖；CI 在 Windows runner 上先执行 `npm ci` 再运行同一脚本。
本机使用区域镜像时，`npm audit` 的审计端点可能未实现；请用官方 registry 重试后再记录结果。

### 构建说明

2027-01-01 在本机执行 `scripts/build-release.ps1 -Version 0.2.0` 通过。
发布脚本先运行完整测试、`go vet` 与 `gofmt` 检查，再由 Wails 生成绑定、前端与 Windows 版本资源，
得到单个 GUI 子系统可执行文件 `dist\youyou-v0.2.0-windows-amd64.exe`：

- 大小：`22,966,784 B`（约 `21.90 MiB`）
- SHA-256：`BBA3C409EA074DD6C57F5F76BC0356433C447F390E85F6FC317364B0149437E4`
- CLI `version`：`呦呦 YOUYOU 0.2.0`
- Windows 文件资源：`FileVersion=0.2.0`、`ProductVersion=0.2.0`
- PE 子系统：`Subsystem=2`（GUI，Explorer 双击不会先创建控制台窗口）
- 构建参数包含 `-tags production -trimpath -H windowsgui`，并通过 `-X github.com/snowtraces/youyou/internal/app.Version=0.2.0` 注入版本

对同一 GUI 子系统产物做管道 CLI 复核：`version` 退出码 0、`help` 退出码 0、未知子命令退出码 2；
在隔离 `YOUYOU_DATA_DIR` 下运行 `integrity` 与 `backup` 均退出码 0，且生成了可恢复备份。

Windows 发布物未签名，因此“构建成功”不等于已通过代码签名或安装器验证。

## 覆盖范围

- SQLite 迁移、外键/WAL、只追加事件、备份/恢复与完整性检查。
- 任务状态机、审批、暂停/恢复/取消、幂等重试、崩溃恢复、AI 失败修复与后续计划校验。
- 路径/工作区隔离、风险策略、Shell 隐藏窗口、FileSystem、Codex/DSH 假 CLI、MCP 假 Server。
- `web.search` 的 360 搜索（`so.com`）/Bing RSS/DDG 解析、AnySearch/Exa/Keenable/Firecrawl 请求解析、回退顺序、浏览器会话与 Cookie 保持、
  查询简化边界、显式 `site:` 约束、相关性词边界/版本号、Firecrawl 失败语义与错误长度上限。
- 模型网关 Chat/Stream/Router、Planner、Chat Runtime、Memory/FTS、Scheduler、通知、语音 WAV/
  预处理/下载校验/命令 Provider、Gateway HTTP/WebSocket、Wails API 与凭据管理。

## 未在自动检查中覆盖

- 真实云端或本地大模型调用、真实 Codex/DSH 账号与交互式审批通道。
- 下载真实 SenseVoice 模型后的长语音识别准确率基准；自动测试使用模拟资源与小型夹具。
- 完整 GUI 交互的持续集成端到端测试；`frontend/screenshots/` 是 `?mock=1` 演示数据。
- 签名证书、MSIX/NSIS 安装器、自动更新、跨平台桌面构建。
- 第三方搜索服务的持续可用性与 SLA；它们只是回退链的外部依赖。

提交修复时请在 PR 中附上本次实际执行的命令与结果；不要复制本文结论替代重新验证。
