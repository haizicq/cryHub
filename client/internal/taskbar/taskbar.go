// Package taskbar 管理桌面任务栏的原生注意态（新消息黄色高亮/叠加黄点）。
//
// 设计约束（design/notify-unread-contract §3.2）：
//   - Windows：FlashWindowEx(FLASHW_TRAY|FLASHW_TIMERNOFG) 让任务栏按钮进入系统注意态，
//     配合 ITaskbarList3::SetOverlayIcon 叠加黄色圆点与 SetProgressState(TBPF_PAUSED)
//     黄色高亮；HWND 懒查找并缓存，失败时 no-op（仅告警一次）。
//   - 非 Windows：安全降级为 no-op，不 panic、不报错。
//   - 不暴露消息内容：unread 只用于是否继续保持注意态，不向系统传递任何正文/发送者信息。
//   - 不阻塞消息链路：SetAttention 只更新期望状态并非阻塞唤醒单个后台 worker，
//     系统调用全部在 worker 内串行执行（Windows 下锁定线程并初始化 COM）；
//     Close 等待 worker 退出并清除高亮，避免 goroutine/句柄泄漏。
package taskbar

import (
	"log/slog"
	"runtime"
	"sync"
)

// Highlighter 是任务栏注意态控制器，可并发安全调用。
// 通过 New 创建，使用方在退出时调用 Close 释放后台 worker 与系统资源。
type Highlighter struct {
	mu     sync.Mutex
	handle func() uintptr
	active bool
	unread int
	closed bool

	wake    chan struct{}
	done    chan struct{}
	stopped chan struct{}
}

// New 创建控制器并启动后台 worker。handle 用于懒获取主窗口原生句柄（可为 nil）；
// 返回 0 时 Windows 实现会尝试按当前进程 PID 查找可见顶层窗口。
func New(handle func() uintptr) *Highlighter {
	h := &Highlighter{
		handle:  handle,
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go h.run()
	return h
}

// SetAttention 请求设置或清除任务栏注意态。非阻塞、线程安全、幂等。
// active=false 时忽略 unread；unread<0 归零。
func (h *Highlighter) SetAttention(active bool, unread int) {
	if h == nil {
		return
	}
	if unread < 0 {
		unread = 0
	}
	if !active {
		unread = 0
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if h.active == active && h.unread == unread {
		h.mu.Unlock()
		return
	}
	h.active = active
	h.unread = unread
	h.mu.Unlock()
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// Clear 清除任务栏注意态（等价 SetAttention(false, 0)）。
func (h *Highlighter) Clear() { h.SetAttention(false, 0) }

// Close 停止后台 worker 并确保清除高亮；可重复调用。
func (h *Highlighter) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.active = false
	h.unread = 0
	close(h.done)
	h.mu.Unlock()
	<-h.stopped
}

func (h *Highlighter) run() {
	defer close(h.stopped)
	// Windows COM（ITaskbarList3）与窗口/图标操作固定在同一个 OS 线程上。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	p := newPlatform()
	defer p.close()

	var hwnd uintptr
	var appliedActive bool
	var appliedUnread int
	var warned bool

	resolve := func() uintptr {
		if hwnd != 0 {
			return hwnd
		}
		if h.handle != nil {
			hwnd = h.handle()
		}
		if hwnd == 0 {
			hwnd = findWindowByPID()
		}
		if hwnd == 0 && !warned {
			warned = true
			slog.Default().Warn("taskbar window handle unavailable; attention highlight disabled")
		}
		return hwnd
	}

	apply := func(active bool, unread int) {
		if active {
			if hwnd == 0 {
				hwnd = resolve()
			}
			if hwnd == 0 {
				return
			}
			if appliedActive && appliedUnread == unread {
				return
			}
			p.apply(hwnd, true, unread)
			appliedActive = true
			appliedUnread = unread
			return
		}
		if !appliedActive {
			return
		}
		if hwnd != 0 {
			p.apply(hwnd, false, 0)
		}
		appliedActive = false
		appliedUnread = 0
	}

	for {
		select {
		case <-h.done:
			apply(false, 0)
			return
		case <-h.wake:
			for {
				h.mu.Lock()
				active, unread, closed := h.active, h.unread, h.closed
				h.mu.Unlock()
				if closed {
					apply(false, 0)
					return
				}
				apply(active, unread)
				h.mu.Lock()
				same := h.active == active && h.unread == unread && !h.closed
				h.mu.Unlock()
				if same {
					break
				}
			}
		}
	}
}
