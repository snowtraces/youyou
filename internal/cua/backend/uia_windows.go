//go:build windows

package backend

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	procSysAllocString   = modOleAut32.NewProc("SysAllocString")
	procSysFreeString    = modOleAut32.NewProc("SysFreeString")
	procSysStringLen     = modOleAut32.NewProc("SysStringLen")
	procSafeArrayGetLBound = modOleAut32.NewProc("SafeArrayGetLBound")
	procSafeArrayGetUBound = modOleAut32.NewProc("SafeArrayGetUBound")
	procSafeArrayGetElement = modOleAut32.NewProc("SafeArrayGetElement")
	procSafeArrayDestroy   = modOleAut32.NewProc("SafeArrayDestroy")
)

const (
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1

	uiaInvokePatternID = 10000
	uiaValuePatternID  = 10002
	uiaScrollPatternID = 10004
	uiaTogglePatternID = 10015

	scrollAmountNoAmount       = 2
	scrollAmountLargeIncrement = 1
	scrollAmountLargeDecrement = 0
)

// Exact GUIDs extracted from Windows SDK 10.0.26100.0 UIAutomationClient.h.
var (
	clsidCUIAutomation            = windows.GUID{Data1: 0xff48dba4, Data2: 0x60ef, Data3: 0x4201, Data4: [8]byte{0xaa, 0x87, 0x54, 0x10, 0x3e, 0xef, 0x59, 0x4e}}
	iidIUIAutomation              = windows.GUID{Data1: 0x30cbe57d, Data2: 0xd9d0, Data3: 0x452a, Data4: [8]byte{0xab, 0x13, 0x7a, 0xc5, 0xac, 0x48, 0x25, 0xee}}
	iidIUIAutomationInvokePattern = windows.GUID{Data1: 0xfb377fbe, Data2: 0x8ea6, Data3: 0x46d5, Data4: [8]byte{0x9c, 0x73, 0x64, 0x99, 0x64, 0x2d, 0x30, 0x59}}
	iidIUIAutomationValuePattern  = windows.GUID{Data1: 0xa94cd8b1, Data2: 0x0844, Data3: 0x4cd6, Data4: [8]byte{0x9d, 0x2d, 0x64, 0x05, 0x37, 0xab, 0x39, 0xe9}}
	iidIUIAutomationTogglePattern = windows.GUID{Data1: 0x94cf8058, Data2: 0x9b8d, Data3: 0x4ab9, Data4: [8]byte{0x8b, 0xfd, 0x4c, 0xd0, 0xa3, 0x3c, 0x8c, 0x70}}
	iidIUIAutomationScrollPattern = windows.GUID{Data1: 0x88f4d42a, Data2: 0xe881, Data3: 0x459d, Data4: [8]byte{0xa7, 0x7c, 0x73, 0xbb, 0xbb, 0x7e, 0x02, 0xdc}}
)

// Exact vtable indices extracted from Windows SDK 10.0.26100.0 UIAutomationClient.h.
const (
	vtRelease = 2

	// IUIAutomation
	vtAutoElementFromHandle    = 6
	vtAutoGetControlViewWalker = 14

	// IUIAutomationTreeWalker
	vtWalkerGetFirstChild  = 4
	vtWalkerGetNextSibling = 6

	// IUIAutomationElement
	vtElemGetRuntimeID           = 4
	vtElemGetCurrentPatternAs    = 14
	vtElemGetCurrentControlType  = 21
	vtElemGetCurrentName         = 23
	vtElemGetCurrentIsEnabled    = 28
	vtElemGetCurrentAutomationID = 29
	vtElemGetCurrentClassName    = 30
	vtElemGetCurrentIsPassword   = 35
	vtElemGetCurrentIsOffscreen  = 38
	vtElemGetCurrentBoundingRect = 43

	// IUIAutomationInvokePattern
	vtInvokeInvoke = 3

	// IUIAutomationValuePattern
	vtValueSetValue        = 3
	vtValueGetCurrentValue = 4

	// IUIAutomationTogglePattern
	vtToggleToggle = 3

	// IUIAutomationScrollPattern
	vtScrollScroll = 3
)

type comObj struct {
	vtbl *[128]uintptr
}

