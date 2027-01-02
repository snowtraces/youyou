# Spec: cua-vision（模型网关多模态图片支持）

> 所属倡议：[CAPABILITY-MAP-cua.md](CAPABILITY-MAP-cua.md)
> 模块 ID：`cua-vision`
> 依赖：无（基础模块）
> 状态：**已批准**（2027-01-02）

## Objective

扩展 `youyou` 的模型网关 `internal/model`，使其在保持 **100% 向后兼容现有纯文本调用**的前提下，支持 OpenAI-compatible 的多模态图片消息（`content` 数组中的 `text` 与 `image_url` / base64 data URL）。同时提供统一的图像归一化与体积/尺寸上限控制，为后续 `cua-runtime` 将授权窗口截图回传给视觉模型提供可靠基础。

用户故事与验收目标：
1. 现有所有使用 `Message{Role, Content: "text"}` 的调用方序列化行为不变（JSON 仍输出 `"content": "..."` 字符串，兼容不支持数组格式的纯文本模型）。
2. 当消息携带图片附件（`Parts` 或 `Images`）时，序列化为 OpenAI-compatible 多模态数组：
   ```json
   [
     {"type": "text", "text": "..."},
     {"type": "image_url", "image_url": {"url": "data:image/jpeg;base64,...", "detail": "auto"}}
   ]
   ```
3. 提供纯 Go 图像预处理工具（缩放长边、JPEG/PNG 编码、大小上限校验），防止超大截图撑爆请求体或上下文窗口。
4. 在模型能力不支持多模态或网关返回 400 图片相关错误时，返回可识别的错误类型，便于上层回退到纯 UIA 文本模式。

## Tech Stack

- 语言：Go 1.26.0（标准库 `image`、`image/png`、`image/jpeg`、`encoding/base64`、`golang.org/x/image` 仅在确实需要高质量缩放时再申请）
- 复用包：`internal/model`
- 测试框架：Go 标准库 `testing` + `net/http/httptest`

## Commands

```powershell
# 运行模型网关单元测试
go test ./internal/model/... -count=1 -v

# 静态检查
go vet ./internal/model/...

# 全量回归验证
pwsh -ExecutionPolicy Bypass -File .\scripts\test.ps1
```

## Project Structure

```text
internal/model/
  provider.go        # 扩展 Message 结构（新增 ContentPart / Parts，保持 Content 向后兼容）
  openai.go          # 请求序列化逻辑：无 Parts 时输出字符串，有 Parts 时输出数组
  image.go           # 图像缩放、格式编码（PNG/JPEG）、体积限制与 DataURL 构造
  image_test.go      # 序列化兼容、多模态编码、超大图缩放与上限测试
  openai_test.go     # 补充多模态请求/错误识别测试用例
```

## 接口边界契约（供 `cua-runtime` 调用）

```go
// ContentPartType identifies an element of a multimodal message payload.
type ContentPartType string

const (
	ContentPartText     ContentPartType = "text"
	ContentPartImageURL ContentPartType = "image_url"
)

// ImageURL mirrors the OpenAI-compatible image_url content part.
type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"` // "low", "high", "auto"
}

