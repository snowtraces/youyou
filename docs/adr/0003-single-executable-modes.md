# ADR-0003：单可执行文件多模式

- 状态：已接受（2026-12-30）；Console 子系统实现由 [ADR-0004](0004-gui-subsystem-release.md) 修订（2026-12-31）
- 修订：取代早期 TDD 的桌面/Agent 双可执行文件交付，以及单独的运维工具。

## 背景

桌面、无窗口 Agent Runtime 与数据库维护复用同一套 Go Core。分成三个可执行文件增加下载、
更新与分发成本，但独立运行能力和运维边界仍必须保留。

## 决策

- 只构建一个 Windows 可执行文件 `YOUYOU.exe`（Console 子系统，桌面模式自行释放或脱离控制台）：
  - 默认或 `desktop`：启动 Wails 3 + React 桌面及内嵌 Runtime；
  - `agent`：无窗口运行完整 Core 与认证 HTTP/WebSocket Gateway；
  - `backup <file>` / `restore <file>` / `integrity`：先于 Runtime 初始化执行 SQLite 工具；
  - `help` / `version`：查看用法与版本。
- 各模式复用现有 `internal/api`、`internal/app.Core`、`internal/gateway`、`internal/storage`
  与 `internal/cli`，不复制业务逻辑。
- Windows 构建使用 Console 子系统，让 CLI 命令在 cmd/PowerShell 中同步执行、输出流可用并
  正确返回退出码。桌面模式做启动适配：若控制台仅属于本进程（Explorer 双击/快捷方式），
  `FreeConsole` 后直接运行 Wails；若控制台与父 Shell 共享，则以 `DETACHED_PROCESS |
  CREATE_NEW_PROCESS_GROUP` 启动内部 `YOUYOU_DESKTOP_CHILD=1` 的 `desktop` 子进程并立即退出，
  使 Shell 提示符不被阻塞、桌面也没有常驻控制台窗口。

## 结果

- 分发物只有 `bin\YOUYOU.exe` 一个文件。
- 文档中的独立 Runtime、离线恢复和安全边界仍然成立。
- `wails3 build` 是唯一构建步骤；测试脚本覆盖 `internal/cli` 的模式解析与备份恢复。
