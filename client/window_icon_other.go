//go:build !windows

package main

// startWindowIconEnforcer 仅在 Windows 上实现（Win32 WM_SETICON / SHChangeNotify）。
func startWindowIconEnforcer() {}
