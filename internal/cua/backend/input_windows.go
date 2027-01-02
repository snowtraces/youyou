//go:build windows

package backend

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	wmLButtonDown   = 0x0201
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonDown   = 0x0204
	wmRButtonUp     = 0x0205
	wmMouseWheel    = 0x020A
	wmChar          = 0x0102

	mkLButton = 0x0001
	mkRButton = 0x0002

	inputMouse    = 0
	inputKeyboard = 1

	mouseEventMove        = 0x0001
	mouseEventLeftDown    = 0x0002
	mouseEventLeftUp      = 0x0004
	mouseEventRightDown   = 0x0008
	mouseEventRightUp     = 0x0010
	mouseEventWheel       = 0x0800
	mouseEventAbsolute    = 0x8000
	mouseEventVirtualDesk = 0x4000

	keyEventKeyUp   = 0x0002
	keyEventUnicode = 0x0004
)

type mouseInput struct {
	Dx          int32
	Dy          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
	_           [8]byte // pad to match MOUSEINPUT union size on amd64
}

type winInputMouse struct {
	Type uint32
	_    uint32 // alignment padding on amd64
	Mi   mouseInput
}

type winInputKey struct {
	Type uint32
	_    uint32
	Ki   keybdInput
}

func makeLParam(x, y int) uintptr {
	return uintptr(uint32(uint16(int16(x))) | (uint32(uint16(int16(y))) << 16))
}

func clickNative(hwnd uint64, relX, relY, absX, absY int, button string, background bool) (string, error) {
	btn := strings.ToLower(strings.TrimSpace(button))
	if btn == "" {
		btn = "left"
	}
	if background {
		lp := makeLParam(relX, relY)
		var ok1, ok2 uintptr
		switch btn {
		case "right":
			ok1, _, _ = procPostMessageW.Call(uintptr(hwnd), wmRButtonDown, mkRButton, lp)
			ok2, _, _ = procPostMessageW.Call(uintptr(hwnd), wmRButtonUp, 0, lp)
		case "double":
			ok1, _, _ = procPostMessageW.Call(uintptr(hwnd), wmLButtonDblClk, mkLButton, lp)
			ok2, _, _ = procPostMessageW.Call(uintptr(hwnd), wmLButtonUp, 0, lp)
		default:
			ok1, _, _ = procPostMessageW.Call(uintptr(hwnd), wmLButtonDown, mkLButton, lp)
			ok2, _, _ = procPostMessageW.Call(uintptr(hwnd), wmLButtonUp, 0, lp)
		}
		if ok1 == 0 || ok2 == 0 {
			return "", ErrBackgroundUnsupported
		}
		return "postmessage", nil
	}

	vs := virtualScreenBounds()
	if vs.Width <= 1 || vs.Height <= 1 {
		return "", fmt.Errorf("无法获取虚拟屏幕尺寸")
	}
	nx := int32(((absX - vs.X) * 65535) / (vs.Width - 1))
	ny := int32(((absY - vs.Y) * 65535) / (vs.Height - 1))

	move := winInputMouse{
		Type: inputMouse,
		Mi: mouseInput{
			Dx:      nx,
			Dy:      ny,
			DwFlags: mouseEventMove | mouseEventAbsolute | mouseEventVirtualDesk,
		},
	}
	inputs := []winInputMouse{move}
	switch btn {
	case "right":
		inputs = append(inputs,
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventRightDown}},
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventRightUp}},
		)
	case "double":
		inputs = append(inputs,
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftDown}},
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftUp}},
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftDown}},
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftUp}},
		)
	default:
		inputs = append(inputs,
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftDown}},
			winInputMouse{Type: inputMouse, Mi: mouseInput{DwFlags: mouseEventLeftUp}},
		)
	}
	sent, _, err := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if sent != uintptr(len(inputs)) {
		return "", fmt.Errorf("SendInput 鼠标点击失败: %w", err)
	}
	return "sendinput", nil
}

func typeTextNative(hwnd uint64, text string, background bool) (string, error) {
	if text == "" {
		return "none", nil
	}
	units := utf16.Encode([]rune(text))
	if background {
		for _, u := range units {
			ok, _, _ := procPostMessageW.Call(uintptr(hwnd), wmChar, uintptr(u), 1)
			if ok == 0 {
				return "", ErrBackgroundUnsupported
			}
		}
		return "postmessage", nil
	}

	inputs := make([]winInputKey, 0, len(units)*2)
	for _, u := range units {
		inputs = append(inputs,
			winInputKey{Type: inputKeyboard, Ki: keybdInput{WScan: u, DwFlags: keyEventUnicode}},
			winInputKey{Type: inputKeyboard, Ki: keybdInput{WScan: u, DwFlags: keyEventUnicode | keyEventKeyUp}},
		)
	}
	sent, _, err := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if sent != uintptr(len(inputs)) {
		return "", fmt.Errorf("SendInput 文本输入失败: %w", err)
	}
	return "sendinput", nil
}

