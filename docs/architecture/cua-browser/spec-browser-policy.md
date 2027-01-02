# Spec: browser-policy（浏览器 / Electron / Node 安全策略与授权门禁）

> 所属倡议：[capability-map.md](capability-map.md)
> 模块 ID：`browser-policy`
> 依赖：`cdp-protocol`
> 状态：**已实现**（2027-01-02）

## Objective

扩展现有 Computer Use 安全体系（复用 `internal/cua/policy.Gate` 的全局急停与 `TaskID` 上下文），为 Browser / Electron / Node 操作提供统一、不可绕过的授权判定与审计：

1. **调试端点不限 loopback**：允许本地与远程 `http`/`https`/`ws`/`wss` 端点；在审计事件与审批理由中显式标注 `is_loopback`。
2. **复用日常浏览器 Profile**：支持附着或启动用户日常 Profile（首次涉及日常 Profile 的会话写操作标记为 L3 需审批）。
3. **`Runtime.evaluate` / Node 执行必须审批**：任何 JS/Node 表达式求值均**不能**被普通站点/应用一次性授权自动放行，必须经 L3（普通表达式）或 L4（涉及 `cookie`/`localStorage`/`process.env`/`child_process`/`fs.`/`require(` 等高危特征）显式审批。
4. **敏感页面与密码保护**：拦截浏览器内置凭据/密码管理页面与 `is_password` 字段的写操作，并在审计日志中强制脱敏输入文本与表达式长度/摘要。
5. **任务级一次性授权**：支持按 `origin` 或 `endpoint+target` 授权普通 DOM 交互（导航、点击、输入、滚动），任务终态一键 `RevokeTask`。

## Tech Stack

- 语言：Go 1.26.0
- 复用：`internal/cua/policy`、`internal/cua/cdp`、`pkg/types`

## Commands

```powershell
go vet ./internal/cua/browserpolicy/...
go test ./internal/cua/browserpolicy/... -count=1 -v
```

## Project Structure

```text
internal/cua/browserpolicy/
  policy.go       # Gate、Operation、Decision、GrantStore、敏感 URL/表达式检测、脱敏审计钩子
  policy_test.go  # 单元测试（急停、远程端点、日常 Profile、evaluate L3/L4、密码拦截、任务授权与撤销）
```

## Success Criteria

- [x] `internal/cua/browserpolicy` 实现并与 `internal/cua/policy.Gate` 共享急停状态。
- [x] `go test ./internal/cua/browserpolicy/... -count=1` 全部通过。
