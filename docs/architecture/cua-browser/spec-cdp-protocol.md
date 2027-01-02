# Spec: cdp-protocol（纯 Go CDP / V8 Inspector 传输层）

> 所属倡议：[capability-map.md](capability-map.md)
> 模块 ID：`cdp-protocol`
> 依赖：无
> 状态：**已实现并通过单元测试**（2027-01-02）

## Objective

基于仓库已引入的 `github.com/coder/websocket`（v1.8.17）构建纯 Go、零额外运行时依赖的 Chrome DevTools Protocol（CDP）与 V8 Inspector 传输层，参考 `chromedp` / `playwright-go` 的扁平会话（flat `sessionId` multiplexing）与类型化错误模型，为上层 `browser-policy`、`browser-session` 与 `browser-dom` 提供稳定、并发安全、可取消的 JSON-RPC 通信原语。

用户故事与验收目标：
1. **统一端点解析与元数据**：支持本地与远程 `http://`、`https://`、`ws://`、`wss://`（以及简写 `host:port`）调试端点归一化，准确解析 `Scheme`、`Host`、`IsLoopback` 等字段，供上层策略与审计使用（传输层不强制限制 loopback）。
2. **目标发现与分类**：通过 `/json/version` 与 `/json/list`（兼容 `/json`）发现目标，自动识别目标类别：`browser`（Chrome/Edge/Chromium/WebView2）、`electron`（`page`/`webview`/渲染进程特征）、`node`（V8 Inspector 特征）及其他辅助目标（`worker`/`service_worker`/`iframe`），返回结构化 `TargetInfo` 与 `VersionInfo`。
3. **单连接多路复用与扁平会话**：支持同一 WebSocket 连接上并发发起多条 `Call(ctx, sessionID, method, params, out)` 请求；自动分配递增 `id`，按 `id` 精确匹配响应，支持 `context.Context` 超时/取消与连接断开时唤醒所有挂起调用。
4. **事件订阅与背压保护**：提供 `Subscribe(sessionID, eventMethod)` 事件流（有界 channel），支持按 `sessionId` 与方法名（或 `*` 通配）过滤，避免慢消费者阻塞读循环（满队列时丢弃并累计 `Dropped` 计数）。
5. **优雅关闭与大消息支持**：放宽 WebSocket 单帧读取上限（至少 32 MiB，以满足 `Page.captureScreenshot` 与大 DOM/AXTree 返回），提供 `Close()` 幂等关闭并清理所有 goroutine，无资源泄漏。

## Tech Stack

- 语言：Go 1.26.0
- WebSocket：`github.com/coder/websocket v1.8.17`（已在 `go.mod`，无需新增依赖）
- JSON / HTTP：Go 标准库 `encoding/json`、`net/http`、`net/url`
- 测试框架：Go 标准库 `testing`、`net/http/httptest`

## Commands

```powershell
# 运行本模块单元测试（含并发、竞态与 Mock WS 服务测试）
go test ./internal/cua/cdp/... -race -count=1 -v

# 静态检查
go vet ./internal/cua/cdp/...

# 可选：针对本地真实 Chromium/Edge/Node 调试端口的手动集成测试
$env:YOUYOU_CDP_TEST_ENDPOINT = "http://127.0.0.1:9222"
go test ./internal/cua/cdp/... -run TestIntegration -count=1 -v

# 全量回归验证
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

## Project Structure

```text
internal/cua/cdp/
  endpoint.go       # 调试端点解析与分类（Endpoint, NormalizeEndpoint, TargetKind）
  discovery.go      # HTTP 目标发现（FetchVersion, ListTargets, ClassifyTarget）
  types.go          # JSON-RPC 请求/响应/事件报文、ProtocolError、VersionInfo、TargetInfo
  conn.go           # Client 连接核心：Dial、Call、Subscribe、readLoop、Close、统计指标
  cdp_test.go       # Mock HTTP + WebSocket 单元测试（多路复用、超时取消、错误码、背压、大消息、远程地址解析）
  integration_test.go # 受 YOUYOU_CDP_TEST_ENDPOINT 门控的真实浏览器/Node 集成测试
```

## 接口边界契约（供上层模块调用）

```go
// TargetKind classifies the runtime behind a DevTools/Inspector endpoint.
type TargetKind string

const (
	TargetBrowser  TargetKind = "browser"
	TargetElectron TargetKind = "electron"
	TargetNode     TargetKind = "node"
	TargetOther    TargetKind = "other"
)

// Endpoint describes a normalized local or remote debugging endpoint.
type Endpoint struct {
	Raw        string `json:"raw"`
	BaseURL    string `json:"base_url"`    // http(s)://host:port（仅 HTTP 发现端点）
	WSURL      string `json:"ws_url"`      // ws(s)://...（直连 WebSocket 时有值）
	Scheme     string `json:"scheme"`
	Host       string `json:"host"`
	IsLoopback bool   `json:"is_loopback"`
}

// ProtocolError wraps a CDP JSON-RPC error object.
type ProtocolError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

// Event represents one asynchronous CDP event pushed by the target.
type Event struct {
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
}

// Subscription receives filtered CDP events until Close or parent client close.
type Subscription struct {
	Events  <-chan Event
	Dropped func() uint64
	Close   func()
}

