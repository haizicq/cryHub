package service

import (
	"strings"
	"testing"
	"time"
)

func setupChannel(t *testing.T, env *testEnv) (Channel, *Channels, *Messages) {
	t.Helper()
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("测试信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	return ch, channels, NewMessages(env.core)
}

func TestSendEnqueuesAndDelivers(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages := setupChannel(t, env)

	msg, err := messages.Send(ch.ID, "hello 时迹", nil)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if msg.State != MessageStateSending || msg.Mine != true || msg.Text == nil || *msg.Text != "hello 时迹" {
		t.Fatalf("unexpected dto: %+v", msg)
	}
	if msg.ChannelID != ch.ID || msg.SenderID != env.core.selfMemberID() {
		t.Fatalf("dto ids: %+v", msg)
	}
	if keys := strings.Join(dtoKeys(t, msg), ","); keys != "channelId,file,id,kind,mine,recalled,replyTo,senderId,senderName,state,text,ts" {
		t.Fatalf("message dto keys drifted: %s", keys)
	}

	waitFor(t, 3*time.Second, func() bool {
		s := env.dialer.last()
		return s != nil && s.count() == 1
	}, "outbox worker should deliver one frame")

	sess := env.dialer.last()
	sess.mu.Lock()
	frame := sess.sent[0]
	sess.mu.Unlock()
	if frame.Kind != 1 || len(frame.MsgID) != 16 || frame.KeyID != env.core.mustKeyID(ch.ID) {
		t.Fatalf("frame = %+v", frame)
	}
	if len(frame.CT) <= len("hello 时迹") {
		t.Fatalf("ciphertext too short: %d", len(frame.CT))
	}
	if strings.Contains(string(frame.CT), "hello") {
		t.Fatal("ciphertext must not contain plaintext")
	}

	waitFor(t, 3*time.Second, func() bool {
		page, err := messages.History(ch.ID, nil, 10)
		return err == nil && len(page.Items) == 1 && page.Items[0].State == MessageStateSent
	}, "message state should advance to sent")

	if !env.hasEvent(EventMessageNew) || !env.hasEvent(EventMessageState) {
		t.Fatalf("events = %v", env.eventNames())
	}
}

func TestSendValidation(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages := setupChannel(t, env)

	if _, err := messages.Send(ch.ID, "   ", nil); err == nil || AsAppError(err).Code != CodeEmptyBody {
		t.Fatalf("empty body err = %v", err)
	}
	huge := strings.Repeat("a", 64*1024+1)
	if _, err := messages.Send(ch.ID, huge, nil); err == nil || AsAppError(err).Code != CodeFrameTooLarge {
		t.Fatalf("oversize err = %v", err)
	}
	if _, err := messages.Send("BBBBBBBBBBBBBBBB", "hi", nil); err == nil {
		t.Fatal("unknown channel must fail")
	}
}

func TestHistoryPagingAndReply(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages := setupChannel(t, env)

	first, err := messages.Send(ch.ID, "第一条", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := messages.Send(ch.ID, "第二条", &first.ID)
	if err != nil {
		t.Fatal(err)
	}

	page, err := messages.History(ch.ID, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != second.ID || !page.HasMore || page.NextCursor == nil {
		t.Fatalf("first page = %+v", page)
	}

	next, err := messages.History(ch.ID, page.NextCursor, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Items) != 1 || next.Items[0].ID != first.ID || next.HasMore {
		t.Fatalf("second page = %+v", next)
	}
	if next.Items[0].ReplyTo != nil {
		t.Fatalf("first message should not have reply: %+v", next.Items[0])
	}

	all, _ := messages.History(ch.ID, nil, 10)
	if len(all.Items) != 2 || all.Items[0].ID != first.ID || all.Items[1].ID != second.ID {
		t.Fatalf("history order = %+v", all.Items)
	}
	if all.Items[1].ReplyTo == nil || *all.Items[1].ReplyTo != first.ID {
		t.Fatalf("replyTo = %+v", all.Items[1].ReplyTo)
	}
}

func TestRecallAndSearch(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages := setupChannel(t, env)

	keep, err := messages.Send(ch.ID, "保留的消息", nil)
	if err != nil {
		t.Fatal(err)
	}
	drop, err := messages.Send(ch.ID, "要撤回的消息", nil)
	if err != nil {
		t.Fatal(err)
	}

	hits, err := messages.Search("撤回", 10)
	if err != nil || len(hits) != 1 || hits[0].Message.ID != drop.ID {
		t.Fatalf("search hits = %+v err=%v", hits, err)
	}
	if hits[0].Snippet == "" {
		t.Fatal("snippet should not be empty")
	}
	if _, err := messages.Search("   ", 10); err != nil {
		t.Fatal(err)
	}

	if err := messages.Recall(ch.ID, drop.ID); err != nil {
		t.Fatalf("recall: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		all, _ := messages.History(ch.ID, nil, 10)
		for _, m := range all.Items {
			if m.ID == drop.ID {
				return m.Recalled && m.Text == nil
			}
		}
		return false
	}, "recalled message should be marked")

	waitFor(t, 3*time.Second, func() bool {
		s := env.dialer.last()
		if s == nil {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, f := range s.sent {
			if f.Kind == 6 {
				return true
			}
		}
		return false
	}, "recall frame should be sent")

	if err := messages.MarkRead(ch.ID, keep.ID); err != nil {
		t.Fatal(err)
	}
	if !env.hasEvent(EventReadUpdate) {
		t.Fatal("read:update event missing")
	}
}

func TestMessagesRequireUnlock(t *testing.T) {
	env := newTestEnv(t)
	messages := NewMessages(env.core)
	if _, err := messages.Send("ABCDEFGH12345678", "hi", nil); err == nil {
		t.Fatal("send while locked must fail")
	}
	page, err := messages.History("ABCDEFGH12345678", nil, 10)
	if err != nil || len(page.Items) != 0 {
		t.Fatalf("history while locked: %v %+v", err, page)
	}
}

// mustKeyID 是测试辅助：读取 store 中信道当前 key_id（不经 DTO）。
func (c *Core) mustKeyID(channelID string) uint32 {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return 0
	}
	return ch.KeyID
}
