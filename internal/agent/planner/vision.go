package planner

import (
	"encoding/json"
	"fmt"

	"github.com/snowtraces/youyou/internal/model"
	"github.com/snowtraces/youyou/internal/tool"
	"github.com/snowtraces/youyou/pkg/types"
)

// SetScreenshotLoader wires an optional in-memory screenshot lookup (typically
// cuatools.ScreenshotStore.Get) so Continue can inject the latest captured
// desktop screenshot into multimodal model requests.
func (p *Planner) SetScreenshotLoader(fn func(id string) ([]byte, int, int, bool)) {
	p.screenshotLoader = fn
}

func (p *Planner) buildContinueUserMessage(userText string, steps []types.TaskStep) (model.Message, bool) {
	shotID := latestScreenshotID(steps)
	if shotID == "" || p.screenshotLoader == nil {
		return model.Message{Role: model.RoleUser, Content: userText}, false
	}
	rawPNG, origW, origH, ok := p.screenshotLoader(shotID)
	if !ok || len(rawPNG) == 0 {
		return model.Message{Role: model.RoleUser, Content: userText}, false
	}
	encoded, err := model.EncodeImageForModel(rawPNG, model.DefaultImageBudget())
	if err != nil {
		return model.Message{Role: model.RoleUser, Content: userText}, false
	}
	note := fmt.Sprintf("\n\n附带最新桌面截图（句柄 %s，原始尺寸 %dx%d，缩放尺寸 %dx%d，坐标缩放比例 X=%.3f Y=%.3f）。若图像与 UIA 树不一致，以实际界面为准。",
		shotID, origW, origH, encoded.ScaledWidth, encoded.ScaledHeight, encoded.ScaleX, encoded.ScaleY)
	return model.Message{
		Role: model.RoleUser,
		Parts: []model.ContentPart{
			{Type: model.ContentPartText, Text: userText + note},
			{Type: model.ContentPartImageURL, ImageURL: &model.ImageURL{URL: encoded.DataURL, Detail: "auto"}},
		},
	}, true
}

func latestScreenshotID(steps []types.TaskStep) string {
	for i := len(steps) - 1; i >= 0; i-- {
		step := steps[i]
		if (step.ToolName != tool.ComputerScreenshot && step.ToolName != tool.BrowserScreenshot) || step.Status != types.StepCompleted || step.Output == nil {
			continue
		}
		var result *types.ToolResult
		switch v := step.Output.(type) {
		case *types.ToolResult:
			result = v
		case types.ToolResult:
			result = &v
		case map[string]any:
			if data, ok := v["data"].(map[string]any); ok {
				if id, ok := data["screenshot_id"].(string); ok && id != "" {
					return id
				}
			}
		default:
			raw, err := json.Marshal(step.Output)
			if err == nil {
				var decoded types.ToolResult
				if json.Unmarshal(raw, &decoded) == nil {
					result = &decoded
				}
			}
		}
		if result != nil && result.Success && result.Data != nil {
			if id, ok := result.Data["screenshot_id"].(string); ok && id != "" {
				return id
			}
		}
	}
	return ""
}
