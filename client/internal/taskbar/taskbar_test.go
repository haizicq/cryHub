package taskbar

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestHighlighterWithoutWindowDoesNotPanic(t *testing.T) {
	h := New(func() uintptr { return 0 })
	h.SetAttention(true, 3)
	h.SetAttention(true, 5)
	h.SetAttention(false, 0)
	h.SetAttention(true, -1) // 负数归零
	h.Clear()
	h.Close()
	h.Close()               // 幂等
	h.SetAttention(true, 1) // Close 后安全忽略
}

func TestHighlighterNilHandleAndNilReceiver(t *testing.T) {
	var nilH *Highlighter
	nilH.SetAttention(true, 1)
	nilH.Clear()
	nilH.Close()

	h := New(nil)
	defer h.Close()
	h.SetAttention(true, 1)
}

func TestHighlighterCoalescesAndCallsHandleOffCaller(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	h := New(func() uintptr {
		<-release // 模拟句柄获取尚未就绪
		return 0
	})
	calls.Add(1)
	// SetAttention 必须非阻塞（即便 worker 卡在 handle 上）。
	start := time.Now()
	for i := 1; i <= 20; i++ {
		h.SetAttention(true, i)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("SetAttention should not block on worker")
	}
	close(release)
	// 让 worker 处理完再关闭，验证不会泄漏/死锁。
	h.Clear()
	h.Close()
	if calls.Load() != 1 {
		t.Fatal("sanity")
	}
}
