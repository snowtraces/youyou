# Spec: cua-backend（纯 Go Windows 桌面原语与 UIA 后端）

> 所属倡议：[CAPABILITY-MAP-cua.md](CAPABILITY-MAP-cua.md)
> 模块 ID：`cua-backend`
> 依赖：`cua-policy`
> 状态：**已批准**（2027-01-02）

## Objective

以 **纯 Go + Win32 / COM 系统调用**（零外部 Python/.NET 运行时依赖，保持单 `YOUYOU.exe`）实现 Windows 10/11 原生桌面操控原语，并遵循 **“UI Automation 结构化控件优先 + 截图/坐标键鼠兜底”** 与 **“后台非抢占优先 + 前台焦点兜底”** 原则。

所有写操作在真正派发 Win32/COM 调用前，必须经过 `cua-policy.Gate` 的 `Submit` 与 `Prepare` 校验。

用户故事与验收目标：
1. 能够枚举当前桌面可见顶层窗口，返回进程名、归一化路径、PID、HWND、标题、类名、逻辑/物理边界及 DPI 缩放比例。
2. 能够通过 **Windows UI Automation（COM `CUIAutomation`）** 读取指定窗口的结构化控件树（限定深度与节点数量上限），并返回稳定定位引用（`element_id` / `RuntimeId`）、`ControlType`、`Name`、`AutomationId`、`Bounds`、支持模式（`Invoke` / `Value` / `Toggle` / `SelectionItem` / `Scroll`）以及 `IsPassword` 标记。
3. 能够优先通过 UIA Pattern 在不抢占用户焦点的前提下执行 `Invoke`、`SetValue`、`Toggle`、`Scroll`；当控件不支持 UIA Pattern 时，支持回退到基于 DPI 归一化坐标的鼠标点击、滚轮、文本输入与组合键派发。
4. 能够对**目标窗口**（优先 `PrintWindow` / `BitBlt`）、**指定区域**或**全屏**截图，返回 PNG 原始字节与准确尺寸元数据，支持后续交给 `cua-vision` 缩放编码。
5. 提供非 Windows 平台的编译占位（`backend_other.go`），确保跨平台 `go vet` / `go test` 可正常通过并返回清晰的“仅支持 Windows”错误。

## Tech Stack

- 语言：Go 1.26.0
- Windows 系统调用：`golang.org/x/sys/windows`（已在 `go.mod`）+ `github.com/go-ole/go-ole`（已在 `go.mod` 中，为直接/间接依赖，引入前按规范确认）
- Win32 API：`user32.dll`、`gdi32.dll`、`kernel32.dll`、`dwmapi.dll`、`shcore.dll`、`advapi32.dll`（进程提权检测）
- COM 接口：`IUIAutomation`（`CLSID_CUIAutomation`）、`IUIAutomationElement`、`IUIAutomationInvokePattern`、`IUIAutomationValuePattern`、`IUIAutomationTogglePattern`
- 测试框架：Go 标准库 `testing`

## Commands

```powershell
# 运行本模块单元测试（含 Mock / 纯逻辑测试）
go test ./internal/cua/backend/... -count=1 -v

# 静态检查
go vet ./internal/cua/backend/...

# Windows 真机集成测试（仅手动触发，避免 CI 无桌面会话失败）
$env:YOUYOU_CUA_INTEGRATION = "1"
go test ./internal/cua/backend/... -run TestIntegration -count=1 -v

# 全量回归验证
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

## Project Structure

```text
internal/cua/backend/
  backend.go              # 跨平台接口定义：Backend, WindowInfo, UIElement, CaptureOptions, ActionRequest
  backend_other.go        # 非 Windows 占位实现
  backend_windows.go      # WindowsBackend 组合根（协调 Win32 / UIA / Policy Gate）
  win32_windows.go        # 窗口枚举、进程路径/提权检测、DPI 与坐标转换、Activate
  capture_windows.go      # 窗口/区域/全屏截图（PrintWindow + GDI BitBlt 回退）
  input_windows.go        # 后台 PostMessage/WM_CHAR + 前台 SendInput 键鼠输入（支持组合键与急停检查）
  uia_windows.go          # UI Automation COM 封装：控件树遍历（有界）、RuntimeId 缓存、Pattern 调用
  backend_test.go         # 坐标映射、控件树剪枝、策略门禁对接的纯逻辑与 Mock 测试
  integration_windows_test.go # 受 YOUYOU_CUA_INTEGRATION=1 门控的记事本/自建窗口测试