// Client is a concurrency-safe CDP / V8 Inspector WebSocket client.
type Client interface {
	Endpoint() Endpoint
	Call(ctx context.Context, sessionID, method string, params any, result any) error
	Subscribe(sessionID, method string, buffer int) *Subscription
	Done() <-chan struct{}
	Close() error
}
```

### 关键设计细节（参考 `chromedp` / CDP 规范）

- **扁平会话（Flatten Session）**：每条请求报文携带可选 `sessionId` 字段，配合 `Target.attachToTarget({flatten: true})` 即可在单条 WebSocket 上复用多个标签页/Electron WebView，避免为每个 Tab 建新连接。
- **消息读取上限**：调用 `conn.SetReadLimit(defaultReadLimit)`（默认 `32 << 20`，32 MiB），支持高清截图和大型 AXTree 快照。
- **无策略侵入**：`cdp-protocol` 仅负责传输与发现，不直接依赖 `internal/cua/policy` 或 `internal/tool`，确保依赖单向无环；安全拦截、授权和审计由上层 `browser-policy` 与 `browser-session` 负责。
- **日志脱敏预留**：错误消息中不回显敏感请求参数（如 `params` 里的输入文本/脚本源码），仅包含 `method`、`code` 和服务端 `message`。
- **HTTP 客户端超时**：发现请求默认使用独立 `http.Client`（默认超时 5s，且支持 `ctx` 取消），不修改 `http.DefaultClient`。

## Code Style

遵循仓库现有 Go 风格（参考 `internal/cua/backend/backend.go`）：
- 导出的类型、函数、常量均附简洁 GoDoc 注释。
- 错误信息使用清晰中文说明原因；协议层错误统一包装为 `*ProtocolError` 以便 `errors.As` 判定。
- 示例：

```go
func (c *wsClient) Call(ctx context.Context, sessionID, method string, params any, result any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id := c.nextID.Add(1)
	rawParams, err := marshalParams(params)
	if err != nil {
		return fmt.Errorf("编码 CDP 参数失败（%s）: %w", method, err)
	}
	ch := make(chan rpcResponse, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClientClosed
	}
	c.pending[id] = ch
	c.mu.Unlock()

	defer c.removePending(id)
	// ... write JSON frame & select on ch / ctx.Done() / c.done
}
```

## Testing Strategy

- **单元测试（CI 默认运行，`internal/cua/cdp/cdp_test.go`）**：
  1. `NormalizeEndpoint`：覆盖 `9222`、`127.0.0.1:9222`、`http://192.168.1.10:9222`、`https://...`、`wss://host/devtools/browser/...`、非法 URL；校验 `IsLoopback` 准确性。
  2. `FetchVersion` & `ListTargets`：使用 `httptest.Server` 模拟 Browser、Electron、Node.js（含 `/json` 回退）响应，断言 `TargetKind` 分类准确。
  3. 并发 `Call` 多路复用：多 goroutine 并发请求、乱序返回响应，校验每个调用方拿到正确结果且无竞态（`-race`）。
  4. `ctx` 超时/取消与远端主动断开：确保 `pending` 表清空、挂起调用及时返回错误、无 goroutine 泄漏。
  5. `ProtocolError` 透传：断言 `errors.As(err, &pe)` 能提取 `Code`/`Message`/`Data`。
  6. `Subscribe` 过滤与背压：验证 `sessionID` + `method` 过滤、`*` 通配、慢消费者不阻塞读循环且 `Dropped()` 计数正确。
  7. 大消息（> 2 MiB JSON）：验证读上限生效、完整接收无截断。
- **真机集成测试（本地手动运行）**：设置 `YOUYOU_CDP_TEST_ENDPOINT` 后验证连接真实目标、调用 `Browser.getVersion` 或 `Runtime.evaluate("1+1")` 并在结束后优雅关闭。

## Boundaries

- **Always**：
  - 复用 `github.com/coder/websocket`，不引入第二个 WebSocket 库。
  - 支持本地与远程 `http`/`https`/`ws`/`wss` 端点。
  - 使用 `context.Context` 控制发现请求、建连与每次 `Call` 超时。
  - 所有错误与日志中禁止打印 `params` 原始敏感内容。
- **Ask first**：
  - 引入新的第三方依赖（如 `chromedp/cdproto`）。
  - 修改 `go.mod` 中现有依赖版本。
- **Never**：
  - 在 `cdp-protocol` 中依赖 `internal/cua/policy`、`internal/tool` 或 UI 层（破坏无环依赖）。
  - 在生产代码中修改 `http.DefaultClient` 或全局环境变量。
  - 吞掉连接关闭错误或留下永久阻塞的读 goroutine。

## Success Criteria

- [ ] `internal/cua/cdp` 包实现上述接口契约，零新增第三方依赖。
- [ ] `go test ./internal/cua/cdp/... -race -count=1` 与 `go vet ./internal/cua/cdp/...` 全部通过。
- [ ] 覆盖 Browser / Electron / Node 三类目标发现分类、本地与远程端点解析、并发多路复用、扁平 `sessionId`、事件背压、大消息与优雅关闭。

## Open Questions

1. **是否需要内置常见 CDP Domain 的强类型 Go 结构体**（如 `DOM.*`、`Page.*`、`Accessibility.*`、`Runtime.*`）？
   - *默认倾向*：`cdp-protocol` 保持纯传输层（`method string, params any, result any`），具体 Domain 的最小强类型结构体放在 `browser-dom` 模块按需定义，避免引入庞大的代码生成层。
2. **远程调试端点的自定义请求头 / TLS 配置**：部分远程 CDP 代理需要 `Authorization` 头或自签名证书；一期是否在 `DialOptions` 中预留 `Headers http.Header` 与 `HTTPClient *http.Client`（默认遵循系统证书校验，不默认关闭 TLS 验证）？
   - *默认倾向*：预留 `Headers` 与自定义 `HTTPClient` 选项，默认保持标准 TLS 校验。
