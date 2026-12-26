package relayclient

import (
	"bytes"
	"encoding/hex"
	"log/slog"
	"testing"
	"time"

	"cryhub/client/internal/security"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
	wiredpb "cryhub/shared/wire/gen"
)

func testIdent(t *testing.T) *crypto.Identity {
	t.Helper()
	// 每次调用用随机主密钥，确保每个身份不同。
	k, err := crypto.NewChannelKey()
	if err != nil {
		t.Fatal(err)
	}
	ident, err := crypto.DeriveIdentity(k)
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func newTestClient(t *testing.T, self *crypto.Identity, channelID string, key []byte, keyID uint32, onData func(string, uint32, uint32, []byte, int64, []byte, []byte)) *Client {
	t.Helper()
	return &Client{
		cfg: Config{
			ChannelID:  channelID,
			ChannelKey: key,
			Identity:   self,
			KeyID:      keyID,
			OnData:     onData,
		},
		memberID:    crypto.MemberID(self.Ed25519Pub),
		pubs:        map[string][]byte{},
		pubsX:       map[string][]byte{},
		rosterAsked: map[string]bool{},
		log:         slog.Default(),
	}
}

func rosterEntry(ident *crypto.Identity) *wiredpb.RosterMember {
	return &wiredpb.RosterMember{
		MemberId:   crypto.MemberID(ident.Ed25519Pub),
		Ed25519Pub: append([]byte(nil), ident.Ed25519Pub...),
		X25519Pub:  append([]byte(nil), ident.X25519Pub...),
		Status:     wire.PresenceOnline,
	}
}

func buildData(t *testing.T, sender, receiver *crypto.Identity, channelID string, channelKey []byte, keyID uint32, targetID []byte, kind uint32, plaintext []byte, useGroupKey bool) *wiredpb.Data {
	t.Helper()
	msgID, err := ids.UUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	senderID := crypto.MemberID(sender.Ed25519Pub)
	ts := time.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  senderID,
		MsgID:     msgID[:],
		KeyID:     keyID,
		Kind:      kind,
		TS:        ts,
		TargetID:  targetID,
	}
	var key []byte
	if len(targetID) == 8 && !useGroupKey {
		key, err = security.DMKey(sender.X25519Priv, receiver.X25519Pub, channelKey, channelID, keyID, senderID, targetID)
		if err != nil {
			t.Fatalf("dm key: %v", err)
		}
	} else {
		key = crypto.MsgKey(channelKey, keyID)
	}
	ct, err := crypto.Seal(key, plaintext, crypto.DataAAD(h))
	if err != nil {
		t.Fatal(err)
	}
	sig := crypto.SignData(sender.Ed25519Priv, h, ct)
	return &wiredpb.Data{
		ChannelId:  channelID,
		SenderId:   senderID,
		MsgId:      msgID[:],
		KeyId:      keyID,
		Kind:       kind,
		Ts:         ts,
		Ciphertext: ct,
		Sig:        sig,
		TargetId:   targetID,
	}
}

func TestDeliverDirectTextAndTargetedControlUseDMKey(t *testing.T) {
	a, b, c := testIdent(t), testIdent(t), testIdent(t)
	channelKey, _ := crypto.NewChannelKey()
	channelID := crypto.ChannelID(channelKey)
	keyID := crypto.KeyID(channelKey)

	type gotFrame struct {
		sender   string
		keyID    uint32
		kind     uint32
		targetID []byte
		body     string
	}
	var got []gotFrame
	client := newTestClient(t, b, channelID, channelKey, keyID, func(sender string, kid, kind uint32, _ []byte, _ int64, targetID, body []byte) {
		got = append(got, gotFrame{sender: sender, keyID: kid, kind: kind, targetID: append([]byte(nil), targetID...), body: string(body)})
	})
	client.applyRoster([]*wiredpb.RosterMember{rosterEntry(a), rosterEntry(c)})

	aID, bID, cID := crypto.MemberID(a.Ed25519Pub), crypto.MemberID(b.Ed25519Pub), crypto.MemberID(c.Ed25519Pub)

	// A→B 单聊：DMKey 解密并回传 target_id=self。
	dm := buildData(t, a, b, channelID, channelKey, keyID, bID, kindDirectText, []byte("hi B"), false)
	client.deliverData(dm, false)
	if len(got) != 1 || got[0].kind != kindDirectText || got[0].body != "hi B" || !bytes.Equal(got[0].targetID, bID) {
		t.Fatalf("direct delivery = %+v", got)
	}
	if got[0].sender != hex.EncodeToString(aID) || got[0].keyID != keyID {
		t.Fatalf("direct frame meta = %+v", got[0])
	}

	// A→C（target 非本机）直接丢弃。
	toC := buildData(t, a, c, channelID, channelKey, keyID, cID, kindDirectText, []byte("hi C"), false)
	client.deliverData(toC, false)
	// 群密钥加密的单聊帧解不开。
	forgedGroup := buildData(t, a, b, channelID, channelKey, keyID, bID, kindDirectText, []byte("forged"), true)
	client.deliverData(forgedGroup, false)
	// 篡改密文后签名/AAD 失配，必须丢弃。
	tampered := buildData(t, a, b, channelID, channelKey, keyID, bID, kindDirectText, []byte("tamper"), false)
	tampered.Ciphertext = append([]byte(nil), tampered.Ciphertext...)
	tampered.Ciphertext[len(tampered.Ciphertext)-1] ^= 0x01
	client.deliverData(tampered, false)
	if len(got) != 1 {
		t.Fatalf("invalid direct frames must be dropped: %+v", got)
	}

	// 定向 READ（kind 8 + target_id + DMKey）应解密并带 targetID。
	read := buildData(t, a, b, channelID, channelKey, keyID, bID, wire.KindRead, []byte("read-payload-000"), false)
	client.deliverData(read, false)
	if len(got) != 2 || got[1].kind != wire.KindRead || got[1].body != "read-payload-000" || !bytes.Equal(got[1].targetID, bID) {
		t.Fatalf("targeted read delivery = %+v", got)
	}
	// 定向 READ 但用群密钥加密 → 丢弃。
	readGroup := buildData(t, a, b, channelID, channelKey, keyID, bID, wire.KindRead, []byte("read-group-key"), true)
	client.deliverData(readGroup, false)
	if len(got) != 2 {
		t.Fatalf("group-key targeted read must be dropped: %+v", got)
	}

	// 群聊 TEXT（无 target）仍走 MsgKey，回调 targetID 为空。
	group := buildData(t, a, b, channelID, channelKey, keyID, nil, wire.KindText, []byte("hello group"), true)
	client.deliverData(group, false)
	if len(got) != 3 || got[2].kind != wire.KindText || got[2].body != "hello group" || len(got[2].targetID) != 0 {
		t.Fatalf("group delivery = %+v", got)
	}
	// 非白名单 kind（TEXT）携带 target_id 必须丢弃。
	badGroup := buildData(t, a, b, channelID, channelKey, keyID, bID, wire.KindText, []byte("bad target"), true)
	client.deliverData(badGroup, false)
	if len(got) != 3 {
		t.Fatalf("group frame with target must be dropped: %+v", got)
	}
}

