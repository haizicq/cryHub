package service

import (
	"errors"
	"testing"
	"time"
)

func TestOutboxExhaustedMarksFailed(t *testing.T) {
	env := newTestEnvWith(t, func(o *Options) {
		o.MaxOutboxAttempts = 1
		o.OutboxInterval = 10 * time.Millisecond
	})
	ch, _, messages := setupChannel(t, env)
	env.dialer.setError(errors.New("relay down"))

	msg, err := messages.Send(ch.ID, "发不出去的消息", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		page, err := messages.History(ch.ID, nil, 10)
		if err != nil {
			return false
		}
		for _, m := range page.Items {
			if m.ID == msg.ID {
				return m.State == MessageStateFailed
			}
		}
		return false
	}, "message should end as failed after max attempts")

	env.core.mu.Lock()
	st := env.core.st
	env.core.mu.Unlock()
	if items, err := st.ListOutbox(); err != nil || len(items) != 0 {
		t.Fatalf("outbox should be drained: %v %d", err, len(items))
	}
	if !env.hasEvent(EventMessageState) {
		t.Fatal("message:state event missing")
	}
}

func TestOutboxRetriesThenSucceeds(t *testing.T) {
	env := newTestEnvWith(t, func(o *Options) {
		o.MaxOutboxAttempts = 5
		o.OutboxInterval = 10 * time.Millisecond
		o.OutboxMinRetry = 10 * time.Millisecond
	})
	ch, _, messages := setupChannel(t, env)
	env.dialer.setError(errors.New("relay down"))

	if _, err := messages.Send(ch.ID, "重试后成功", nil); err != nil {
		t.Fatalf("send: %v", err)
	}

	env.core.mu.Lock()
	st := env.core.st
	env.core.mu.Unlock()
	waitFor(t, 3*time.Second, func() bool {
		items, err := st.ListOutbox()
		return err == nil && len(items) == 1 && items[0].Attempts >= 1
	}, "outbox should record a failed attempt")

	env.dialer.setError(nil)
	waitFor(t, 5*time.Second, func() bool {
		items, err := st.ListOutbox()
		if err != nil || len(items) != 0 {
			return false
		}
		if s := env.dialer.last(); s == nil || s.count() == 0 {
			return false
		}
		page, _ := messages.History(ch.ID, nil, 10)
		return len(page.Items) == 1 && page.Items[0].State == MessageStateSent
	}, "outbox should resend and mark sent")
}
