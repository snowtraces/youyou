package model

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
)

const (
	// DefaultImageMaxDimension caps the longest edge of encoded screenshots.
	DefaultImageMaxDimension = 1280
	// DefaultImageMaxBytes caps encoded image payload bytes (512 KiB).
	DefaultImageMaxBytes = 512 << 10
	// DefaultImageJPEGQuality is the initial JPEG quality used for screenshots.
	DefaultImageJPEGQuality = 80
)

// ImageBudget bounds screenshot size and format sent to multimodal models.
type ImageBudget struct {
	MaxDimension int
	MaxBytes     int
	JPEGQuality  int
	Format       string // "jpeg" (default) or "png"
}

// DefaultImageBudget returns the recommended screenshot encoding budget.
func DefaultImageBudget() ImageBudget {
	return ImageBudget{
		MaxDimension: DefaultImageMaxDimension,
		MaxBytes:     DefaultImageMaxBytes,
		JPEGQuality:  DefaultImageJPEGQuality,
		Format:       "jpeg",
	}
}

func (b ImageBudget) normalized() ImageBudget {
	if b.MaxDimension <= 0 {
		b.MaxDimension = DefaultImageMaxDimension
	}
	if b.MaxBytes <= 0 {
		b.MaxBytes = DefaultImageMaxBytes
	}
	if b.JPEGQuality <= 0 || b.JPEGQuality > 100 {
		b.JPEGQuality = DefaultImageJPEGQuality
	}
	b.Format = strings.ToLower(strings.TrimSpace(b.Format))
	if b.Format == "jpg" {
		b.Format = "jpeg"
	}
	if b.Format != "png" {
		b.Format = "jpeg"
	}
	return b
}

// EncodedImage carries a budget-compliant image DataURL and the exact scaling
// ratios needed to map coordinates back to the original screenshot pixels.
type EncodedImage struct {
	DataURL      string  `json:"data_url"`
	MIMEType     string  `json:"mime_type"`
	OrigWidth    int     `json:"orig_width"`
	OrigHeight   int     `json:"orig_height"`
	ScaledWidth  int     `json:"scaled_width"`
	ScaledHeight int     `json:"scaled_height"`
	ScaleX       float64 `json:"scale_x"`
	ScaleY       float64 `json:"scale_y"`
	ByteSize     int     `json:"byte_size"`
}

// EncodeImageForModel decodes raw PNG/JPEG bytes, resizes the image to fit
// budget, encodes it as JPEG or PNG, and returns a base64 DataURL along with
// exact scale factors. No data is persisted or logged.
func EncodeImageForModel(raw []byte, budget ImageBudget) (EncodedImage, error) {
	if len(raw) == 0 {
		return EncodedImage{}, errors.New("model: image bytes are empty")
	}
	cfg := budget.normalized()
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return EncodedImage{}, fmt.Errorf("model: decode image: %w", err)
	}
	bounds := src.Bounds()
	origW, origH := bounds.Dx(), bounds.Dy()
	if origW <= 0 || origH <= 0 {
		return EncodedImage{}, errors.New("model: image has zero dimensions")
	}

	dstW, dstH := fitWithin(origW, origH, cfg.MaxDimension)
	current := src
	if dstW != origW || dstH != origH {
		current = resizeBilinear(src, dstW, dstH)
	}

	quality := cfg.JPEGQuality
	for attempt := 0; attempt < 6; attempt++ {
		encoded, mimeType, encErr := encodeImage(current, cfg.Format, quality)
		if encErr != nil {
			return EncodedImage{}, encErr
		}
		if len(encoded) <= cfg.MaxBytes {
			curBounds := current.Bounds()
			scaledW, scaledH := curBounds.Dx(), curBounds.Dy()
			return EncodedImage{
				DataURL:      "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(encoded),
				MIMEType:     mimeType,
				OrigWidth:    origW,
				OrigHeight:   origH,
				ScaledWidth:  scaledW,
				ScaledHeight: scaledH,
				ScaleX:       float64(origW) / float64(scaledW),
				ScaleY:       float64(origH) / float64(scaledH),
				ByteSize:     len(encoded),
			}, nil
		}

		// Step down JPEG quality first; shrink dimensions if still over budget.
		if cfg.Format == "jpeg" && quality > 45 {
			quality -= 15
			if quality < 40 {
				quality = 40
			}
			continue
		}
		nextW := int(math.Max(1, math.Round(float64(current.Bounds().Dx())*0.8)))
		nextH := int(math.Max(1, math.Round(float64(current.Bounds().Dy())*0.8)))
		if nextW == current.Bounds().Dx() && nextH == current.Bounds().Dy() {
			break
		}
		current = resizeBilinear(src, nextW, nextH)
	}
	return EncodedImage{}, fmt.Errorf("model: encoded image exceeds budget of %d bytes", cfg.MaxBytes)
}

func encodeImage(img image.Image, format string, quality int) ([]byte, string, error) {
	var buf bytes.Buffer
	if format == "png" {
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", fmt.Errorf("model: encode png: %w", err)
		}
		return buf.Bytes(), "image/png", nil
	}
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, "", fmt.Errorf("model: encode jpeg: %w", err)
	}
	return buf.Bytes(), "image/jpeg", nil
}

func fitWithin(w, h, maxDim int) (int, int) {
	if w <= maxDim && h <= maxDim {
		return w, h
	}
	if w >= h {
		nh := int(math.Max(1, math.Round(float64(h)*float64(maxDim)/float64(w))))
		return maxDim, nh
	}
	nw := int(math.Max(1, math.Round(float64(w)*float64(maxDim)/float64(h))))
	return nw, maxDim
}

// resizeBilinear performs pure-stdlib bilinear interpolation into an RGBA image.
func resizeBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		wy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			wx := sx - float64(x0)

			c00 := color.RGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y0)).(color.RGBA)
			c10 := color.RGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y0)).(color.RGBA)
			c01 := color.RGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y1)).(color.RGBA)
			c11 := color.RGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y1)).(color.RGBA)

			lerp := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-wx) + float64(b)*wx
				bot := float64(c)*(1-wx) + float64(d)*wx
				v := math.Round(top*(1-wy) + bot*wy)
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v)
			}

			dst.SetRGBA(x, y, color.RGBA{
				R: lerp(c00.R, c10.R, c01.R, c11.R),
				G: lerp(c00.G, c10.G, c01.G, c11.G),
				B: lerp(c00.B, c10.B, c01.B, c11.B),
				A: lerp(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

func hasImageParts(messages []Message) bool {
	for _, msg := range messages {
		for _, part := range msg.Parts {
			if part.Type == ContentPartImageURL && part.ImageURL != nil {
				return true
			}
		}
	}
	return false
}

func isVisionUnsupportedError(apiErr *APIError) bool {
	if apiErr == nil {
		return false
	}
	if apiErr.StatusCode != 400 && apiErr.StatusCode != 422 {
		return false
	}
	text := strings.ToLower(apiErr.Message + " " + apiErr.Body)
	keywords := []string{
		"image_url",
		"vision",
		"multimodal",
		"image input",
		"does not support image",
		"expected a string",
	}
	for _, kw := range keywords {
		if strings.Contains(text, kw) {
			return true
		}
	}
	return false
}
