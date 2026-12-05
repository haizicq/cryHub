package relay

import (
	"context"
	"net"
	"sync"

	"google.golang.org/grpc/peer"
)

// unknownIPKey 是取不到源地址时的兜底键（进程内测试、非 TCP 传输）。
const unknownIPKey = "unknown"

// ipLimiter 维护每源 IP 的并发连接计数（docs/03 §9：每 IP 20 条）。
//
// 只保存「源地址 → 计数」，不关联任何身份/内容；limit<=0 表示不限。
// 计数在 Session 入口 acquire、在任何 return 路径 defer release。
type ipLimiter struct {
	limit int
	mu    sync.Mutex
	conns map[string]int
	total int
}

func newIPLimiter(limit int) *ipLimiter {
	return &ipLimiter{limit: limit, conns: make(map[string]int)}
}

// acquire 尝试为 key 占用一个额度。返回是否成功、该 key 当前计数、不同 key 数。
func (l *ipLimiter) acquire(key string) (ok bool, inUse, keys int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limit > 0 && l.conns[key] >= l.limit {
		return false, l.conns[key], len(l.conns)
	}
	l.conns[key]++
	l.total++
	return true, l.conns[key], len(l.conns)
}

// release 归还一个额度（幂等：未占用的 key 不会为负，空 key 直接删除）。
func (l *ipLimiter) release(key string) (inUse, keys int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, ok := l.conns[key]
	if !ok || n <= 0 {
		return 0, len(l.conns)
	}
	if n == 1 {
		delete(l.conns, key)
	} else {
		l.conns[key] = n - 1
	}
	if l.total > 0 {
		l.total--
	}
	return n - 1, len(l.conns)
}

// usage 返回（总占用, 不同 key 数），用于指标 gauge。
func (l *ipLimiter) usage() (total, keys int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total, len(l.conns)
}

// streamIP 从流上下文提取源地址作为限额键。
//
// 优先用 grpc peer 的 IP（去掉端口）；取不到端口信息时退化为地址原文，
// 完全没有 peer 信息时用 unknownIPKey（同一进程内的流相互计数）。
// 返回值会写进日志/指标，因此不包含任何用户身份。
func streamIP(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return unknownIPKey
	}
	addr := p.Addr.String()
	if host, _, err := net.SplitHostPort(addr); err == nil && host != "" {
		return host
	}
	if addr == "" {
		return unknownIPKey
	}
	return addr
}
