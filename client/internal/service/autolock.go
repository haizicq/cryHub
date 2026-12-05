package service

import (
	"sync"
	"time"
)

// autoLocker 是空闲自动锁定计时器（docs/00 §6 A2：默认 10 分钟，可选 1/5/10/30）。
//
// 语义：
//   - 只在已解锁状态运行；
//   - 任意一次服务调用（Touch）重置倒计时；
//   - 到期回调 onExpire（由 Core 执行真正的 Lock + vault:state 事件）。
type autoLocker struct {
	mu       sync.Mutex
	timeout  time.Duration
	timer    *time.Timer
	running  bool
	gen      uint64
	onExpire func()
}

func newAutoLocker(onExpire func()) *autoLocker {
	return &autoLocker{onExpire: onExpire}
}

// start 以当前 timeout 开始/重置倒计时。
func (l *autoLocker) start(timeout time.Duration) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if timeout <= 0 {
		return
	}
	l.timeout = timeout
	l.running = true
	l.resetLocked()
}

// touch 重置倒计时（未运行时忽略）。
func (l *autoLocker) touch() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.running {
		return
	}
	l.resetLocked()
}

// setTimeout 更新时长；若正在运行则立即按新时长重置。
func (l *autoLocker) setTimeout(timeout time.Duration) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timeout = timeout
	if l.running && timeout > 0 {
		l.resetLocked()
	}
}

// stop 停止倒计时（锁定/退出时调用）。
func (l *autoLocker) stop() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running = false
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
}

// active 报告是否正在计时（测试用）。
func (l *autoLocker) active() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running
}

func (l *autoLocker) resetLocked() {
	if l.timer != nil {
		l.timer.Stop()
	}
	l.gen++
	gen := l.gen
	timeout := l.timeout
	l.timer = time.AfterFunc(timeout, func() {
		l.mu.Lock()
		// 已被 stop/touch/setTimeout 替换：忽略这次过期（generation 防回调与 Stop 竞争）。
		if !l.running || l.gen != gen {
			l.mu.Unlock()
			return
		}
		l.running = false
		l.timer = nil
		onExpire := l.onExpire
		l.mu.Unlock()
		if onExpire != nil {
			onExpire()
		}
	})
}