// ptrFromAddr converts an unmanaged Win32/COM address stored in a uintptr
// without triggering static vet warnings. Only use for OS-allocated pointers.
func ptrFromAddr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	c := (*comObj)(ptrFromAddr(obj))
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, obj)
	callArgs = append(callArgs, args...)
	hr, _, _ := syscall.SyscallN(c.vtbl[idx], callArgs...)
	return hr
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, vtRelease)
	}
}

func bstrToStringAndFree(bstr uintptr) string {
	if bstr == 0 {
		return ""
	}
	defer procSysFreeString.Call(bstr)
	n, _, _ := procSysStringLen.Call(bstr)
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(ptrFromAddr(bstr)), n))
}

func allocBSTR(s string) (uintptr, error) {
	u, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return 0, err
	}
	bstr, _, _ := procSysAllocString.Call(uintptr(unsafe.Pointer(u)))
	if bstr == 0 {
		return 0, fmt.Errorf("SysAllocString 失败")
	}
	return bstr, nil
}

func succeeded(hr uintptr) bool {
	return int32(hr) >= 0
}

type uiaJob struct {
	fn   func(auto uintptr) error
	done chan error
}

// uiaWorker pins all COM UI Automation calls to a single STA OS thread.
type uiaWorker struct {
	once    sync.Once
	jobs    chan uiaJob
	initErr error
}

func newUIAWorker() *uiaWorker {
	return &uiaWorker{jobs: make(chan uiaJob, 32)}
}

func (w *uiaWorker) start() error {
	w.once.Do(func() {
		ready := make(chan error, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()

			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
			// S_OK (0) or S_FALSE (1) are both valid.
			if !succeeded(hr) {
				ready <- fmt.Errorf("CoInitializeEx 失败: 0x%x", uint32(hr))
				return
			}
			defer procCoUninitialize.Call()

			var auto uintptr
			hr, _, _ = procCoCreateInstance.Call(
				uintptr(unsafe.Pointer(&clsidCUIAutomation)),
				0,
				clsctxInprocServer,
				uintptr(unsafe.Pointer(&iidIUIAutomation)),
				uintptr(unsafe.Pointer(&auto)),
			)
			if !succeeded(hr) || auto == 0 {
				ready <- fmt.Errorf("创建 CUIAutomation COM 实例失败: 0x%x", uint32(hr))
				return
			}
			defer comRelease(auto)

			ready <- nil
			for job := range w.jobs {
				job.done <- job.fn(auto)
			}
		}()
		w.initErr = <-ready
	})
	return w.initErr
}

