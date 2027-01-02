# 版本发布流程

本文描述呦呦 YOUYOU 的标准发版步骤，参考了作者另一项目 copywhere 的发版约定，并按本项目
的 Wails 3 构建链、单 exe 多模式和历史设计做了调整。

## 1. 版本规则

- 使用 SemVer：`MAJOR.MINOR.PATCH`。首个公开版本为 `0.1.0`，Git 标签为 `v0.1.0`。
- 应用版本号不带前缀（`YOUYOU.exe version` 输出 `呦呦 YOUYOU 0.1.0`），Git 标签与发布标题带 `v`。
- 预发布阶段 `0.y.z` 的 API 与数据格式仍可能调整；破坏性变更在发布说明中单独标注。

## 2. 发版前准备

1. 确认所有待发布改动已合入 `main`、CI 通过且工作区可构建。
2. 同步下列版本与文档位置（发布脚本会校验其中关键项）：

| 位置 | 字段/说明 |
|---|---|
| `Taskfile.yml` | `vars.APP_VERSION`，Wails 构建通过 `-ldflags -X` 注入 `internal/app.Version` |
| `internal/app/core.go` | `var Version` 的默认值（直接 `go build` 时使用） |
| `build/config.yml` | `info.version` |
| `build/windows/info.json` | `fixed.file_version`、`fixed.product_version`、`0409.FileVersion`、`0409.ProductVersion`（Windows exe 属性页资源） |
| `build/windows/Taskfile.yml` | 生产与开发 `BUILD_FLAGS` 内的 `-X ...internal/app.Version` 注入 |
| `frontend/package.json`、`frontend/package-lock.json`、`frontend/src/api/mockSeed.ts` | 前端包版本与 Mock 健康状态版本 |
| `README.md`、`SECURITY.md`、`docs/reference/api.md`、`docs/architecture/prd.md`、`docs/project/roadmap.md`、`docs/project/validation.md` | 当前版本、支持版本与验证记录 |
| `CHANGELOG.md` | 顶部定稿版本小节 `## [0.1.0] - YYYY-MM-DD` |
| `release-notes.md` | 面向用户的 GitHub Release 说明，从 CHANGELOG 对应小节整理 |

其他平台的 Wails 模板（`build/darwin`、`build/ios`、`build/linux`、`build/windows` 安装器/清单）
也保留版本号，避免脚手架与实际版本混淆；它们不属于当前 Windows 支持范围。

## 3. 质量门禁与发布构建

前置环境：Windows x64、Go 1.26+、Node.js 22.12+、PowerShell 7、Wails CLI v3.2.0（脚本会安装缺失的
固定版本）。发布脚本会先校验关键版本一致性，再依次执行：

```powershell
pwsh -ExecutionPolicy Bypass -File .\scripts\build-release.ps1 -Version 0.1.0
```

脚本内部执行：

1. `scripts/test.ps1`：全部 Go 包测试、Bus 独立测试、前端 `tsc --noEmit` 与生产构建；
2. `go vet ./internal/... ./pkg/...` 与全部跟踪 Go 文件的 `gofmt -l`；
3. `scripts/build.ps1`：Wails 3 生产标签构建（含 `-H windowsgui`）、绑定与版本资源生成，产出 `bin\YOUYOU.exe`；
4. 复制到忽略目录 `dist\youyou-v0.1.0-windows-amd64.exe`，不改动 `bin\YOUYOU.exe`；
5. 在 PowerShell 管道中运行产物 `version`，检查输出、Windows `FileVersion`/`ProductVersion`
   与 `0.1.0` 一致，读取 PE 头确认 `Subsystem=2`（GUI），最后打印文件大小与 SHA-256。

> **GUI 子系统与 CLI：** Windows 发布版必须保持 GUI 子系统（`-H windowsgui`，PE `Subsystem=2`），
> 避免 Explorer 双击时先创建控制台而造成黑窗闪现（见 [ADR-0004](../adr/0004-gui-subsystem-release.md)）。
> 同一个 exe 的 `agent`/`backup`/`restore`/`integrity`/`help`/`version` 仍可用：CLI 会在管道或
> 重定向时沿用继承句柄，交互终端下会 `AttachConsole` 到父控制台。PowerShell 脚本取输出请用
> 管道（例如 `YOUYOU.exe version | Out-String`、`YOUYOU.exe integrity | Out-File result.txt`），
> 不要依赖 GUI 子系统进程在任意 Shell 中被裸调用同步等待；必要时用 `Start-Process -Wait`。
> `DEV=true` 的开发构建保持 Console 子系统，便于看日志。