func scrollNative(hwnd uint64, absX, absY, deltaY int, background bool) (string, error) {
	if background {
		wp := uintptr(uint32(uint16(int16(deltaY))) << 16)
		lp := makeLParam(absX, absY)
		ok, _, _ := procPostMessageW.Call(uintptr(hwnd), wmMouseWheel, wp, lp)
		if ok == 0 {
			return "", ErrBackgroundUnsupported
		}
		return "postmessage", nil
	}

	inputs := []winInputMouse{
		{Type: inputMouse, Mi: mouseInput{MouseData: uint32(int32(deltaY)), DwFlags: mouseEventWheel}},
	}
	sent, _, err := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if sent != uintptr(len(inputs)) {
		return "", fmt.Errorf("SendInput 滚轮失败: %w", err)
	}
	return "sendinput", nil
}

func keyComboNative(keys []string, background bool) (string, error) {
	if background {
		return "", ErrBackgroundUnsupported
	}
	vks := make([]uint16, 0, len(keys))
	for _, k := range keys {
		vk, ok := lookupVirtualKey(k)
		if !ok {
			return "", fmt.Errorf("不支持的按键名: %q", k)
		}
		vks = append(vks, vk)
	}
	if len(vks) == 0 {
		return "", fmt.Errorf("快捷键列表为空")
	}

	inputs := make([]winInputKey, 0, len(vks)*2)
	for _, vk := range vks {
		inputs = append(inputs, winInputKey{Type: inputKeyboard, Ki: keybdInput{WVk: vk}})
	}
	for i := len(vks) - 1; i >= 0; i-- {
		inputs = append(inputs, winInputKey{Type: inputKeyboard, Ki: keybdInput{WVk: vks[i], DwFlags: keyEventKeyUp}})
	}
	sent, _, err := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(inputs[0]))
	if sent != uintptr(len(inputs)) {
		return "", fmt.Errorf("SendInput 快捷键失败: %w", err)
	}
	time.Sleep(20 * time.Millisecond)
	return "sendinput", nil
}

func lookupVirtualKey(raw string) (uint16, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) == 1 {
		c := s[0]
		if c >= 'a' && c <= 'z' {
			return uint16(c - 'a' + 'A'), true
		}
		if c >= '0' && c <= '9' {
			return uint16(c), true
		}
	}
	switch s {
	case "ctrl", "control", "lctrl":
		return 0xA2, true
	case "rctrl":
		return 0xA3, true
	case "alt", "menu", "lalt":
		return 0xA4, true
	case "ralt":
		return 0xA5, true
	case "shift", "lshift":
		return 0xA0, true
	case "rshift":
		return 0xA1, true
	case "win", "lwin", "meta", "super":
		return 0x5B, true
	case "rwin":
		return 0x5C, true
	case "enter", "return":
		return 0x0D, true
	case "tab":
		return 0x09, true
	case "esc", "escape":
		return 0x1B, true
	case "space":
		return 0x20, true
	case "backspace":
		return 0x08, true
	case "delete", "del":
		return 0x2E, true
	case "insert", "ins":
		return 0x2D, true
	case "home":
		return 0x24, true
	case "end":
		return 0x23, true
	case "pageup", "pgup":
		return 0x21, true
	case "pagedown", "pgdn":
		return 0x22, true
	case "left":
		return 0x25, true
	case "up":
		return 0x26, true
	case "right":
		return 0x27, true
	case "down":
		return 0x28, true
	case "f1":
		return 0x70, true
	case "f2":
		return 0x71, true
	case "f3":
		return 0x72, true
	case "f4":
		return 0x73, true
	case "f5":
		return 0x74, true
	case "f6":
		return 0x75, true
	case "f7":
		return 0x76, true
	case "f8":
		return 0x77, true
	case "f9":
		return 0x78, true
	case "f10":
		return 0x79, true
	case "f11":
		return 0x7A, true
	case "f12":
		return 0x7B, true
	default:
		return 0, false
	}
}
