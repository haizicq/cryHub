package hub

import (
	"sync"
	"time"
)

// 手写双令牌桶（帧率 + 字节），不引入 x/time/rate。
// b.mu 保护全部字段：同一 peer 的桶会被自己的 reader goroutine（帧）
// 与多个 sender goroutine 经 Fanout→Enqueue（字节）触达。
type buckets struct {
	mu sync.Mutex

	frameRate   float64
	frameBurst  float64
	frameTokens float64

	byteRate   float64
	byteBurst  float64
	byteTokens float64

	last time.Time
}

func newBuckets(l Limits, now func() time.Time) *buckets {
	if now == nil {
		now = time.Now
	}
	b := &buckets{
		frameRate:  l.FrameRate,
		frameBurst: float64(l.FrameBurst),
		byteRate:   float64(l.ByteRate),
		byteBurst:  float64(l.ByteBurst),
		last:       now(),
	}
	if b.frameRate > 0 && b.frameBurst <= 0 {
		b.frameBurst = b.frameRate
	}
	if b.byteRate > 0 && b.byteBurst <= 0 {
		b.byteBurst = b.byteRate
	}
	b.frameTokens = b.frameBurst
	b.byteTokens = b.byteBurst
	return b
}

// refill 按流逝时间补充令牌，上限为 burst。调用方必须持有 b.mu。
func (b *buckets) refill(now time.Time) {
	if now.After(b.last) {
		elapsed := now.Sub(b.last).Seconds()
		if b.frameRate > 0 {
			b.frameTokens += elapsed * b.frameRate
			if b.frameTokens > b.frameBurst {
				b.frameTokens = b.frameBurst
			}
		}
		if b.byteRate > 0 {
			b.byteTokens += elapsed * b.byteRate
			if b.byteTokens > b.byteBurst {
				b.byteTokens = b.byteBurst
			}
		}
	}
	b.last = now
}

// allowFrame 消耗一个帧令牌。
func (b *buckets) allowFrame(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.frameRate <= 0 {
		return true // 未配置限速
	}
	b.refill(now)
	if b.frameTokens < 1 {
		return false
	}
	b.frameTokens--
	return true
}

// allowBytes 消耗 n 个字节令牌。n 大于 burst 时必然失败。
func (b *buckets) allowBytes(n int64, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.byteRate <= 0 {
		return true
	}
	if n <= 0 {
		return true
	}
	b.refill(now)
	if float64(n) > b.byteBurst {
		return false
	}
	if b.byteTokens < float64(n) {
		return false
	}
	b.byteTokens -= float64(n)
	return true
}

// tokenBucket 是单速率字节令牌桶，供信道级出向带宽使用（docs/03 §9：20 MiB/s）。
// rate<=0 表示不限速；burst<=0 时取与 rate 等值（1 秒突发）。
type tokenBucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rate, burst int64, now time.Time) *tokenBucket {
	b := &tokenBucket{rate: float64(rate), burst: float64(burst), last: now}
	if b.rate > 0 && b.burst <= 0 {
		b.burst = b.rate
	}
	b.tokens = b.burst
	return b
}

// refill 按流逝时间补令牌，上限 burst。调用方必须持有 b.mu。
func (b *tokenBucket) refill(now time.Time) {
	if b.rate <= 0 || !now.After(b.last) {
		return
	}
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
	b.last = now
}

// allow 消耗 n 个字节令牌；n 大于 burst 时必然失败。
func (b *tokenBucket) allow(n int64, now time.Time) bool {
	if b.rate <= 0 || n <= 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if float64(n) > b.burst {
		return false
	}
	b.refill(now)
	if b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}
