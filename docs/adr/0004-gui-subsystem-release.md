# ADR-0004：Windows 发布版改用 GUI 子系统

- 状态：已接受（2026-12-31）
- 修订：取代 [ADR-0003](0003-single-executable-modes.md) 中“发布版使用 Console 子系统”的实现选择；
  单可执行文件多模式、桌面与 Agent/数据子命令复用 Core 的决策不变。

## 背景

0.1.0 的首个发布构建使用 Console 子系统。即使 `PrepareDesktopLaunch` 随后调用
`FreeConsole` 或脱离子进程，Windows 仍会在 Explorer 双击时**先**为该进程创建控制台窗口，
因此用户会看到黑窗一闪而过。参考项目 copywhere 的经验表明：主产物使用 GUI 子系统
（`-H windowsgui`）可以从源头避免该窗口。

代价是 GUI 子系统的命令行进程在部分 Shell 中不再保证被同步等待，PowerShell 的裸调用或
`>` 也可能拿不到输出。呦呦同一个 exe 还承载 `agent`、`backup`、`restore`、`integrity`、
`help`、`version` 等 CLI 模式，不能因消除黑窗而让这些模式失效。

## 决策

- Windows **生产构建**在 Go 链接阶段加入 `-H windowsgui`；`DEV=true` 开发构建保持 Console
  子系统，便于查看日志。
- 发布脚本在产物校验阶段读取 PE 头，强制要求 `Subsystem=2`（Windows GUI）；版本资源与
  CLI 版本仍统一校验。
- `internal/cli.PrepareConsole` 在 CLI 模式下工作：
  - 如果 stdout/stderr 是有效的继承管道或文件句柄，不调用 `AttachConsole`，直接写入，保证
    `YOUYOU.exe version | Out-String`、`YOUYOU.exe integrity > out.txt` 等管道/重定向可用；
  - 如果从交互终端启动而标准句柄不可用，则 `AttachConsole(ATTACH_PARENT_PROCESS)` 并重新绑定
    `CONOUT$/CONIN$`；
- 文档明确脚本应通过 PowerShell 管道或捕获获取 CLI 输出；`docs/guides/release.md` 与发布说明在
  Release 前验证版本输出、退出码和 GUI 子系统。
- 保留 `PrepareDesktopLaunch` 以兼容开发构建的 Console 行为和从共享控制台脱离；GUI 发布版
  在 Explorer 双击时没有可见控制台，Wails 直接在当前进程启动。

## 结果

- Explorer 双击发布版不会先闪黑窗；从 PowerShell/脚本调用 CLI 的能力通过管道与附加控制台保留。
- 直接裸调用 GUI 子系统的等待行为受 Shell 影响，不能同时承诺“无控制台窗口”和“所有 Shell
  都同步等待裸调用”；必须用管道/捕获或显式等待（例如 `Start-Process -Wait`）。
- 这与 copywhere 的经验属于项目特定适配，不改变单 exe 多模式与 Windows-only 的支持边界。