// ContentPart is one part of a multimodal chat message.
type ContentPart struct {
	Type     ContentPartType `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *ImageURL       `json:"image_url,omitempty"`
}

// Message 扩展字段（向后兼容）：
// - 当 len(Parts) == 0 时，MarshalJSON 输出 `"content": "<string>"`
// - 当 len(Parts) > 0 时，MarshalJSON 输出 `"content": [ContentPart, ...]`
type Message struct {
	Role       Role          `json:"role"`
	Content    string        `json:"content"`
	Parts      []ContentPart `json:"-"`
	Name       string        `json:"name,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall    `json:"tool_calls,omitempty"`
}
```

### 图像预处理与预算默认值

```go
type ImageBudget struct {
	MaxDimension int // 长边最大像素，默认 1280
	MaxBytes     int // 编码后最大字节数，默认 512 KiB（524288）
	JPEGQuality  int // 默认 80
	Format       string // "jpeg" 或 "png"，默认 "jpeg"
}
```

- `EncodeImageForModel(imgBytes []byte, budget ImageBudget) (EncodedImage, error)`：
  - 返回 `DataURL`、`MIMEType`、`OrigWidth`/`OrigHeight`、`ScaledWidth`/`ScaledHeight`、`ByteSize`、`ScaleX`/`ScaleY`（**供后续坐标映射精确换算**）。
  - 超出 `MaxBytes` 时自动阶梯降质量或二次缩小，仍超限则返回明确错误。
- `ErrVisionUnsupported`：识别常见的模型不支持图片错误（例如 HTTP 400 + `image_url`/`vision`/`multimodal` 关键词），允许上层自动降级为纯 UIA 文本观察。

## Code Style

遵循 `internal/model/provider.go` 现有风格：
- 无副作用、不做持久化。
- 关键结构提供清晰的 GoDoc 注释。
- 任何文本截断保持 UTF-8 边界安全。

```go
func (m Message) MarshalJSON() ([]byte, error) {
	type wireMessage struct {
		Role       Role       `json:"role"`
		Content    any        `json:"content"`
		Name       string     `json:"name,omitempty"`
		ToolCallID string     `json:"tool_call_id,omitempty"`
		ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	}
	content := any(m.Content)
	if len(m.Parts) > 0 {
		content = m.Parts
	}
	return json.Marshal(wireMessage{
		Role:       m.Role,
		Content:    content,
		Name:       m.Name,
		ToolCallID: m.ToolCallID,
		ToolCalls:  m.ToolCalls,
	})
}
```

## Testing Strategy

- 单元测试：`internal/model/image_test.go`、`internal/model/openai_test.go`
- 必测场景：
  1. 纯文本 `Message` 序列化与反序列化与改造前字节级一致（`Parts` 为空时输出 string）。
  2. 带 `Parts` 的 `Message` 正确序列化为 `[{"type":"text",...},{"type":"image_url",...}]`。
  3. `httptest` 验证 `OpenAIClient.Chat` / `Stream` 发送多模态请求体正确。
  4. 大分辨率 PNG/JPEG 截图按 `MaxDimension` 缩放，返回正确的 `ScaleX`/`ScaleY` 与不超过 `MaxBytes` 的 `DataURL`。
  5. 模型不支持图片时返回 `ErrVisionUnsupported` 包装错误（可通过 `errors.Is` 判断）。

## Boundaries

- **Always**：
  - 保持所有现有 `internal/model` 公开 API 和纯文本调用完全兼容。
  - 返回原图与缩放图的精确尺寸比例，避免上层坐标点击偏移。
- **Ask first**：
  - 在 `go.mod` 中新增第三方图像处理依赖（如 `golang.org/x/image`）；默认优先使用 Go 标准库实现缩放与编码。
  - 修改 `modelconfig` 数据库表结构以存储模型 vision 标记（留待 `cua-runtime` 阶段评估）。
- **Never**：
  - 在 `internal/model` 中将截图写入磁盘或打印 base64 图片内容到日志。
  - 改变现有 API Key 的内存传递与 Header 注入逻辑。

## Success Criteria

- [ ] `go test ./internal/model/... -count=1` 全部通过，现有测试零修改通过。
- [ ] 纯文本与多模态序列化、图像预算压缩与尺寸比例返回、vision 不支持错误识别均有单元测试覆盖。
- [ ] 不新增任何 `go.mod` 依赖。

## Open Questions

1. **缩放算法**：是否接受一期使用纯标准库双线性/最近邻缩放（零新增依赖），后续如小字号 OCR 识别不理想再评估引入 `golang.org/x/image/draw`？
   - *默认倾向*：先用纯标准库双线性插值，零依赖且对 UI 截图足够清晰。
2. **默认图片格式**：截图给模型时默认用 JPEG（体积小、省 token）还是 PNG（文字锐利）？
   - *默认倾向*：默认 JPEG 质量 80（长边 1280、上限 512 KiB），同时支持调用方按需指定 PNG。