```

## 接口边界契约（供 `cua-tools` 调用）

```go
type Backend interface {
	ListWindows(ctx context.Context, filter WindowFilter) ([]WindowInfo, error)
	InspectTree(ctx context.Context, taskID string, hwnd uint64, opts TreeOptions) (*UITreeSnapshot, error)
	Screenshot(ctx context.Context, taskID string, opts CaptureOptions) (*CaptureResult, error)
	InvokeElement(ctx context.Context, req ElementActionRequest) (*ActionResult, error)
	Click(ctx context.Context, req ClickRequest) (*ActionResult, error)
	TypeText(ctx context.Context, req TypeTextRequest) (*ActionResult, error)
	KeyCombo(ctx context.Context, req KeyComboRequest) (*ActionResult, error)
	Scroll(ctx context.Context, req ScrollRequest) (*ActionResult, error)
	ActivateWindow(ctx context.Context, taskID string, hwnd uint64) (*ActionResult, error)
}
```

### 关键安全与稳定性约束

- **COM 线程隔离**：UIA 所有调用统一投递到单一专用 `runtime.LockOSThread()` 的 STA（`COINIT_APARTMENTTHREADED`）goroutine，避免多线程 COM 初始化崩溃与跨线程句柄失效。
- **有界控件树遍历**：`TreeOptions` 默认 `MaxDepth = 5`、`MaxNodes = 250`、`Timeout = 5s`，防止 Electron/浏览器大 DOM 窗口卡死。
- **DPI 感知坐标归一化**：截图与点击同时携带物理像素坐标与窗口归一化坐标（`0.0–1.0`），确保 100%/125%/150%/200% 多屏缩放下点击位置精确。
- **元素缓存与失效检测**：`UITreeSnapshot` 中的短 `element_id`（如 `e1`, `e2`）仅在当前 `TaskID + HWND` 的短生命周期缓存中映射 `RuntimeId`；操作前若控件已销毁或窗口变化，返回可恢复错误 `ErrElementStale`，提示上层重新 `inspect_tree`。
- **后台优先**：`InvokeElement` / `SetValue` 始终走 UIA Pattern；普通 `Click` / `TypeText` 在 `Background=true` 时尝试后台投递，仅在目标明确需要焦点或用户允许时才激活前台并使用 `SendInput`。
- **密码框双重防护**：在 UIA 节点读取时即检测 `IsPassword` 属性，结果中强制屏蔽其 `Value` 文本（替换为 `""` 并标记 `is_password: true`），同时在写操作前将其透传给 `cua-policy.Gate`。

## Code Style

遵循 `internal/voice/sensevoice_windows.go` 与 `internal/api/open_path_windows.go` 风格：
- 平台文件严格使用 `_windows.go` / `_other.go` 后缀。
- 所有 Win32 句柄、GDI `HBITMAP`、`HDC` 与 COM 接口用 `defer` 成对释放，防止资源泄漏。
- 错误信息使用简洁中文说明失败原因与可恢复建议。

## Testing Strategy

- **纯逻辑测试（CI 默认运行）**：坐标归一化/DPI 换算、控件树深度与节点上限剪枝、`element_id` 缓存过期、`cua-policy.Gate` 拒绝时绝不触发底层 driver 调用（使用假 driver 断言调用次数为 0）。
- **真机集成测试（本地手动运行）**：设置 `YOUYOU_CUA_INTEGRATION=1`，针对临时启动的 `notepad.exe`（或自建 Win32 测试窗口）验证窗口枚举、UIA 控件树读取、后台输入、截图尺寸与急停中止。

## Boundaries

- **Always**：
  - 写操作派发前调用 `cua-policy.Gate.Submit` 与 `Gate.Prepare`。
  - UIA COM 操作必须在单一 `LockOSThread` STA worker 中执行。
  - 所有 Win32/GDI/COM 资源严格 `defer` 释放。
- **Ask first**：
  - 若 `go-ole` 的直接引用需要提升 `go.mod` 标记，或需要引入额外的 Win32/截图第三方库。
  - 涉及全局热键（如急停快捷键）注册。
- **Never**：
  - 跳过 `cua-policy` 校验直接调用 `SendInput` 或 UIA 写方法。
  - 读取或回传密码控件的明文 `Value`。
  - 在 CI 无头环境中运行依赖真实桌面的键鼠测试。

## Success Criteria

- [ ] `internal/cua/backend` 在 Windows 上编译通过，单 exe 无新增外部运行时依赖。
- [ ] `go test ./internal/cua/backend/... -count=1` 全部通过（Mock 与纯逻辑用例）。
- [ ] 在 Windows 真机启用 `YOUYOU_CUA_INTEGRATION=1` 时，能完成枚举窗口 → 读取 UIA 树 → `Invoke`/`SetValue` → 目标窗口截图完整链路。

## Open Questions

1. **窗口截图 API**：一期使用 `PrintWindow(..., PW_RENDERFULLCONTENT)` + GDI `BitBlt` 兜底即可覆盖绝大多数 Win32/WPF/Electron 窗口；是否暂不引入更复杂的 Windows Graphics Capture（WGC）API？
   - *默认倾向*：先用 `PrintWindow` + `BitBlt` 兜底，遇到硬件加速黑屏场景再二期评估 WGC。
2. **后台输入兜底**：当 `Background=true` 遇到 Electron/现代应用忽略 `PostMessage` 时，是否默认自动提示/切换前台 `SendInput`，还是直接返回需要前台焦点的错误交由上层决策？
   - *默认倾向*：直接返回 `ErrBackgroundUnsupported` 交由上层决定是否激活前台，避免意外抢占用户输入焦点。
