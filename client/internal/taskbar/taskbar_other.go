//go:build !windows

package taskbar

// platform 在非 Windows 平台是安全降级桩：所有系统调用均为 no-op。
type platform struct{}

func newPlatform() *platform { return &platform{} }

func (p *platform) apply(hwnd uintptr, active bool, unread int) {}

func (p *platform) close() {}

func findWindowByPID() uintptr { return 0 }
