# 贡献指南

感谢你关注呦呦 YOUYOU！我们欢迎缺陷报告、文档改进、测试补充和功能实现。提交前请先搜索
已有 Issue，避免重复；较大的功能或行为变更建议先开 Issue 对齐范围。

## 开发环境

- Windows 10/11 x64 与 WebView2 Runtime
- Go **1.26+**
- Node.js **22.12+** 与 npm
- PowerShell 7（`pwsh`）
- Wails CLI **v3.2.0**：`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0`

```powershell
git clone https://github.com/snowtraces/youyou.git
cd youyou
npm ci --prefix frontend
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

完整构建：

```powershell
pwsh -ExecutionPolicy Bypass -File .\scripts\build.ps1
```

脚本会构建前端、嵌入资源并产出单个 `bin\YOUYOU.exe`。如修改了 `internal/api.Service`
的公开方法或事件，请重新生成并提交 Wails 绑定：

```powershell
$env:PATH = "$(go env GOPATH)\bin;$env:PATH"
wails3 generate bindings -clean -ts -i
```

## 测试与检查

`scripts/test.ps1` 覆盖 `internal/...` 与 `pkg/...` 的 Go 测试，并通过独立进程执行
`internal/bus` 测试；随后在 `frontend/` 执行 `npm run typecheck` 与生产构建。已有
`node_modules` 时脚本不会升级依赖，CI 会先单独执行 `npm ci`。

```powershell
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
go vet ./internal/... ./pkg/...
gofmt -l internal pkg main.go
```

前端 Mock 预览不会访问 SQLite，只用于界面开发与截图：

```powershell
cd frontend
npm run preview
# 打开 http://127.0.0.1:5180/?mock=1
```

新增行为应附带能复现问题或验证契约的测试。修复搜索、审批、任务状态机、路径边界等
安全相关逻辑时，请同时覆盖拒绝路径，而不只测试成功路径。

## 代码风格

- Go 使用 `gofmt`，并保持 `go vet` 无告警；包内错误使用小写英文便于组合，面向用户的错误消息可保持中文。
- TypeScript 遵循现有严格类型与 React 函数组件风格；样式集中在 `frontend/src/styles.css`。
- 数据库结构只通过 `migrations/` 下的新迁移修改；不要直接编辑已发布的迁移。
- 不提交 `bin/`、`frontend/dist/`、`frontend/node_modules/`、`.smoke/`、`.task/`、`.worktrees/` 或本地数据库。
- 生成文件、截图和测试夹具不得包含真实 API Key、凭据、用户任务内容、私人路径或未脱敏日志；演示截图必须使用 Mock 数据。

## 分支与提交

- 从 `main` 创建短生命周期分支，例如 `fix/search-relevance`、`docs/readme`。
- 一个提交只做一件事；重构与行为变更尽量分开。
- 推荐使用 Conventional Commits 类型：`feat`、`fix`、`docs`、`refactor`、`test`、`chore`。
  示例：`fix(search): 收紧搜索结果相关性校验`。
- 提交信息说明“做了什么、为什么”，不要只写 `update` 或 `misc`。

## Pull Request

PR 描述中请包含：

1. 变更目的与范围；
2. 主要实现或文档调整；
3. 执行过的验证命令与结果；
4. 界面变更的脱敏前后截图（如适用）；
5. 未验证或需要维护者确认的风险。

提交 PR 前请确认：

- [ ] 已运行 `pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1`，或说明无法运行的原因。
- [ ] 新行为有测试；缺陷修复有回归测试。
- [ ] 公共 API、配置、安全边界或用户行为变化已同步更新对应文档。
- [ ] 未包含密钥、真实用户数据、私人路径或无关生成产物。
- [ ] 已阅读并遵守 [SECURITY.md](SECURITY.md)；漏洞细节不通过公开 Issue/PR 披露。

维护者会尽量在几个工作日内完成首次审阅，但本项目不承诺固定 SLA。贡献一经合并，即按
仓库的 [MIT License](LICENSE) 授权。
