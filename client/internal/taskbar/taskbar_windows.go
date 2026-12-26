//go:build windows

package taskbar

import (
	"os"
	"sync"
	"syscall"
	"unsafe"
)

// Windows 任务栏注意态实现：
//  1. FlashWindowEx(hwnd, FLASHW_TRAY|FLASHW_TIMERNOFG) 让任务栏按钮闪烁高亮，
//     直到窗口到前台或显式 FLASHW_STOP；不依赖 Wails v3.0.0 空实现的 App.SetIcon。
//  2. ITaskbarList3::SetOverlayIcon 叠加黄色圆点（#F5C542），
//     ITaskbarList3::SetProgressState(TBPF_PAUSED) 让任务栏按钮呈黄色高亮。
//  3. 所有 COM/GDI 资源在 platform.close 中释放，图标复用以避免反复创建句柄。

const (
	flashwStop      = 0x00000000
	flashwTray      = 0x00000002
	flashwTimerNoFG = 0x0000000C

	tbpfNoProgress = 0x0
	tbpfPaused     = 0x2

	gwOwner = 4

	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1

	iconSize   = 32
	iconColorR = 0xF5
	iconColorG = 0xC5
	iconColorB = 0x42
)

var (
	user32 = syscall.NewLazyDLL("user32.dll")
	ole32  = syscall.NewLazyDLL("ole32.dll")
	gdi32  = syscall.NewLazyDLL("gdi32.dll")

	procFlashWindowEx          = user32.NewProc("FlashWindowEx")
	procEnumWindows            = user32.NewProc("EnumWindows")
	procGetWindowThreadProcess = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible        = user32.NewProc("IsWindowVisible")
	procGetWindow              = user32.NewProc("GetWindow")
	procCreateIconIndirect     = user32.NewProc("CreateIconIndirect")
	procDestroyIcon            = user32.NewProc("DestroyIcon")

	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	procCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	procCreateBitmap     = gdi32.NewProc("CreateBitmap")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procCreateCompatDC   = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC         = gdi32.NewProc("DeleteDC")
	procGdiFlush         = gdi32.NewProc("GdiFlush")
)

type flashWindowInfo struct {
	cbSize    uint32
	hwnd      uintptr
	dwFlags   uint32
	uCount    uint32
	dwTimeout uint32
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type bitmapInfo struct {
	bmiHeader bitmapInfoHeader
	bmiColors [1]uint32
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidTaskbarList = guid{
		Data1: 0x56FDF344,
		Data2: 0xFD6D,
		Data3: 0x11d0,
		Data4: [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90},
	}
	// IID_ITaskbarList3 = {ea1afb91-9e28-4b86-90e9-9e9f8a5eefaf}
	iidTaskbarList3 = guid{
		Data1: 0xEA1AFB91,
		Data2: 0x9E28,
		Data3: 0x4B86,
		Data4: [8]byte{0x90, 0xE9, 0x9E, 0x9F, 0x8A, 0x5E, 0xEF, 0xAF},
	}
)

type platform struct {
	comInited   bool
	taskbar     unsafe.Pointer // ITaskbarList3*
	comTried    bool
	overlayIcon uintptr // HICON，复用到 close
}

func newPlatform() *platform {
	p := &platform{}
	// 锁定线程上初始化单线程套间，保证 ITaskbarList3 调用线程一致。
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if hr == 0 || hr == 1 { // S_OK / S_FALSE
		p.comInited = true
	}
	return p
}

// comMethod 读取 COM 接口虚表第 index 项函数地址。obj 是接口指针（首字为虚表指针）。
func comMethod(obj unsafe.Pointer, index uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	return *(*uintptr)(unsafe.Add(vtbl, index*unsafe.Sizeof(uintptr(0))))
}

func releaseCOM(obj unsafe.Pointer) {
	if obj == nil {
		return
	}
	_, _, _ = syscall.SyscallN(comMethod(obj, 2), uintptr(obj)) // IUnknown::Release
}

func (p *platform) ensureTaskbar() unsafe.Pointer {
	if p.taskbar != nil {
		return p.taskbar
	}
	if p.comTried {
		return nil
	}
	p.comTried = true
	var obj unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidTaskbarList)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidTaskbarList3)),
		uintptr(unsafe.Pointer(&obj)),
	)
	if hr != 0 || obj == nil {
		return nil
	}
	// ITaskbarList::HrInit 是 vtable[3]。
	hr, _, _ = syscall.SyscallN(comMethod(obj, 3), uintptr(obj))
	if hr != 0 {
		releaseCOM(obj)
		return nil
	}
	p.taskbar = obj
	return obj
}

func (p *platform) apply(hwnd uintptr, active bool, unread int) {
	if hwnd == 0 {
		return
	}
	var fwi flashWindowInfo
	fwi.cbSize = uint32(unsafe.Sizeof(fwi))
	fwi.hwnd = hwnd
	if active {
		fwi.dwFlags = flashwTray | flashwTimerNoFG
	} else {
		fwi.dwFlags = flashwStop
	}
	_, _, _ = procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fwi)))

	tb := p.ensureTaskbar()
	if tb == nil {
		return // COM 不可用时至少保留 FlashWindowEx 高亮
	}
	if !active {
		_, _, _ = syscall.SyscallN(comMethod(tb, 10), uintptr(tb), hwnd, tbpfNoProgress) // SetProgressState
		_, _, _ = syscall.SyscallN(comMethod(tb, 18), uintptr(tb), hwnd, 0, 0)           // SetOverlayIcon(NULL)
		return
	}
	_, _, _ = syscall.SyscallN(comMethod(tb, 10), uintptr(tb), hwnd, tbpfPaused) // SetProgressState(TBPF_PAUSED)
	if p.overlayIcon == 0 {
		p.overlayIcon = createYellowDotIcon()
	}
	if p.overlayIcon != 0 {
		desc, err := syscall.UTF16PtrFromString("有未读消息")
		var descPtr uintptr
		if err == nil {
			descPtr = uintptr(unsafe.Pointer(desc))
		}
		_, _, _ = syscall.SyscallN(comMethod(tb, 18), uintptr(tb), hwnd, p.overlayIcon, descPtr)
	}
	_ = unread // 只表达"有未读"，不向系统传正文/数量细节以外信息；描述固定
}