主要产物：

- 文件名：`youyou-vX.Y.Z-windows-amd64.exe`（当前为 `youyou-v0.1.0-windows-amd64.exe`）
- 目录：`dist/`（已 `.gitignore`；只作为 GitHub Release 附件，**不提交进仓库**）
- 子系统：Windows GUI（双击不创建控制台；脚本按上面的管道方式调用 CLI）
- 环境：Windows 10/11 x64，需 WebView2 Runtime；发布包未签名，首次运行可能触发 SmartScreen

## 4. 写入 Release 说明

在根目录 `release-notes.md` 写入面向用户的说明，至少包括：版本号、发布日期、重点变化、
升级/兼容注意事项、系统要求、产物文件名、字节大小与 SHA-256。数值以 `build-release.ps1`
输出为准；发布说明本身不含机密信息。

示例结构：

```markdown
# youyou v0.1.0

发布日期：2026-12-31

...

## 发布产物

- `youyou-v0.1.0-windows-amd64.exe`，大小 **... B**
- SHA-256：`...`
```

## 5. 提交、打标签与推送

发布提交前按 [CONTRIBUTING.md](../../CONTRIBUTING.md) 与提交前审查要求确认变更；`main` 上的
版本提交必须包含版本/文档/发布说明与审查报告。构建产物不提交。

```powershell
git add -A
git commit -m "chore(release): 发布 0.1.0"
git tag -a v0.1.0 -m "youyou v0.1.0"
git push origin main --follow-tags
```

确认远端标签：

```powershell
git ls-remote --tags origin v0.1.0
```

推送后等待 GitHub Actions 的 Windows CI 变绿，再创建 Release。

## 6. 创建 GitHub Release

使用有 `contents: write` 权限的令牌（例如 `GH_TOKEN` 环境变量；不要把令牌写入文件或日志）：

```powershell
gh release create v0.1.0 .\dist\youyou-v0.1.0-windows-amd64.exe `
  --title "youyou v0.1.0" --notes-file release-notes.md
```

`gh` 因账户 token scope 或登录态不可用时，可直接调用 GitHub REST API：

1. `POST /repos/snowtraces/youyou/releases`：`tag_name=v0.1.0`、`name=youyou v0.1.0`、
   `body` 取 `release-notes.md`，`draft=false`、`prerelease=false`；
2. `POST https://uploads.github.com/repos/snowtraces/youyou/releases/{release_id}/assets?name=youyou-v0.1.0-windows-amd64.exe`：
   `Content-Type: application/octet-stream`，请求体为 exe 文件。

Release 附件只保留一个 exe；SHA-256 与大小写在 Release 说明里，不额外上传校验文件。

## 7. 发布校验

```powershell
gh release view v0.1.0
gh release download v0.1.0 --pattern "youyou-v0.1.0-windows-amd64.exe" --dir .\dist\verify
Get-FileHash .\dist\verify\youyou-v0.1.0-windows-amd64.exe -Algorithm SHA256
.\dist\verify\youyou-v0.1.0-windows-amd64.exe version | Out-String
```

确认：

- Release 为已发布状态（非草稿/预发布），tag 指向版本提交；
- 附件名、字节数、SHA-256 与 `release-notes.md` 一致；
- 下载后的 exe `version | Out-String` 输出 `呦呦 YOUYOU 0.1.0`，Windows 文件属性版本为 `0.1.0`；
- 在干净 Windows 10/11 x64 环境双击能打开桌面（未签名提示需说明），并做一次基本任务冒烟。

## 快速检查清单

- [ ] 版本号在所有位置一致，README/API/路线图/验证记录无旧版本残留；
- [ ] CHANGELOG 与 `release-notes.md` 定稿，日期与用户可见影响准确；
- [ ] `scripts/build-release.ps1 -Version 0.1.0` 通过，test/vet/gofmt 全部通过；
- [ ] `dist\youyou-v0.1.0-windows-amd64.exe` 为 GUI 子系统，CLI 与 Windows 资源版本正确，大小/SHA-256 已记录；
- [ ] 发布提交已推送，带签名标签 `v0.1.0` 已推送；
- [ ] CI 通过，GitHub Release 已发布且唯一附件可下载；
- [ ] 下载产物与发布说明的哈希一致，基本桌面冒烟完成。
