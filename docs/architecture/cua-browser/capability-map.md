# Capability Map: youyou-cua-browser

> 状态：**已批准**（2027-01-02）
> 目标：为 `youyou` Computer Use 增加 **浏览器（Chromium/Edge/Chrome）、Electron 应用与 Node.js（V8 Inspector）** 的结构化操作增强，补齐 [youyou-computer-use](../cua/capability-map.md) 中预留的浏览器专项范围。

## 已确认的架构决策

1. **首期范围**：6 个模块全部纳入本倡议，按依赖顺序逐模块推进（覆盖浏览器、Electron 与 Node.js V8 Inspector）。
2. **协议实现路线**：纯 Go 实现 CDP / V8 Inspector 客户端，复用 `go.mod` 中已有的 `github.com/coder/websocket`（v1.8.17），参考主流实现（如 `chromedp`、`playwright-go` 与 CDP 官方协议规范）的设计模式，保持单 `YOUYOU.exe` **零额外 Playwright / Node.js 运行时依赖**（[cdp-shot.mjs](../../../scripts/cdp-shot.mjs) 保留作手工排障参考）。
3. **浏览器 Profile 策略**：支持**复用用户日常浏览器 Profile**（同时保留附着已有调试端口与可选隔离目录能力）；涉及 Cookie/登录态/历史记录的操作在 `browser-policy` 与 `browser-session` 中明确审计与授权边界。
4. **`Runtime.evaluate` / Node 代码执行权限**：允许在经过 **L3/L4 显式审批**后执行表达式或 Node 调试代码，禁止未经审批静默执行。
5. **调试端点范围**：**不限制为本机 loopback**，传输层支持本地与远程 `http`/`https`/`ws`/`wss` 调试端点；连接元数据保留 `IsLoopback`、`Scheme`、`Host` 供策略层审计与提示。

## 模块表

| Module id | Responsibility | Depends on | Spec |
|---|---|---|---|
| `cdp-protocol` | 纯 Go CDP / V8 Inspector 传输层：WebSocket 会话、请求/响应多路复用、`sessionId` 扁平会话、事件订阅、目标发现（`/json/list`、`/json/version`）、超时与自动断线清理；支持本地与远程 Browser、Electron、Node 目标 | — | [spec-cdp-protocol.md](spec-cdp-protocol.md)（已实现） |
| `browser-policy` | 扩展 `internal/cua/policy`：Origin/URL/远程端点审计与审批、任务级站点/应用授权、日常 Profile 与凭据保护、`Runtime.evaluate`/Node 代码执行 L3/L4 审批门禁、非可信内容标记 | `cdp-protocol` | [spec-browser-policy.md](spec-browser-policy.md)（已实现） |
| `browser-session` | 浏览器与 Electron/Node 生命周期及目标管理：附着已有调试端口（含远程）、探测本机 Chrome/Edge/Electron/Node 实例、复用日常 Profile 或按需启动实例、多标签页/多 WebView 目标切换与资源清理 | `cdp-protocol`, `browser-policy` | [spec-browser-session-dom.md](spec-browser-session-dom.md)（已实现） |
| `browser-dom` | 高阶语义操作原语：AXTree/精简 DOM 快照与稳定短引用 `ref`（失效返回可恢复错误）、导航、点击/输入/选择/滚动、等待元素/网络空闲、页面截图、Console/Page Error/Network 失败收集 | `browser-session`, `browser-policy` | [spec-browser-session-dom.md](spec-browser-session-dom.md)（已实现） |
| `browser-tools` | 面向 `internal/tool.Registry` 的 `browser.*` 工具适配器（严格 JSON Schema、`additionalProperties: false`、`Previewer` 脱敏预览、`untrusted: true` 元数据、工具分组开关），覆盖 Browser/Electron/Node 操作入口 | `browser-dom`, `browser-session`, `browser-policy` | [spec-browser-tools-runtime.md](spec-browser-tools-runtime.md)（已实现） |
| `browser-runtime` | 规划器与任务引擎集成（`browser.*` 与 `computer.*` 路由协同、与 `cua-vision` 截图协同、失败重拍/重取快照）、设置页开关及任务详情 UI 状态展示 | `browser-tools` | [spec-browser-tools-runtime.md](spec-browser-tools-runtime.md)（已实现） |

## 构建顺序

```text
cdp-protocol → browser-policy → browser-session → browser-dom → browser-tools → browser-runtime
```

- 依赖单向无环；跨模块契约定义在提供方模块的 Spec 中。
- 每个模块按 `Specify → Plan → Tasks → Implement` 独立门禁推进。