func (p *platform) close() {
	if p.overlayIcon != 0 {
		_, _, _ = procDestroyIcon.Call(p.overlayIcon)
		p.overlayIcon = 0
	}
	if p.taskbar != nil {
		releaseCOM(p.taskbar)
		p.taskbar = nil
	}
	if p.comInited {
		procCoUninitialize.Call()
		p.comInited = false
	}
}

// yellowDotPixels 生成 32bpp BGRA（bottom-up）的黄色圆点像素数据。
func yellowDotPixels(size int) []byte {
	pixels := make([]byte, size*size*4)
	cx := float64(size-1) / 2
	cy := float64(size-1) / 2
	r := float64(size) * 0.4 // 32px -> 12.8px，适配任务栏小图标
	r2 := r * r
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - cx
			dy := float64(y) - cy
			if dx*dx+dy*dy > r2 {
				continue
			}
			off := (y*size + x) * 4
			pixels[off] = iconColorB
			pixels[off+1] = iconColorG
			pixels[off+2] = iconColorR
			pixels[off+3] = 0xFF
		}
	}
	return pixels
}

// yellowDotMask 生成 1bpp AND 掩码（bottom-up，每行按 16 位对齐）：
// 圆点外为 1（透明），圆点内为 0（保留颜色）。
func yellowDotMask(size int) []byte {
	rowBytes := ((size + 15) / 16) * 2
	mask := make([]byte, rowBytes*size)
	for i := range mask {
		mask[i] = 0xFF
	}
	cx := float64(size-1) / 2
	cy := float64(size-1) / 2
	r := float64(size) * 0.4
	r2 := r * r
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx := float64(x) - cx
			dy := float64(y) - cy
			if dx*dx+dy*dy > r2 {
				continue
			}
			row := y * rowBytes
			mask[row+x/8] &^= 1 << uint(7-(x%8))
		}
	}
	return mask
}

func createYellowDotIcon() uintptr {
	if iconSize <= 0 {
		return 0
	}
	hdc, _, _ := procCreateCompatDC.Call(0)
	if hdc == 0 {
		return 0
	}
	defer procDeleteDC.Call(hdc)

	var bmi bitmapInfo
	bmi.bmiHeader.biSize = uint32(unsafe.Sizeof(bmi.bmiHeader))
	bmi.bmiHeader.biWidth = iconSize
	bmi.bmiHeader.biHeight = iconSize // 正数 = bottom-up
	bmi.bmiHeader.biPlanes = 1
	bmi.bmiHeader.biBitCount = 32
	bmi.bmiHeader.biCompression = 0 // BI_RGB

	var bits unsafe.Pointer
	hbmColor, _, _ := procCreateDIBSection.Call(
		hdc,
		uintptr(unsafe.Pointer(&bmi)),
		0, // DIB_RGB_COLORS
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hbmColor == 0 || bits == nil {
		if hbmColor != 0 {
			_, _, _ = procDeleteObject.Call(hbmColor)
		}
		return 0
	}
	pixels := yellowDotPixels(iconSize)
	copy(unsafe.Slice((*byte)(bits), len(pixels)), pixels)
	_, _, _ = procGdiFlush.Call()

	mask := yellowDotMask(iconSize)
	hbmMask, _, _ := procCreateBitmap.Call(
		uintptr(iconSize),
		uintptr(iconSize),
		1,
		1,
		uintptr(unsafe.Pointer(&mask[0])),
	)
	if hbmMask == 0 {
		_, _, _ = procDeleteObject.Call(hbmColor)
		return 0
	}
	defer func() {
		_, _, _ = procDeleteObject.Call(hbmColor)
		_, _, _ = procDeleteObject.Call(hbmMask)
	}()

	ii := iconInfo{fIcon: 1, hbmMask: hbmMask, hbmColor: hbmColor}
	hicon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return hicon
}

var (
	enumMu  sync.Mutex
	enumPID uint32
	enumRes uintptr

	enumProc = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var pid uint32
		_, _, _ = procGetWindowThreadProcess.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != enumPID {
			return 1 // 继续枚举
		}
		visible, _, _ := procIsWindowVisible.Call(hwnd)
		if visible == 0 {
			return 1
		}
		owner, _, _ := procGetWindow.Call(hwnd, gwOwner)
		if owner != 0 {
			return 1
		}
		enumRes = hwnd
		return 0 // 找到后停止
	})
)

// findWindowByPID 兜底：按当前进程 PID 查找可见顶层且无 owner 的窗口。
// 不按窗口标题查找（前端会用未读数修改 document.title）。
func findWindowByPID() uintptr {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumPID = uint32(os.Getpid())
	enumRes = 0
	_, _, _ = procEnumWindows.Call(enumProc, 0)
	return enumRes
}
