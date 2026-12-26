// Package notify 是“尽力而为”的原生系统通知适配层。
//
// 背景（docs/06 §13）：通知优先走宿主原生能力，无权限/平台不支持时降级为应用内 Toast。
// 当前 Wails v3.0.0 未暴露跨平台通知 API，因此：
//   - Linux：调用 notify-send（桌面环境通常自带）；
//   - macOS：调用 osascript display notification；
//   - Windows：返回 false，由 service 发 `notify:show` 事件让前端降级为应用内 Toast。
//
// 约束：只传标题/正文，不传消息内容、文件名或任何密钥；启动失败不 panic、不阻塞调用方。
package notify

import (
	"os/exec"
	"runtime"
	"strings"
)

// Supported 报告当前平台是否有可用的原生通知通道。
func Supported() bool {
	switch runtime.GOOS {
	case "linux", "darwin":
		return true
	default:
		return false
	}
}

// Send 尝试发送一条原生通知；返回 false 表示未发送（不支持/缺少命令）。
func Send(title, body string) bool {
	if !Supported() {
		return false
	}
	title = sanitize(title)
	body = sanitize(body)
	if title == "" {
		title = "归墟"
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		script := "display notification " + appleQuote(body) + " with title " + appleQuote(title)
		cmd = exec.Command("osascript", "-e", script)
	default:
		cmd = exec.Command("notify-send", "--app-name=CryHub", title, body)
	}
	if err := cmd.Start(); err != nil {
		return false
	}
	go func() { _ = cmd.Wait() }()
	return true
}

// sanitize 去掉控制字符并限制长度，避免通知通道被注入额外参数。
func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 {
			return -1
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

func appleQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
