package service

import (
	"strings"
	"testing"
	"time"

	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

type attentionCall struct {
	active bool
	unread int
}

func TestSetAttentionHookDedupeAndDefenses(t *testing.T) {
	var calls []attentionCall
	env, sys := newSystemEnv(t, func(o *Options) {
		o.SetAttention = func(active bool, unread int) {
			calls = append(calls, attentionCall{active: active, unread: unread})
		}
	})
	want := func(ws ...attentionCall) {
		t.Helper()
		if len(calls) != len(ws) {
			t.Fatalf("hook calls = %+v, want %+v", calls, ws)
		}
		for i := range ws {
			if calls[i] != ws[i] {
				t.Fatalf("hook calls = %+v, want %+v", calls, ws)
			}
		}
	}

	if err := sys.SetAttention(true, 3); err != nil {
		t.Fatalf("set attention: %v", err)
	}
	want(attentionCall{true, 3})

	// 相同状态去重。
	if err := sys.SetAttention(true, 3); err != nil {
		t.Fatalf("set attention: %v", err)
	}
	want(attentionCall{true, 3})

	// unread < 0 归零。
	_ = sys.SetAttention(true, -5)
	want(attentionCall{true, 3}, attentionCall{true, 0})

	// active=false 时忽略 unread。
	_ = sys.SetAttention(false, 9)
	want(attentionCall{true, 3}, attentionCall{true, 0}, attentionCall{false, 0})

	// 总开关关闭时强制 active=false，且禁用期间 true 请求不触发 hook。
	_ = sys.SetAttention(true, 2)
	if _, err := sys.SetNotificationsEnabled(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	want(attentionCall{true, 3}, attentionCall{true, 0}, attentionCall{false, 0}, attentionCall{true, 2}, attentionCall{false, 0})
	_ = sys.SetAttention(true, 4)
	want(attentionCall{true, 3}, attentionCall{true, 0}, attentionCall{false, 0}, attentionCall{true, 2}, attentionCall{false, 0})

	// 重新开启后可由前端重算恢复。
	if _, err := sys.SetNotificationsEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	_ = sys.SetAttention(true, 4)
	want(attentionCall{true, 3}, attentionCall{true, 0}, attentionCall{false, 0}, attentionCall{true, 2}, attentionCall{false, 0}, attentionCall{true, 4})

	// 锁定清除注意态。
	env.core.Lock()
	want(attentionCall{true, 3}, attentionCall{true, 0}, attentionCall{false, 0}, attentionCall{true, 2}, attentionCall{false, 0}, attentionCall{true, 4}, attentionCall{false, 0})
}

func TestSetAttentionNilHookIsNoop(t *testing.T) {
	_, sys := newSystemEnv(t, nil)
	if err := sys.SetAttention(true, 2); err != nil {
		t.Fatalf("nil hook: %v", err)
	}
	if err := sys.SetAttention(false, 0); err != nil {
		t.Fatalf("nil hook clear: %v", err)
	}
}

func TestCloseClearsAttention(t *testing.T) {
	var calls []attentionCall
	env := newTestEnvWith(t, func(o *Options) {
		o.SetAttention = func(active bool, unread int) {
			calls = append(calls, attentionCall{active: active, unread: unread})
		}
	})
	env.core.SetAttention(true, 2)
	env.core.Close()
	if len(calls) < 2 || calls[len(calls)-1] != (attentionCall{false, 0}) {
		t.Fatalf("Close must clear attention, calls = %+v", calls)
	}
}

func TestNotifyIncomingPayloadAndPrivacy(t *testing.T) {
	should := true
	env := newTestEnvWith(t, func(o *Options) {
		o.ShouldNotify = func() bool { return should }
	})
	var got []NotifyRequest
	env.bus.Subscribe(EventNotifyShow, func(payload any) {
		if req, ok := payload.(NotifyRequest); ok {
			got = append(got, req)
		}
	})
	channelID := "ABCDEFGH12345678"
	messageID := "11111111-1111-7111-8111-111111111111"

	// 群聊：无 peerId，固定标题与正文。
	env.core.notifyIncoming(channelID, "", messageID)
	if len(got) != 1 {
		t.Fatalf("notify:show count = %d", len(got))
	}
	group := got[0]
	if group.Title != "归墟" || group.Body != "收到一条新消息" {
		t.Fatalf("group notify text = %q / %q", group.Title, group.Body)
	}
	if group.ChannelID == nil || *group.ChannelID != channelID {
		t.Fatalf("group channelId = %v", group.ChannelID)
	}
	if group.PeerID != nil {
		t.Fatalf("group peerId must be nil: %v", *group.PeerID)
	}
	if group.MessageID == nil || *group.MessageID != messageID {
		t.Fatalf("group messageId = %v", group.MessageID)
	}

	// 单聊：peerId 非空，正文为固定私聊文案。
	peerID := "0011223344556677"
	env.core.notifyIncoming(channelID, peerID, messageID)
	if len(got) != 2 {
		t.Fatalf("notify:show count = %d", len(got))
	}
	direct := got[1]
	if direct.Title != "归墟" || direct.Body != "收到一条新私聊" {
		t.Fatalf("direct notify text = %q / %q", direct.Title, direct.Body)
	}
	if direct.PeerID == nil || *direct.PeerID != peerID {
		t.Fatalf("direct peerId = %v", direct.PeerID)
	}

	// 英文界面使用产品名 CryHub。
	if _, err := env.core.SetLanguage(LanguageEN); err != nil {
		t.Fatalf("set language: %v", err)
	}
	env.core.notifyIncoming(channelID, "", messageID)
	env.core.notifyIncoming(channelID, peerID, messageID)
	if len(got) != 4 {
		t.Fatalf("notify:show count = %d", len(got))
	}
	if got[2].Title != "CryHub" || got[2].Body != "You have a new message" {
		t.Fatalf("en group notify = %q / %q", got[2].Title, got[2].Body)
	}
	if got[3].Title != "CryHub" || got[3].Body != "You have a new private message" {
		t.Fatalf("en direct notify = %q / %q", got[3].Title, got[3].Body)
	}

	// 总开关关闭后不通知。
	if _, err := NewSystem(env.core).SetNotificationsEnabled(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	env.core.notifyIncoming(channelID, "", messageID)
	if len(got) != 4 {
		t.Fatalf("disabled must not notify: %d", len(got))
	}

	// 重新开启但窗口聚焦时不通知。
	if _, err := NewSystem(env.core).SetNotificationsEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	should = false
	env.core.notifyIncoming(channelID, "", messageID)
	if len(got) != 4 {
		t.Fatalf("focused must not notify: %d", len(got))
	}
}

func TestIncomingMessageNotifyCarriesRoutingIDsWithoutContent(t *testing.T) {
	env := newTestEnvWith(t, func(o *Options) {
		o.ShouldNotify = func() bool { return true }
	})
	ch, _, _ := setupChannel(t, env)

	var got []NotifyRequest
	env.bus.Subscribe(EventNotifyShow, func(payload any) {
		if req, ok := payload.(NotifyRequest); ok {
			got = append(got, req)
		}
	})

	msgID, err := ids.UUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	secret := "绝密正文不得进入通知"
	env.core.handleData(ch.ID, "00000000000000aa", env.core.mustKeyID(ch.ID), uint32(wire.KindText), msgID[:], time.Now().UnixMilli(), nil, []byte(secret))
	if len(got) != 1 {
		t.Fatalf("notify:show count = %d", len(got))
	}
	req := got[0]
	if req.ChannelID == nil || *req.ChannelID != ch.ID {
		t.Fatalf("channelId = %v", req.ChannelID)
	}
	if req.MessageID == nil || *req.MessageID != uuidString(msgID[:]) {
		t.Fatalf("messageId = %v", req.MessageID)
	}
	if req.PeerID != nil {
		t.Fatalf("group peerId must be nil: %v", *req.PeerID)
	}
	if strings.Contains(req.Title+req.Body, secret) {
		t.Fatalf("notify leaked message content: %q / %q", req.Title, req.Body)
	}
}

func TestIncomingDirectNotifyCarriesPeerID(t *testing.T) {
	env := newTestEnvWith(t, func(o *Options) {
		o.ShouldNotify = func() bool { return true }
	})
	ch, _, _, _, bobID := setupDirectChannel(t, env)
	env.converge(t, ch.ID)
	selfID := env.selfID(t)

	var got []NotifyRequest
	env.bus.Subscribe(EventNotifyShow, func(payload any) {
		if req, ok := payload.(NotifyRequest); ok {
			got = append(got, req)
		}
	})

	msgID, err := ids.UUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	env.core.handleData(ch.ID, bobID, env.core.mustKeyID(ch.ID), uint32(kindDirectText), msgID[:], time.Now().UnixMilli(), mustHex(selfID), []byte("来自 B 的单聊"))
	if len(got) != 1 {
		t.Fatalf("notify:show count = %d", len(got))
	}
	req := got[0]
	if req.PeerID == nil || *req.PeerID != bobID {
		t.Fatalf("peerId = %v, want %s", req.PeerID, bobID)
	}
	if req.Body != "收到一条新私聊" {
		t.Fatalf("body = %q", req.Body)
	}
	if req.MessageID == nil || *req.MessageID != uuidString(msgID[:]) {
		t.Fatalf("messageId = %v", req.MessageID)
	}
}
