package service

import (
	"sync"
	"time"

	"cryhub/client/internal/store"
)

// outboxWorker 负责 outbox 重发（docs/09 §2：send 返回即入 outbox，送达由 message:state 推进）。
//
// 策略：
//   - 固定间隔轮询 + Send 后立即 kick；
//   - 单条最多重发 MaxOutboxAttempts 次，指数退避 1s→2s→…→60s；
//   - 成功删行并置 sent；超限删行并置 failed（同时发 message:state，前端可提示重发）。
type outboxWorker struct {
	core        *Core
	interval    time.Duration
	maxAttempts int

	mu      sync.Mutex
	started bool
	stopCh  chan struct{}
	kickCh  chan struct{}
	wg      sync.WaitGroup
}

func newOutboxWorker(core *Core) *outboxWorker {
	return &outboxWorker{
		core:        core,
		interval:    core.opts.OutboxInterval,
		maxAttempts: core.opts.MaxOutboxAttempts,
	}
}

func (w *outboxWorker) start() {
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

func (w *outboxWorker) stop() {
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

// kick 唤醒一次立即重发（不阻塞调用方）。
func (w *outboxWorker) kick() {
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

func (w *outboxWorker) loop() {
	defer w.wg.Done()
	ticker := time.NewTicker(w.interval)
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

func (w *outboxWorker) flushOnce() {
	c := w.core
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	c.mu.Unlock()

	items, err := st.DueOutbox(c.opts.Now().UnixMilli(), 16)
	if err != nil {
		return
	}
	for _, it := range items {
		select {
		case <-w.stopCh:
			return
		default:
		}
		w.deliver(it)
	}
}

func (w *outboxWorker) deliver(it store.DueOutboxItem) {
	msgID, ct, err := unpackEnvelope(it.Payload)
	if err != nil {
		w.core.dropOutbox(it)
		return
	}
	sess, err := w.core.dialChannel(it.ChannelID)
	if err != nil {
		w.core.retryOutbox(it, err)
		return
	}
	if err := sess.SendSealed(msgID, it.KeyID, uint32(it.Kind), it.DisplayTS, ct); err != nil {
		w.core.retryOutbox(it, err)
		return
	}
	w.core.completeOutbox(it, msgID)
}

// completeOutbox 成功送达中继：删行、置 sent、发 message:state。
func (c *Core) completeOutbox(it store.DueOutboxItem, msgID []byte) {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	if st != nil {
		_ = st.DeleteOutbox(it.ID)
		_ = st.UpdateMessageState(it.ChannelPK, msgID, stateSent)
	}
	c.bus.Emit(EventMessageState, map[string]any{
		"channelId": it.ChannelID,
		"messageId": uuidString(msgID),
		"state":     MessageStateSent,
		"error":     nil,
	})
}

// retryOutbox 失败退避；超限则置 failed。
func (c *Core) retryOutbox(it store.DueOutboxItem, cause error) {
	attempts := it.Attempts + 1
	appErr := WrapError(cause)
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	if st == nil {
		return
	}
	if attempts >= c.opts.MaxOutboxAttempts {
		c.dropOutboxWithError(it, appErr)
		return
	}
	backoff := time.Duration(1<<uint(attempts-1)) * time.Second
	if backoff > 60*time.Second {
		backoff = 60 * time.Second
	}
	next := c.opts.Now().Add(backoff).UnixMilli()
	_ = st.RescheduleOutbox(it.ID, attempts, next)
}

func (c *Core) dropOutbox(it store.DueOutboxItem) {
	c.dropOutboxWithError(it, NewAppError(CodeInternal, "待发队列数据损坏"))
}

func (c *Core) dropOutboxWithError(it store.DueOutboxItem, appErr *AppError) {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	var msgID []byte
	if len(it.Payload) >= 16 {
		msgID = it.Payload[:16]
	}
	if st != nil {
		_ = st.DeleteOutbox(it.ID)
		if len(msgID) == 16 {
			_ = st.UpdateMessageState(it.ChannelPK, msgID, stateFailed)
		}
	}
	c.bus.Emit(EventMessageState, map[string]any{
		"channelId": it.ChannelID,
		"messageId": uuidString(msgID),
		"state":     MessageStateFailed,
		"error":     appErr,
	})
}
