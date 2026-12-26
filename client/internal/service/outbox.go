package service

import (
	"encoding/hex"
	"sync"
	"time"

	"cryhub/client/internal/store"
	"cryhub/shared/wire"
)

// outboxWorker 负责 outbox 重发（docs/09 §2：send 返回即入 outbox，送达由 message:state 推进）。
//
// 策略：
//   - 固定间隔轮询 + Send 后立即 kick；
//   - 文本/单聊消息在无在线成员或对方离线时不消耗重试次数，保持待接收（pending）并每 500ms 重检，
//     对方上线后自动重发；超过 72 小时仍未接收则删行并置 failed；
//   - 连接/发送失败按指数退避重试，超过 MaxOutboxAttempts 置 failed；成功删行并置 sent。
const (
	outboxDeliveryTimeout = 72 * time.Hour
)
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
	msgID, keyID, targetID, ct, err := unpackEnvelope(it.Payload, it.KeyID)
	if err != nil {
		w.core.dropOutbox(it)
		return
	}
	isText := it.Kind == int(wire.KindText) || it.Kind == int(kindDirectText)
	now := w.core.opts.Now().UnixMilli()
	if isText && it.DisplayTS > 0 && now-it.DisplayTS >= int64(outboxDeliveryTimeout/time.Millisecond) {
		w.core.dropOutboxWithError(it, NewAppError(CodeInternal, "超过 72 小时未接收，消息已标记为失败"))
		return
	}
	// 先建连（准入成功后 Joined.roster 会同步在线成员，供门禁判断）。
	// 解锁后首次发送时 presence 还是空的，不能在建连前直接判死。
	sess, err := w.core.dialChannel(it.ChannelID)
	if err != nil {
		w.core.retryOutbox(it, err)
		return
	}
	if len(targetID) == 8 {
		peer := hex.EncodeToString(targetID)
		if w.core.presenceOf(it.ChannelID, peer) != MemberOnline {
			if isText {
				w.core.waitOutboxForPeer(it, msgID)
				return
			}
			w.core.dropOutboxWithError(it, NewAppError(CodeTargetOffline, "对方不在线或公钥尚未同步，单聊消息无法送达"))
			return
		}
		targeted, ok := sess.(TargetedSession)
		if !ok {
			w.core.dropOutboxWithError(it, NewAppError(CodeInternal, "当前会话不支持定向单聊"))
			return
		}
		if err := targeted.SendSealedTo(targetID, msgID, keyID, uint32(it.Kind), it.DisplayTS, ct); err != nil {
			w.core.handleSessionClosed(it.ChannelID, sess)
			w.core.retryOutbox(it, err)
			return
		}
		w.core.completeOutbox(it, msgID)
		return
	}
	// 群聊无其他成员在线时不发送，保持待接收，等成员上线后自动重发。
	if err := w.core.EnsureChannelOnline(it.ChannelID); err != nil {
		if isText {
			w.core.waitOutboxForPeer(it, msgID)
			return
		}
		w.core.dropOutboxWithError(it, AsAppError(err))
		return
	}
	if err := sess.SendSealed(msgID, keyID, uint32(it.Kind), it.DisplayTS, ct); err != nil {
		// 发送失败通常意味着流已断开：剔除失效会话，下一次重试会重新建连。
		w.core.handleSessionClosed(it.ChannelID, sess)
		w.core.retryOutbox(it, err)
		return
	}
	w.core.completeOutbox(it, msgID)
}

// waitOutboxForPeer 将暂无法投递的文本消息保持为待接收（pending），并安排快速重检（不增加重试次数）。
func (c *Core) waitOutboxForPeer(it store.DueOutboxItem, msgID []byte) {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	if st == nil {
		return
	}
	if len(msgID) == 16 {
		if advanced, err := st.AdvanceMessageState(it.ChannelPK, msgID, stateSending, statePending); err == nil && advanced {
			c.bus.Emit(EventMessageState, map[string]any{
				"channelId": it.ChannelID,
				"messageId": uuidString(msgID),
				"state":     MessageStatePending,
				"error":     nil,
			})
		}
	}
	_ = st.RescheduleOutbox(it.ID, it.Attempts, c.opts.Now().Add(c.opts.OutboxMinRetry).UnixMilli())
}

// completeOutbox 成功送达中继：删行、置 sent、发 message:state。
func (c *Core) completeOutbox(it store.DueOutboxItem, msgID []byte) {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	isText := it.Kind == int(wire.KindText) || it.Kind == int(kindDirectText)
	emitSent := true
	if st != nil {
		_ = st.DeleteOutbox(it.ID)
		if isText {
			// 只把发送中/待接收的消息推进为 sent；已撤回/已失败的终态不得被送达回调覆盖。
			if advanced, err := st.AdvanceMessageState(it.ChannelPK, msgID, stateSending, stateSent); err == nil && advanced {
				emitSent = true
			} else if advanced2, err2 := st.AdvanceMessageState(it.ChannelPK, msgID, statePending, stateSent); err2 == nil && advanced2 {
				emitSent = true
			} else {
				emitSent = false
			}
		}
	}
	if isText && emitSent {
		c.bus.Emit(EventMessageState, map[string]any{
			"channelId": it.ChannelID,
			"messageId": uuidString(msgID),
			"state":     MessageStateSent,
			"error":     nil,
		})
	}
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
	if it.Kind == int(wire.KindText) || it.Kind == int(kindDirectText) {
		if backoff < c.opts.OutboxMinRetry {
			backoff = c.opts.OutboxMinRetry
		}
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
	if id := envelopeMsgID(it.Payload); len(id) == 16 {
		msgID = append([]byte(nil), id...)
	}
	if st != nil {
		_ = st.DeleteOutbox(it.ID)
		if (it.Kind == int(wire.KindText) || it.Kind == int(kindDirectText)) && len(msgID) == 16 {
			_ = st.UpdateMessageState(it.ChannelPK, msgID, stateFailed)
		}
	}
	if it.Kind == int(wire.KindText) || it.Kind == int(kindDirectText) {
		c.bus.Emit(EventMessageState, map[string]any{
			"channelId": it.ChannelID,
			"messageId": uuidString(msgID),
			"state":     MessageStateFailed,
			"error":     appErr,
		})
	}
}
