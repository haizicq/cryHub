package service

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

func setupDirectChannel(t *testing.T, env *testEnv) (Channel, *Channels, *Messages, *crypto.Identity, string) {
	t.Helper()
	env.createVault(t)
	channels := NewChannels(env.core)
	ch, err := channels.Create("单聊测试")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch.ID, bob)
	return ch, channels, NewMessages(env.core), bob, bobID
}

func TestSendDirectRequiresOnlineTargetAndValidates(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages, _, bobID := setupDirectChannel(t, env)

	if msgOffline, err := messages.SendDirect(ch.ID, bobID, "hi", nil); err != nil {
		t.Fatalf("offline target should be queued as pending: %v", err)
	} else if msgOffline.State != MessageStatePending {
		t.Fatalf("offline direct state = %s, want pending", msgOffline.State)
	}
	if _, err := messages.SendDirect(ch.ID, env.selfID(t), "hi", nil); err == nil || AsAppError(err).Code != CodeInternal {
		t.Fatalf("self target err = %v", err)
	}
	if _, err := messages.SendDirect(ch.ID, "0011223344556677", "hi", nil); err == nil {
		t.Fatal("unknown member must fail")
	}
	if _, err := messages.SendDirect(ch.ID, "not-a-member", "hi", nil); err == nil {
		t.Fatal("invalid member id must fail")
	}
	markOnline(env, ch.ID, bobID)
	if _, err := messages.SendDirect(ch.ID, bobID, "   ", nil); err == nil || AsAppError(err).Code != CodeEmptyBody {
		t.Fatalf("empty text err = %v", err)
	}
	if _, err := messages.SendDirect(ch.ID, bobID, "a\x00b", nil); err == nil {
		t.Fatal("NUL text must fail")
	}
	huge := strings.Repeat("a", 64*1024+1)
	if _, err := messages.SendDirect(ch.ID, bobID, huge, nil); err == nil || AsAppError(err).Code != CodeFrameTooLarge {
		t.Fatalf("oversize err = %v", err)
	}

	msg, err := messages.SendDirect(ch.ID, bobID, "你好 B", nil)
	if err != nil {
		t.Fatalf("send direct: %v", err)
	}
	if msg.Kind != int(kindDirectText) || msg.State != MessageStateSending || msg.TargetID == nil || *msg.TargetID != bobID {
		t.Fatalf("direct dto = %+v", msg)
	}
	if msg.Mine != true || msg.Text == nil || *msg.Text != "你好 B" {
		t.Fatalf("direct dto text = %+v", msg)
	}
}

