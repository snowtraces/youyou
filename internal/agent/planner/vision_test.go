package planner

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/snowtraces/youyou/pkg/types"
)

func TestBuildContinueUserMessageWithScreenshotAndFallback(t *testing.T) {
	p := New(nil, nil, nil, "proj", t.TempDir())
	img := image.NewRGBA(image.Rect(0, 0, 160, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 120, G: 180, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p.SetScreenshotLoader(func(id string) ([]byte, int, int, bool) {
		if id == "shot-7" {
			return buf.Bytes(), 160, 100, true
		}
		return nil, 0, 0, false
	})

	steps := []types.TaskStep{
		{
			ToolName: "computer.screenshot",
			Status:   types.StepCompleted,
			Output: &types.ToolResult{
				Success: true,
				Data:    map[string]any{"screenshot_id": "shot-7"},
			},
		},
	}

	msg, hasImage := p.buildContinueUserMessage("请检查按钮位置", steps)
	if !hasImage {
		t.Fatal("expected multimodal image message")
	}
	if len(msg.Parts) != 2 || msg.Parts[1].ImageURL == nil {
		t.Fatalf("unexpected parts: %+v", msg.Parts)
	}

	// Missing screenshot falls back cleanly to plain text.
	p.SetScreenshotLoader(func(string) ([]byte, int, int, bool) { return nil, 0, 0, false })
	msg, hasImage = p.buildContinueUserMessage("请检查按钮位置", steps)
	if hasImage || msg.Content != "请检查按钮位置" || len(msg.Parts) != 0 {
		t.Fatalf("expected plain text fallback, got hasImage=%v msg=%+v", hasImage, msg)
	}
}
