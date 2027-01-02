//go:build windows

package backend

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"time"
	"unsafe"
)

var (
	procCreateCompatibleDC     = modGDI32.NewProc("CreateCompatibleDC")
	procDeleteDC               = modGDI32.NewProc("DeleteDC")
	procCreateCompatibleBitmap = modGDI32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = modGDI32.NewProc("SelectObject")
	procDeleteObject           = modGDI32.NewProc("DeleteObject")
	procBitBlt                 = modGDI32.NewProc("BitBlt")
	procGetDIBits              = modGDI32.NewProc("GetDIBits")
)

const (
	pwRenderFullContent = 0x00000002
	srcCopy             = 0x00CC0020
	biRGB               = 0
	dibRGBColors        = 0

	maxCaptureEdge   = 8192
	maxCapturePixels = 33_554_432 // 32M pixels (~128 MiB RGBA)
)

func validateCaptureBounds(width, height int) error {
	if width <= 0 || height <= 0 {
		return fmt.Errorf("截图尺寸无效: %dx%d", width, height)
	}
	if width > maxCaptureEdge || height > maxCaptureEdge || int64(width)*int64(height) > maxCapturePixels {
		return fmt.Errorf("截图尺寸超出安全上限（最大 %dx%d / 32M 像素）: %dx%d", maxCaptureEdge, maxCaptureEdge, width, height)
	}
	return nil
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

func captureWindowNative(hwnd uint64, info WindowInfo) (*CaptureResult, error) {
	bounds := info.Bounds
	if err := validateCaptureBounds(bounds.Width, bounds.Height); err != nil {
		return nil, err
	}
	img, err := printWindowToImage(uintptr(hwnd), bounds.Width, bounds.Height)
	if err != nil {
		// Fall back to BitBlt from screen DC.
		img, err = bitBltToImage(bounds)
		if err != nil {
			return nil, fmt.Errorf("窗口截图失败: %w", err)
		}
	}
	return encodePNGResult(img, string(CaptureWindow), info, bounds)
}

func captureRectNative(bounds Rect, scope string, info WindowInfo) (*CaptureResult, error) {
	if err := validateCaptureBounds(bounds.Width, bounds.Height); err != nil {
		return nil, err
	}
	img, err := bitBltToImage(bounds)
	if err != nil {
		return nil, fmt.Errorf("区域截图失败: %w", err)
	}
	return encodePNGResult(img, scope, info, bounds)
}

func printWindowToImage(hwnd uintptr, width, height int) (*image.RGBA, error) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC 失败")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC 失败")
	}
	defer procDeleteDC.Call(memDC)

	hBitmap, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(width), uintptr(height))
	if hBitmap == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap 失败")
	}
	defer procDeleteObject.Call(hBitmap)

	oldObj, _, _ := procSelectObject.Call(memDC, hBitmap)
	defer procSelectObject.Call(memDC, oldObj)

	ret, _, _ := procPrintWindow.Call(hwnd, memDC, pwRenderFullContent)
	if ret == 0 {
		return nil, fmt.Errorf("PrintWindow 返回失败")
	}
	return bitmapToRGBA(memDC, hBitmap, width, height)
}

func bitBltToImage(bounds Rect) (*image.RGBA, error) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC 失败")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC 失败")
	}
	defer procDeleteDC.Call(memDC)

	hBitmap, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(bounds.Width), uintptr(bounds.Height))
	if hBitmap == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap 失败")
	}
	defer procDeleteObject.Call(hBitmap)

	oldObj, _, _ := procSelectObject.Call(memDC, hBitmap)
	defer procSelectObject.Call(memDC, oldObj)

	ret, _, _ := procBitBlt.Call(
		memDC, 0, 0, uintptr(bounds.Width), uintptr(bounds.Height),
		screenDC, uintptr(int32(bounds.X)), uintptr(int32(bounds.Y)),
		srcCopy,
	)
	if ret == 0 {
		return nil, fmt.Errorf("BitBlt 返回失败")
	}
	return bitmapToRGBA(memDC, hBitmap, bounds.Width, bounds.Height)
}

func bitmapToRGBA(memDC, hBitmap uintptr, width, height int) (*image.RGBA, error) {
	if err := validateCaptureBounds(width, height); err != nil {
		return nil, err
	}
	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(width)
	// Negative height produces a top-down DIB.
	bi.BmiHeader.BiHeight = -int32(height)
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB

	pixels := make([]byte, width*height*4)
	lines, _, _ := procGetDIBits.Call(
		memDC, hBitmap, 0, uintptr(height),
		uintptr(unsafe.Pointer(&pixels[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
	)
	if lines == 0 {
		return nil, fmt.Errorf("GetDIBits 失败")
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	// Convert BGRA to RGBA with opaque alpha.
	for i := 0; i < len(pixels); i += 4 {
		img.Pix[i+0] = pixels[i+2]
		img.Pix[i+1] = pixels[i+1]
		img.Pix[i+2] = pixels[i+0]
		img.Pix[i+3] = 255
	}
	return img, nil
}

func encodePNGResult(img *image.RGBA, scope string, info WindowInfo, bounds Rect) (*CaptureResult, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("PNG 编码失败: %w", err)
	}
	return &CaptureResult{
		PNG:        buf.Bytes(),
		Width:      bounds.Width,
		Height:     bounds.Height,
		Scope:      scope,
		Window:     info,
		Bounds:     bounds,
		CapturedAt: time.Now().UTC(),
	}, nil
}