func TestSendDirectFrameUsesDMKeyAndTarget(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages, bob, bobID := setupDirectChannel(t, env)
	markOnline(env, ch.ID, bobID)
	selfID := env.selfID(t)
	selfIdent := env.core.mustIdentity(t)

	msg, err := messages.SendDirect(ch.ID, bobID, "单聊密文", nil)
	if err != nil {
		t.Fatalf("send direct: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool {
		s := env.dialer.last()
		return s != nil && s.count() >= 1
	}, "direct outbox should deliver one frame")
	sess := env.dialer.last()
	sess.mu.Lock()
	frame := sess.sent[0]
	sess.mu.Unlock()

	if frame.Kind != kindDirectText || frame.KeyID != env.core.mustKeyID(ch.ID) {
		t.Fatalf("frame = %+v", frame)
	}
	if !bytes.Equal(frame.TargetID, mustHex(bobID)) {
		t.Fatalf("target = %x, want bob", frame.TargetID)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	key, err := st.GetChannelKey(pk.PK, frame.KeyID)
	if err != nil {
		t.Fatal(err)
	}
	dmKey, err := security.DMKey(bob.X25519Priv, selfIdent.X25519Pub, key, ch.ID, frame.KeyID, mustHex(selfID), mustHex(bobID))
	if err != nil {
		t.Fatalf("derive receiver DM key: %v", err)
	}
	h := crypto.DataHeader{
		ChannelID: ch.ID, SenderID: mustHex(selfID), MsgID: frame.MsgID,
		KeyID: frame.KeyID, Kind: frame.Kind, TS: frame.TS, TargetID: frame.TargetID,
	}
	pt, err := crypto.Open(dmKey, frame.CT, crypto.DataAAD(h))
	if err != nil || !crypto.IsChatEnvelope(pt) {
		t.Fatalf("bob decrypt DM envelope: %q err=%v", pt, err)
	}
	_, pubPEM, err := env.core.channelChatKeys(st, ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.DecryptChatText(pubPEM, pt)
	if err != nil || string(plain) != "单聊密文" {
		t.Fatalf("bob decrypt DM rsa: %q err=%v", plain, err)
	}
	// 群消息密钥不能解单聊密文；反向（B→A）密钥也不能解 A→B 密文。
	if _, err := crypto.Open(crypto.MsgKey(key, frame.KeyID), frame.CT, crypto.DataAAD(h)); err == nil {
		t.Fatal("group key must not decrypt direct ciphertext")
	}
	wrongDir, _ := security.DMKey(selfIdent.X25519Priv, bob.X25519Pub, key, ch.ID, frame.KeyID, mustHex(bobID), mustHex(selfID))
	if _, err := crypto.Open(wrongDir, frame.CT, crypto.DataAAD(h)); err == nil {
		t.Fatal("reverse-direction DM key must not decrypt")
	}
	// 篡改 target_id 后 AAD 失配。
	badHeader := h
	badHeader.TargetID = mustHex("0011223344556677")
	if _, err := crypto.Open(dmKey, frame.CT, crypto.DataAAD(badHeader)); err == nil {
		t.Fatal("tampered target must fail AAD")
	}

	waitFor(t, 3*time.Second, func() bool {
		page, err := messages.DMHistory(ch.ID, bobID, nil, 10)
		return err == nil && len(page.Items) == 1 && page.Items[0].State == MessageStateSent
	}, "direct message should advance to sent")
	page, err := messages.DMHistory(ch.ID, bobID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if page.Items[0].ID != msg.ID || page.Items[0].Kind != int(kindDirectText) ||
		page.Items[0].TargetID == nil || *page.Items[0].TargetID != bobID {
		t.Fatalf("dm history item = %+v", page.Items[0])
	}
	// 群历史不含单聊消息。
	groupPage, err := messages.History(ch.ID, nil, 10)
	if err != nil || len(groupPage.Items) != 0 {
		t.Fatalf("group history should exclude DM: %+v err=%v", groupPage, err)
	}

	// 引用必须是同一单聊会话：群消息不能作为单聊引用。
	groupMsg, err := messages.Send(ch.ID, "群消息", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := messages.SendDirect(ch.ID, bobID, "引用群消息", &groupMsg.ID); err == nil {
		t.Fatal("cross-conversation reply must be rejected")
	}
	if _, err := messages.SendDirect(ch.ID, bobID, "回复单聊", &msg.ID); err != nil {
		t.Fatalf("reply within DM should work: %v", err)
	}
}

func TestRecallDirectUsesTargetAndDMKey(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages, bob, bobID := setupDirectChannel(t, env)
	markOnline(env, ch.ID, bobID)
	selfID := env.selfID(t)
	selfIdent := env.core.mustIdentity(t)

	msg, err := messages.SendDirect(ch.ID, bobID, "待撤回", nil)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool {
		s := env.dialer.last()
		return s != nil && s.count() >= 1
	}, "initial direct deliver")
	if err := messages.Recall(ch.ID, msg.ID); err != nil {
		t.Fatalf("recall direct: %v", err)
	}
	var recall *sentFrame
	waitFor(t, 3*time.Second, func() bool {
		s := env.dialer.last()
		if s == nil {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range s.sent {
			if s.sent[i].Kind == wire.KindRecall {
				f := s.sent[i]
				recall = &f
				return true
			}
		}
		return false
	}, "direct recall frame")
	if recall == nil || !bytes.Equal(recall.TargetID, mustHex(bobID)) {
		t.Fatalf("recall frame = %+v", recall)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	key, _ := st.GetChannelKey(pk.PK, recall.KeyID)
	dmKey, err := security.DMKey(bob.X25519Priv, selfIdent.X25519Pub, key, ch.ID, recall.KeyID, mustHex(selfID), mustHex(bobID))
	if err != nil {
		t.Fatal(err)
	}
	h := crypto.DataHeader{
		ChannelID: ch.ID, SenderID: mustHex(selfID), MsgID: recall.MsgID,
		KeyID: recall.KeyID, Kind: recall.Kind, TS: recall.TS, TargetID: recall.TargetID,
	}
	pt, err := crypto.Open(dmKey, recall.CT, crypto.DataAAD(h))
	if err != nil || len(pt) != 16 {
		t.Fatalf("decrypt recall payload: len=%d err=%v", len(pt), err)
	}
	page, _ := messages.DMHistory(ch.ID, bobID, nil, 10)
	recalled := false
	for _, m := range page.Items {
		if m.ID == msg.ID && m.Recalled && m.Text == nil {
			recalled = true
		}
	}
	if !recalled {
		t.Fatalf("recalled direct message not updated: %+v", page.Items)
	}
	// 群历史仍为空。
	if g, _ := messages.History(ch.ID, nil, 10); len(g.Items) != 0 {
		t.Fatalf("group history should remain empty: %+v", g.Items)
	}
	_ = bob
}

func TestIncomingDirectUnreadHistoryAndMarkRead(t *testing.T) {
	env := newTestEnv(t)
	ch, channels, messages, bob, bobID := setupDirectChannel(t, env)
	env.converge(t, ch.ID)
	selfID := env.selfID(t)

	msgID, err := ids.UUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().UnixMilli()
	env.core.handleData(ch.ID, bobID, env.core.mustKeyID(ch.ID), kindDirectText, msgID[:], ts, mustHex(selfID), []byte("来自 B 的单聊"))
	if !env.hasEvent(EventMessageNew) {
		t.Fatal("message:new missing")
	}
	// 单聊未读独立计数，不污染群未读。
	chDTO, err := channels.List()
	if err != nil || len(chDTO) != 1 {
		t.Fatalf("list: %v %+v", err, chDTO)
	}
	if chDTO[0].Unread != 0 || chDTO[0].DMUnread != 1 {
		t.Fatalf("unread counters = %+v", chDTO[0])
	}
	members, _ := channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Unread != 1 {
		t.Fatalf("bob unread = %+v", m)
	}
	page, err := messages.DMHistory(ch.ID, bobID, nil, 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("dm history: %v %+v", err, page)
	}
	item := page.Items[0]
	if item.ID != uuidString(msgID[:]) || item.Kind != int(kindDirectText) || item.Mine ||
		item.TargetID == nil || *item.TargetID != selfID || item.Text == nil || *item.Text != "来自 B 的单聊" {
		t.Fatalf("incoming direct dto = %+v", item)
	}
	if g, _ := messages.History(ch.ID, nil, 10); len(g.Items) != 0 {
		t.Fatalf("group history should be empty: %+v", g.Items)
	}

	// MarkRead 清单聊未读并发送定向 READ 回执（DMKey + target_id=peer）。
	if err := messages.MarkRead(ch.ID, uuidString(msgID[:])); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	if !env.hasEvent(EventReadUpdate) {
		t.Fatal("read:update missing")
	}
	chDTO, _ = channels.List()
	if chDTO[0].DMUnread != 0 {
		t.Fatalf("dm unread should clear: %+v", chDTO[0])
	}
	members, _ = channels.Members(ch.ID)
	if m := findMember(members, bobID); m == nil || m.Unread != 0 {
		t.Fatalf("member unread should clear: %+v", m)
	}
	sess := env.dialer.last()
	if sess == nil {
		t.Fatal("no active session for read receipt")
	}
	sess.mu.Lock()
	var readFrame *sentFrame
	for i := range sess.sent {
		if sess.sent[i].Kind == wire.KindRead {
			f := sess.sent[i]
			readFrame = &f
		}
	}
	sess.mu.Unlock()
	if readFrame == nil || !bytes.Equal(readFrame.TargetID, mustHex(bobID)) {
		t.Fatalf("read frame = %+v", readFrame)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	key, _ := st.GetChannelKey(pk.PK, readFrame.KeyID)
	selfIdent := env.core.mustIdentity(t)
	dmKey, err := security.DMKey(bob.X25519Priv, selfIdent.X25519Pub, key, ch.ID, readFrame.KeyID, mustHex(selfID), mustHex(bobID))
	if err != nil {
		t.Fatal(err)
	}
	h := crypto.DataHeader{
		ChannelID: ch.ID, SenderID: mustHex(selfID), MsgID: readFrame.MsgID,
		KeyID: readFrame.KeyID, Kind: readFrame.Kind, TS: readFrame.TS, TargetID: readFrame.TargetID,
	}
	pt, err := crypto.Open(dmKey, readFrame.CT, crypto.DataAAD(h))
	if err != nil || len(pt) != 24 || !bytes.Equal(pt[:16], msgID[:]) {
		t.Fatalf("read receipt payload = %x err=%v", pt, err)
	}
	_ = bob
}

func TestIncomingDirectDuplicateIsIgnored(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages, _, bobID := setupDirectChannel(t, env)
	env.converge(t, ch.ID)
	selfID := env.selfID(t)
	msgID, _ := ids.UUIDv7()
	ts := time.Now().UnixMilli()
	env.core.handleData(ch.ID, bobID, env.core.mustKeyID(ch.ID), kindDirectText, msgID[:], ts, mustHex(selfID), []byte("dup"))
	env.core.handleData(ch.ID, bobID, env.core.mustKeyID(ch.ID), kindDirectText, msgID[:], ts, mustHex(selfID), []byte("dup"))
	page, _ := messages.DMHistory(ch.ID, bobID, nil, 10)
	if len(page.Items) != 1 {
		t.Fatalf("duplicate direct frame must be ignored: %d", len(page.Items))
	}
	chDTO, _ := NewChannels(env.core).List()
	if chDTO[0].DMUnread != 1 {
		t.Fatalf("duplicate should not bump unread: %+v", chDTO[0])
	}
}

func markOnline(env *testEnv, channelID, memberID string) {
	env.core.mu.Lock()
	if env.core.presence[channelID] == nil {
		env.core.presence[channelID] = map[string]string{}
	}
	env.core.presence[channelID][memberID] = MemberOnline
	env.core.mu.Unlock()
}

// 确保 store.Message 的 PeerID 字段确实写入了 DM 会话列。
func TestDirectStoredWithPeerID(t *testing.T) {
	env := newTestEnv(t)
	ch, _, messages, _, bobID := setupDirectChannel(t, env)
	markOnline(env, ch.ID, bobID)
	msg, err := messages.SendDirect(ch.ID, bobID, "落库", nil)
	if err != nil {
		t.Fatal(err)
	}
	st := env.store(t)
	pk, _ := st.GetChannel(ch.ID)
	id, perr := parseUUID(msg.ID)
	if perr != nil {
		t.Fatalf("parse msg id: %v", perr)
	}
	peer, err := st.GetMessagePeer(pk.PK, id)
	if err != nil || peer != bobID {
		t.Fatalf("stored peer = %q err=%v want %s", peer, err, bobID)
	}
	// 群消息的 peer 为空串。
	group, err := messages.Send(ch.ID, "群", nil)
	if err != nil {
		t.Fatal(err)
	}
	gid, _ := parseUUID(group.ID)
	peer, err = st.GetMessagePeer(pk.PK, gid)
	if err != nil || peer != "" {
		t.Fatalf("group peer = %q err=%v", peer, err)
	}
	var _ store.Message
}
