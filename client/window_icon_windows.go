//go:build windows

package main

import (
	"os"
	"syscall"
	"time"
	"unsafe"
)

// Wails v3 Windows 的 Application.setIcon 为空操作，窗口/任务栏按钮图标默认只取 exe 内嵌资源，
// 且 Windows 任务栏/快捷方式图标缓存可能保留旧图。这里在启动后用 Win32 显式给本进程所有可见窗口
// 发送 WM_SETICON(ICON_BIG/ICON_SMALL)，并通知 Shell 刷新该 exe 的图标缓存，确保任务栏显示新图标。
var (
	iconUser32   = syscall.NewLazyDLL("user32.dll")
	iconShell32  = syscall.NewLazyDLL("shell32.dll")
	iconKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procEnumWindows              = iconUser32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = iconUser32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = iconUser32.NewProc("IsWindowVisible")
	procPostMessageW             = iconUser32.NewProc("PostMessageW")
	procLoadIconW                = iconUser32.NewProc("LoadIconW")
	procGetModuleHandleW         = iconKernel32.NewProc("GetModuleHandleW")
	procSHChangeNotify           = iconShell32.NewProc("SHChangeNotify")
)

const (
	iconWMSetIcon      = 0x0080
	iconSmallSlot      = 0
	iconBigSlot        = 1
	iconResourceID     = 1 // client/assets/app.rc: 1 ICON "icon.ico"
	iconSHCNEUpdate    = 0x00002000
	iconSHCNFPathW     = 0x0005
)

var (
	iconEnforcePID   uint32
	iconEnforceBig   uintptr
	iconEnforceSmall uintptr
)

func enumIconWindows(hwnd uintptr, _ uintptr) uintptr {
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == iconEnforcePID {
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
			if iconEnforceBig != 0 {
				procPostMessageW.Call(hwnd, iconWMSetIcon, iconBigSlot, iconEnforceBig)
			}
			if iconEnforceSmall != 0 {
				procPostMessageW.Call(hwnd, iconWMSetIcon, iconSmallSlot, iconEnforceSmall)
			}
		}
	}
	return 1
}

var enumIconWindowsCB = syscall.NewCallback(enumIconWindows)

// startWindowIconEnforcer 在后台持续一小段时间，把内嵌新图标设置到本进程创建的窗口，并刷新 Shell 图标缓存。
func startWindowIconEnforcer() {
	iconEnforcePID = uint32(os.Getpid())
	if exe, err := os.Executable(); err == nil {
		if p, err2 := syscall.UTF16PtrFromString(exe); err2 == nil {
			procSHChangeNotify.Call(iconSHCNEUpdate, iconSHCNFPathW, uintptr(unsafe.Pointer(p)), 0)
		}
	}
	go func() {
		hInst, _, _ := procGetModuleHandleW.Call(0)
		for i := 0; i < 96; i++ { // 约 24 秒，覆盖窗口创建与重建
			if iconEnforceBig == 0 {
				if h, _, _ := procLoadIconW.Call(hInst, iconResourceID); h != 0 {
					iconEnforceBig = h
					iconEnforceSmall = h
				}
			}
			if iconEnforceBig != 0 {
				procEnumWindows.Call(enumIconWindowsCB, 0)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}