func (w *uiaWorker) do(ctx context.Context, fn func(auto uintptr) error) error {
	if err := w.start(); err != nil {
		return err
	}
	job := uiaJob{fn: fn, done: make(chan error, 1)}
	select {
	case w.jobs <- job:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-job.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *uiaWorker) inspectTree(ctx context.Context, hwnd uint64, opts TreeOptions) ([]UIElement, bool, error) {
	opts = opts.Normalized()
	runCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	var (
		elements  []UIElement
		truncated bool
	)
	err := w.do(runCtx, func(auto uintptr) error {
		var root uintptr
		hr := comCall(auto, vtAutoElementFromHandle, uintptr(hwnd), uintptr(unsafe.Pointer(&root)))
		if !succeeded(hr) || root == 0 {
			return fmt.Errorf("UIA ElementFromHandle 失败 (0x%x)", uint32(hr))
		}
		defer comRelease(root)

		var walker uintptr
		hr = comCall(auto, vtAutoGetControlViewWalker, uintptr(unsafe.Pointer(&walker)))
		if !succeeded(hr) || walker == 0 {
			return fmt.Errorf("UIA get_ControlViewWalker 失败 (0x%x)", uint32(hr))
		}
		defer comRelease(walker)

		deadline := time.Now().Add(opts.Timeout)
		counter := 0

		var walk func(elem uintptr, parentID string, depth int)
		walk = func(elem uintptr, parentID string, depth int) {
			if len(elements) >= opts.MaxNodes || time.Now().After(deadline) {
				truncated = true
				return
			}
			counter++
			id := fmt.Sprintf("e%d", counter)
			el := readUIElement(elem, id, parentID, depth)
			elements = append(elements, el)

			if depth >= opts.MaxDepth {
				return
			}
			var child uintptr
			hr := comCall(walker, vtWalkerGetFirstChild, elem, uintptr(unsafe.Pointer(&child)))
			for succeeded(hr) && child != 0 {
				if len(elements) >= opts.MaxNodes || time.Now().After(deadline) {
					truncated = true
					comRelease(child)
					return
				}
				walk(child, id, depth+1)
				var next uintptr
				hr = comCall(walker, vtWalkerGetNextSibling, child, uintptr(unsafe.Pointer(&next)))
				comRelease(child)
				child = next
			}
		}

		walk(root, "", 0)
		return nil
	})
	return elements, truncated, err
}

func (w *uiaWorker) performElementAction(ctx context.Context, hwnd uint64, targetRuntimeID string, action ElementActionKind, value string, deltaY int) error {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	return w.do(runCtx, func(auto uintptr) error {
		var root uintptr
		hr := comCall(auto, vtAutoElementFromHandle, uintptr(hwnd), uintptr(unsafe.Pointer(&root)))
		if !succeeded(hr) || root == 0 {
			return ErrElementStale
		}
		defer comRelease(root)

		var walker uintptr
		hr = comCall(auto, vtAutoGetControlViewWalker, uintptr(unsafe.Pointer(&walker)))
		if !succeeded(hr) || walker == 0 {
			return fmt.Errorf("UIA get_ControlViewWalker 失败 (0x%x)", uint32(hr))
		}
		defer comRelease(walker)

		elem := findElementByRuntimeID(walker, root, targetRuntimeID, 12, 1000)
		if elem == 0 {
			return ErrElementStale
		}
		defer comRelease(elem)

		switch action {
		case ElementActionInvoke:
			var pat uintptr
			hr = comCall(elem, vtElemGetCurrentPatternAs, uiaInvokePatternID, uintptr(unsafe.Pointer(&iidIUIAutomationInvokePattern)), uintptr(unsafe.Pointer(&pat)))
			if !succeeded(hr) || pat == 0 {
				return fmt.Errorf("该控件不支持 UIA Invoke 操作")
			}
			defer comRelease(pat)
			hr = comCall(pat, vtInvokeInvoke)
			if !succeeded(hr) {
				return fmt.Errorf("UIA Invoke 执行失败 (0x%x)", uint32(hr))
			}
			return nil

		case ElementActionSetValue:
			if elemIsPassword(elem) {
				return fmt.Errorf("拒绝向密码控件写入内容")
			}
			var pat uintptr
			hr = comCall(elem, vtElemGetCurrentPatternAs, uiaValuePatternID, uintptr(unsafe.Pointer(&iidIUIAutomationValuePattern)), uintptr(unsafe.Pointer(&pat)))
			if !succeeded(hr) || pat == 0 {
				return fmt.Errorf("该控件不支持 UIA ValuePattern 写入")
			}
			defer comRelease(pat)
			bstr, err := allocBSTR(value)
			if err != nil {
				return err
			}
			defer procSysFreeString.Call(bstr)
			hr = comCall(pat, vtValueSetValue, bstr)
			if !succeeded(hr) {
				return fmt.Errorf("UIA SetValue 执行失败 (0x%x)", uint32(hr))
			}
			return nil

		case ElementActionToggle:
			var pat uintptr
			hr = comCall(elem, vtElemGetCurrentPatternAs, uiaTogglePatternID, uintptr(unsafe.Pointer(&iidIUIAutomationTogglePattern)), uintptr(unsafe.Pointer(&pat)))
			if !succeeded(hr) || pat == 0 {
				return fmt.Errorf("该控件不支持 UIA Toggle 切换")
			}
			defer comRelease(pat)
			hr = comCall(pat, vtToggleToggle)
			if !succeeded(hr) {
				return fmt.Errorf("UIA Toggle 执行失败 (0x%x)", uint32(hr))
			}
			return nil

		case ElementActionScroll:
			var pat uintptr
			hr = comCall(elem, vtElemGetCurrentPatternAs, uiaScrollPatternID, uintptr(unsafe.Pointer(&iidIUIAutomationScrollPattern)), uintptr(unsafe.Pointer(&pat)))
			if !succeeded(hr) || pat == 0 {
				return fmt.Errorf("该控件不支持 UIA Scroll 滚动")
			}
			defer comRelease(pat)
			vAmt := uintptr(scrollAmountLargeIncrement)
			if deltaY > 0 {
				vAmt = uintptr(scrollAmountLargeDecrement)
			}
			hr = comCall(pat, vtScrollScroll, scrollAmountNoAmount, vAmt)
			if !succeeded(hr) {
				return fmt.Errorf("UIA Scroll 执行失败 (0x%x)", uint32(hr))
			}
			return nil

		default:
			return fmt.Errorf("不支持的 UIA 动作: %q", action)
		}
	})
}

func findElementByRuntimeID(walker, elem uintptr, want string, maxDepth, maxNodes int) uintptr {
	seen := 0
	var search func(cur uintptr, depth int) uintptr
	search = func(cur uintptr, depth int) uintptr {
		if seen >= maxNodes {
			return 0
		}
		seen++
		if elemRuntimeID(cur) == want {
			// Caller releases matched element; addref so parent traversal stays clean.
			comCall(cur, 1) // AddRef
			return cur
		}
		if depth >= maxDepth {
			return 0
		}
		var child uintptr
		hr := comCall(walker, vtWalkerGetFirstChild, cur, uintptr(unsafe.Pointer(&child)))
		for succeeded(hr) && child != 0 {
			if found := search(child, depth+1); found != 0 {
				comRelease(child)
				return found
			}
			var next uintptr
			hr = comCall(walker, vtWalkerGetNextSibling, child, uintptr(unsafe.Pointer(&next)))
			comRelease(child)
			child = next
		}
		return 0
	}
	return search(elem, 0)
}

func readUIElement(elem uintptr, id, parentID string, depth int) UIElement {
	el := UIElement{
		ElementID:    id,
		ParentID:     parentID,
		Depth:        depth,
		ControlType:  controlTypeName(elemInt32(elem, vtElemGetCurrentControlType)),
		Name:         elemString(elem, vtElemGetCurrentName),
		AutomationID: elemString(elem, vtElemGetCurrentAutomationID),
		ClassName:    elemString(elem, vtElemGetCurrentClassName),
		Bounds:       elemBounds(elem),
		Enabled:      elemBool(elem, vtElemGetCurrentIsEnabled),
		Offscreen:    elemBool(elem, vtElemGetCurrentIsOffscreen),
		IsPassword:   elemIsPassword(elem),
		RuntimeID:    elemRuntimeID(elem),
	}

	var patterns []string
	if elemHasPattern(elem, uiaInvokePatternID, &iidIUIAutomationInvokePattern) {
		patterns = append(patterns, "Invoke")
	}
	if valPat := elemGetPattern(elem, uiaValuePatternID, &iidIUIAutomationValuePattern); valPat != 0 {
		patterns = append(patterns, "Value")
		if !el.IsPassword {
			var bstr uintptr
			if succeeded(comCall(valPat, vtValueGetCurrentValue, uintptr(unsafe.Pointer(&bstr)))) {
				val := bstrToStringAndFree(bstr)
				if len([]rune(val)) > 200 {
					val = string([]rune(val)[:200]) + "…"
				}
				el.Value = val
			}
		}
		comRelease(valPat)
	}
	if elemHasPattern(elem, uiaTogglePatternID, &iidIUIAutomationTogglePattern) {
		patterns = append(patterns, "Toggle")
	}
	if elemHasPattern(elem, uiaScrollPatternID, &iidIUIAutomationScrollPattern) {
		patterns = append(patterns, "Scroll")
	}
	el.Patterns = patterns
	return el
}

func elemString(elem uintptr, vtIdx int) string {
	var bstr uintptr
	if succeeded(comCall(elem, vtIdx, uintptr(unsafe.Pointer(&bstr)))) {
		return bstrToStringAndFree(bstr)
	}
	return ""
}

func elemInt32(elem uintptr, vtIdx int) int32 {
	var v int32
	if succeeded(comCall(elem, vtIdx, uintptr(unsafe.Pointer(&v)))) {
		return v
	}
	return 0
}

func elemBool(elem uintptr, vtIdx int) bool {
	var v int32
	if succeeded(comCall(elem, vtIdx, uintptr(unsafe.Pointer(&v)))) {
		return v != 0
	}
	return false
}

func elemIsPassword(elem uintptr) bool {
	return elemBool(elem, vtElemGetCurrentIsPassword)
}

func elemBounds(elem uintptr) Rect {
	var wr winRect
	if succeeded(comCall(elem, vtElemGetCurrentBoundingRect, uintptr(unsafe.Pointer(&wr)))) {
		return Rect{
			X:      int(wr.Left),
			Y:      int(wr.Top),
			Width:  int(wr.Right - wr.Left),
			Height: int(wr.Bottom - wr.Top),
		}
	}
	return Rect{}
}

func elemGetPattern(elem uintptr, patternID uintptr, iid *windows.GUID) uintptr {
	var pat uintptr
	hr := comCall(elem, vtElemGetCurrentPatternAs, patternID, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&pat)))
	if succeeded(hr) && pat != 0 {
		return pat
	}
	return 0
}

