package service

import (
	"strings"
	"sync"
	"time"

	"cryhub/client/internal/store"
)

// burnWorker 负责在解锁态下轮询到期（burn_at <= now）的阅后即焚消息并销毁。
// 锁定/关闭时停止；解锁路径另有同步 sweepExpiredBurns 保证用户看到历史前已销毁。
const (
	burnPollInterval = 200 * time.Millisecond
	burnSweepBatch   = 256
)

type burnWorker struct {
	core *Core

	mu      sync.Mutex
	started bool
	stopCh  chan struct{}
	kickCh  chan struct{}
	wg      sync.WaitGroup
}

func newBurnWorker(core *Core) *burnWorker {
	return &burnWorker{core: core}
}

func (w *burnWorker) start() {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.stopCh = make(chan struct{})
	w.kickCh = make(chan struct{}, 1)
	w.wg.Add(1)
	w.mu.Unlock()
	go w.loop()
}

func (w *burnWorker) stop() {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return
	}
	w.started = false
	close(w.stopCh)
	w.mu.Unlock()
	w.wg.Wait()
}

func (w *burnWorker) kick() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.started {
		return
	}
	select {
	case w.kickCh <- struct{}{}:
	default:
	}
}

func (w *burnWorker) loop() {
	defer w.wg.Done()
	ticker := time.NewTicker(burnPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-w.kickCh:
			w.flushOnce()
		case <-ticker.C:
			w.flushOnce()
		}
	}
}

func (w *burnWorker) flushOnce() {
	select {
	case <-w.stopCh:
		return
	default:
	}
	w.core.burnDueOnce(64)
}

// kickBurn 在新 TTL 消息入库后尽力唤醒销毁 worker（未启动时忽略）。
func (c *Core) kickBurn() {
	c.mu.Lock()
	bw := c.burn
	c.mu.Unlock()
	if bw != nil {
		bw.kick()
	}
}

// sweepExpiredBurns 同步销毁所有已到期消息（批量循环；用于解锁/启动前清除）。
func (c *Core) sweepExpiredBurns() int {
	total := 0
	for i := 0; i < 64; i++ {
		n := c.burnDueOnce(burnSweepBatch)
		total += n
		if n < burnSweepBatch {
			break
		}
	}
	return total
}

// burnDueOnce 处理一批到期消息，返回实际销毁条数。
func (c *Core) burnDueOnce(limit int) int {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return 0
	}
	st := c.st
	c.mu.Unlock()

	due, err := st.ListDueBurnMessages(c.opts.Now().UnixMilli(), limit)
	if err != nil {
		return 0
	}
	burned := 0
	for _, d := range due {
		c.mu.Lock()
		unlocked := c.state == StateUnlocked && c.st == st
		c.mu.Unlock()
		if !unlocked {
			break
		}
		if c.burnMessage(st, d) {
			burned++
		}
	}
	return burned
}

// burnMessage 销毁单条到期消息：正文密文置加密空串、清空 outbox 同 msgID 条目、
// 发 message:burned 与 channel:update（lastMessage.text=null）。幂等：仅 counting 命中。
func (c *Core) burnMessage(st *store.Store, d store.BurnDue) bool {
	hit, err := st.MarkMessageBurned(d.ChannelPK, d.MsgID)
	if err != nil || !hit {
		return false
	}
	_ = st.DeleteOutboxByMsgID(d.ChannelPK, d.MsgID)

	var peerVal any
	if strings.TrimSpace(d.PeerID) != "" {
		p := strings.ToLower(d.PeerID)
		peerVal = &p
	}
	c.bus.Emit(EventMessageBurned, map[string]any{
		"channelId": d.ChannelID,
		"messageId": uuidString(d.MsgID),
		"peerId":    peerVal,
	})
	if d.ChannelID != "" {
		if ch, cerr := st.GetChannel(d.ChannelID); cerr == nil {
			c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *ch))
		}
	}
	return true
}