func TestDeliverDirectQueuesUntilRosterHasPubKeys(t *testing.T) {
	a, b := testIdent(t), testIdent(t)
	channelKey, _ := crypto.NewChannelKey()
	channelID := crypto.ChannelID(channelKey)
	keyID := crypto.KeyID(channelKey)
	bID := crypto.MemberID(b.Ed25519Pub)

	var got int
	var lastTarget []byte
	client := newTestClient(t, b, channelID, channelKey, keyID, func(_ string, _ uint32, _ uint32, _ []byte, _ int64, targetID, _ []byte) {
		got++
		lastTarget = append([]byte(nil), targetID...)
	})

	dm := buildData(t, a, b, channelID, channelKey, keyID, bID, kindDirectText, []byte("queued"), false)

	// 1) 公钥完全未知：缓冲并请求 roster。
	client.deliverData(dm, true)
	if got != 0 || len(client.pending) != 1 {
		t.Fatalf("unknown sender should queue: got=%d pending=%d", got, len(client.pending))
	}
	// 2) roster 仅有 Ed25519 公钥（缺 X25519）：DM 仍需等待 X 公钥。
	client.applyRoster([]*wiredpb.RosterMember{{
		MemberId:   crypto.MemberID(a.Ed25519Pub),
		Ed25519Pub: append([]byte(nil), a.Ed25519Pub...),
		Status:     wire.PresenceOnline,
	}})
	client.flushPending()
	if got != 0 {
		t.Fatalf("missing x25519pub must not deliver DM: got=%d", got)
	}
	// 3) 重新投递（allowQueue）→ 检验签名通过但缺 PubX 时进入缓冲。
	client.deliverData(dm, true)
	if got != 0 || len(client.pending) != 1 {
		t.Fatalf("missing pubx should queue: got=%d pending=%d", got, len(client.pending))
	}
	// 4) roster 补齐 X25519 公钥后 flush 成功。
	client.applyRoster([]*wiredpb.RosterMember{rosterEntry(a)})
	client.flushPending()
	if got != 1 || !bytes.Equal(lastTarget, bID) {
		t.Fatalf("after roster pubx should deliver: got=%d target=%x", got, lastTarget)
	}
	if len(client.pending) != 0 {
		t.Fatalf("pending should be drained: %d", len(client.pending))
	}
}

func TestApplyRosterRejectsInvalidBindingAndKindWhitelist(t *testing.T) {
	a, b := testIdent(t), testIdent(t)
	channelKey, _ := crypto.NewChannelKey()
	channelID := crypto.ChannelID(channelKey)
	client := newTestClient(t, b, channelID, channelKey, 1, nil)

	// 伪造绑定：memberID 与 Ed25519Pub 不匹配 → 不写入 pubs/pubsX。
	bad := &wiredpb.RosterMember{
		MemberId:   []byte{1, 2, 3, 4, 5, 6, 7, 8},
		Ed25519Pub: append([]byte(nil), a.Ed25519Pub...),
		X25519Pub:  append([]byte(nil), a.X25519Pub...),
	}
	client.applyRoster([]*wiredpb.RosterMember{bad})
	if len(client.pubs) != 0 || len(client.pubsX) != 0 {
		t.Fatalf("invalid roster binding must be ignored: pubs=%d pubsX=%d", len(client.pubs), len(client.pubsX))
	}
	client.applyRoster([]*wiredpb.RosterMember{rosterEntry(a)})
	if len(client.pubs) != 1 || len(client.pubsX) != 1 {
		t.Fatal("valid roster binding should be stored")
	}

	if !validKind(wire.KindText) || !validKind(kindDirectText) || validKind(kindDirectText+1) {
		t.Fatal("validKind range mismatch")
	}
	if !targetAllowed(kindDirectText) || !targetAllowed(wire.KindRead) || targetAllowed(wire.KindText) {
		t.Fatal("targetAllowed whitelist mismatch")
	}
}
