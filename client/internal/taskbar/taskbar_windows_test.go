//go:build windows

package taskbar

import (
	"syscall"
	"testing"
	"unsafe"
)

func TestYellowDotPixelsAndMask(t *testing.T) {
	pixels := yellowDotPixels(iconSize)
	if len(pixels) != iconSize*iconSize*4 {
		t.Fatalf("pixel len = %d", len(pixels))
	}
	center := ((iconSize/2)*iconSize + iconSize/2) * 4
	if pixels[center] != iconColorB || pixels[center+1] != iconColorG ||
		pixels[center+2] != iconColorR || pixels[center+3] != 0xFF {
		t.Fatalf("center pixel = %v, want BGRA(%#x,%#x,%#x,0xff)", pixels[center:center+4], iconColorB, iconColorG, iconColorR)
	}
	if pixels[3] != 0 { // 左上角在圆外
		t.Fatalf("corner alpha = %d, want 0", pixels[3])
	}

	mask := yellowDotMask(iconSize)
	rowBytes := ((iconSize + 15) / 16) * 2
	if len(mask) != rowBytes*iconSize {
		t.Fatalf("mask len = %d, rowBytes=%d", len(mask), rowBytes)
	}
	// 左上角透明（mask bit = 1），中心不透明（mask bit = 0）。
	cornerBit := mask[0] & (1 << 7)
	if cornerBit == 0 {
		t.Fatal("corner mask bit should be transparent")
	}
	centerRow := (iconSize / 2) * rowBytes
	centerBit := mask[centerRow+iconSize/2/8] & (1 << uint(7-(iconSize/2%8)))
	if centerBit != 0 {
		t.Fatal("center mask bit should be opaque")
	}
}

func TestCreateYellowDotIcon(t *testing.T) {
	hicon := createYellowDotIcon()
	if hicon == 0 {
		t.Skip("CreateIconIndirect unavailable in this environment")
	}
	_, _, _ = procDestroyIcon.Call(hicon)
}

func TestPlatformCOMLifecycleIsGraceful(t *testing.T) {
	p := newPlatform()
	defer p.close()
	if p.ensureTaskbar() != nil {
		t.Log("ITaskbarList3 initialized")
	} else {
		t.Log("ITaskbarList3 unavailable; FlashWindowEx fallback only")
	}
	// 重复调用应复用或保持 nil，不重复创建 COM 对象。
	_ = p.ensureTaskbar()
}

func TestPlatformApplyWithRealWindow(t *testing.T) {
	p := newPlatform()
	defer p.close()
	createWindowExW := user32.NewProc("CreateWindowExW")
	destroyWindow := user32.NewProc("DestroyWindow")
	cls, err := syscall.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString("CryHub Taskbar Test")
	if err != nil {
		t.Fatal(err)
	}
	// 创建不可见顶层窗口，避免测试时在桌面闪现；仅验证 FlashWindowEx/COM 调用不崩溃。
	hwnd, _, _ := createWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(name)),
		0x00CF0000, // WS_OVERLAPPEDWINDOW（不含 WS_VISIBLE）
		100, 100, 320, 200,
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		t.Skip("CreateWindowExW unavailable in this environment")
	}
	defer destroyWindow.Call(hwnd)

	p.apply(hwnd, true, 3)
	p.apply(hwnd, false, 0)
	p.apply(hwnd, true, 1)
	p.apply(hwnd, false, 0)
}
