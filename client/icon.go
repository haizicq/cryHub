package main

import _ "embed"

// appIconPNG 用于 Wails 窗口 / 系统托盘（Wails 的 Windows HICON 转换接受 PNG）。
//
//go:embed assets/icon.png
var appIconPNG []byte

// appIconICO 用于 exe 文件资源（client/rsrc_windows_amd64.syso）与安装器；
// 保留嵌入便于运行时排查资源是否缺失。
//
//go:embed assets/icon.ico
var appIconICO []byte