func elemHasPattern(elem uintptr, patternID uintptr, iid *windows.GUID) bool {
	pat := elemGetPattern(elem, patternID, iid)
	if pat != 0 {
		comRelease(pat)
		return true
	}
	return false
}

func elemRuntimeID(elem uintptr) string {
	var psa uintptr
	if !succeeded(comCall(elem, vtElemGetRuntimeID, uintptr(unsafe.Pointer(&psa)))) || psa == 0 {
		return ""
	}
	defer procSafeArrayDestroy.Call(psa)
	var lb, ub int32
	procSafeArrayGetLBound.Call(psa, 1, uintptr(unsafe.Pointer(&lb)))
	procSafeArrayGetUBound.Call(psa, 1, uintptr(unsafe.Pointer(&ub)))
	if ub < lb || ub-lb > 32 {
		return ""
	}
	parts := make([]string, 0, ub-lb+1)
	for i := lb; i <= ub; i++ {
		var val int32
		idx := i
		if hr, _, _ := procSafeArrayGetElement.Call(psa, uintptr(unsafe.Pointer(&idx)), uintptr(unsafe.Pointer(&val))); succeeded(hr) {
			parts = append(parts, strconv.FormatInt(int64(val), 10))
		}
	}
	return strings.Join(parts, ".")
}

func controlTypeName(id int32) string {
	switch id {
	case 50000:
		return "Button"
	case 50001:
		return "Calendar"
	case 50002:
		return "CheckBox"
	case 50003:
		return "ComboBox"
	case 50004:
		return "Edit"
	case 50005:
		return "Hyperlink"
	case 50006:
		return "Image"
	case 50007:
		return "ListItem"
	case 50008:
		return "List"
	case 50009:
		return "Menu"
	case 50010:
		return "MenuBar"
	case 50011:
		return "MenuItem"
	case 50012:
		return "ProgressBar"
	case 50013:
		return "RadioButton"
	case 50014:
		return "ScrollBar"
	case 50015:
		return "Slider"
	case 50016:
		return "Spinner"
	case 50017:
		return "StatusBar"
	case 50018:
		return "Tab"
	case 50019:
		return "TabItem"
	case 50020:
		return "Text"
	case 50021:
		return "ToolBar"
	case 50022:
		return "ToolTip"
	case 50023:
		return "Tree"
	case 50024:
		return "TreeItem"
	case 50025:
		return "Custom"
	case 50026:
		return "Group"
	case 50027:
		return "Thumb"
	case 50028:
		return "DataGrid"
	case 50029:
		return "DataItem"
	case 50030:
		return "Document"
	case 50031:
		return "SplitButton"
	case 50032:
		return "Window"
	case 50033:
		return "Pane"
	case 50034:
		return "Header"
	case 50035:
		return "HeaderItem"
	case 50036:
		return "Table"
	case 50037:
		return "TitleBar"
	case 50038:
		return "Separator"
	default:
		return fmt.Sprintf("Control(%d)", id)
	}
}
