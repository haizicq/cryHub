package service

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"cryhub/client/internal/store"
)

func TestAllAttachmentsEmptyAndLocked(t *testing.T) {
	env := newTestEnv(t)
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	if _, err := tr.AllAttachments(); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked all attachments err = %v", err)
	}
	env.createVault(t)
	empty, err := tr.AllAttachments()
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty all attachments = %#v err=%v", empty, err)
	}
	env.core.Lock()
	if _, err := tr.AllAttachments(); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked after unlock err = %v", err)
	}
}

func TestAllAttachmentsAcrossChannelsAndDirectFieldsAndOrder(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	channels := NewChannels(env.core)
	ch1, err := channels.Create("信道甲")
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := channels.Create("信道乙")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewSystem(env.core).SetProfile("  阿明  "); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	bob := newTestIdentity(t)
	bobID := env.addMember(t, ch1.ID, bob)
	ch1Row, _ := env.core.st.GetChannel(ch1.ID)
	if err := env.core.st.PutMember(ch1Row.PK, store.Member{
		MemberID: bobID, PubEd: bob.Ed25519Pub, PubX: bob.X25519Pub, Alias: "小B",
	}); err != nil {
		t.Fatal(err)
	}
	ch2Row, _ := env.core.st.GetChannel(ch2.ID)

	// 群聊入站附件（带消息 ID）。
	groupFixture := insertInboundBlob(t, env, ch1Row.PK, bobID, "", "group.txt", []byte("group-data"), 100)
	groupRec := groupFixture.rec
	groupRec.MessageID = bytes.Repeat([]byte{0x01}, 16)
	if err := env.core.st.UpsertFile(groupRec); err != nil {
		t.Fatal(err)
	}
	// 单聊入站附件（带消息 ID）。
	dmFixture := insertInboundBlob(t, env, ch1Row.PK, bobID, bobID, "dm.md", []byte("# dm"), 150)
	dmRec := dmFixture.rec
	dmRec.MessageID = bytes.Repeat([]byte{0x02}, 16)
	if err := env.core.st.UpsertFile(dmRec); err != nil {
		t.Fatal(err)
	}
	// 信道乙群聊入站附件（无消息 ID）。
	ch2Fixture := insertInboundBlob(t, env, ch2Row.PK, "cccccccccccccccc", "", "other.png", []byte("PNG"), 200)
	// 信道甲出站附件。
	outID, _ := insertOutboundRecord(t, env, ch1Row.PK, "mine.pdf", []byte("%PDF"), 300)
	outRaw, err := hex.DecodeString(outID)
	if err != nil {
		t.Fatal(err)
	}
	outRec, err := env.core.st.GetFile(env.core.selfID, outRaw)
	if err != nil {
		t.Fatal(err)
	}
	outRec.MessageID = bytes.Repeat([]byte{0x03}, 16)
	if err := env.core.st.UpsertFile(*outRec); err != nil {
		t.Fatal(err)
	}

	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	items, err := tr.AllAttachments()
	if err != nil {
		t.Fatalf("all attachments: %v", err)
	}
	if len(items) != 4 {
		t.Fatalf("items = %d: %+v", len(items), items)
	}
	// createdAt DESC：out(300s*1000) > ch2(200*1000) > dm(150*1000) > group(100*1000)。
	wantIDs := []string{outID, hex.EncodeToString(ch2Fixture.fileID[:]), hex.EncodeToString(dmFixture.fileID[:]), hex.EncodeToString(groupFixture.fileID[:])}
	for i, want := range wantIDs {
		if items[i].ID != want {
			t.Fatalf("order[%d] = %s want %s (all=%+v)", i, items[i].ID, want, items)
		}
	}
	if keys := strings.Join(dtoKeys(t, items[0]), ","); keys != "channelId,channelName,conversation,createdAt,direction,encryption,file,id,messageId,openable,peerId,peerName,previewKind,previewable,senderId,senderName,state" {
		t.Fatalf("GlobalAttachment keys = %s", keys)
	}

	// 出站项：自己昵称、群聊、messageId 带连字符、createdAt 毫秒。
	out := items[0]
	if out.ChannelID != ch1.ID || out.ChannelName != "信道甲" || out.Conversation != "group" ||
		out.PeerID != nil || out.PeerName != nil || out.Direction != "out" ||
		out.SenderID != env.core.selfID || out.SenderName != "阿明" || out.State != "done" ||
		out.MessageID != uuidString(outRec.MessageID) || out.CreatedAt != 300000 ||
		out.File.Name != "mine.pdf" || out.File.Size != int64(len("%PDF")) {
		t.Fatalf("out item = %+v", out)
	}

	// 信道乙群聊项（无关联消息）。
	ch2Item := items[1]
	if ch2Item.Conversation != "group" || ch2Item.PeerID != nil || ch2Item.PeerName != nil ||
		ch2Item.ChannelID != ch2.ID || ch2Item.ChannelName != "信道乙" || ch2Item.MessageID != "" ||
		ch2Item.CreatedAt != 200000 || ch2Item.Direction != "in" || ch2Item.PreviewKind != PreviewKindImage || !ch2Item.Previewable {
		t.Fatalf("ch2 item = %+v", ch2Item)
	}

	// 单聊项：peerId/peerName、conversation=direct。
	dm := items[2]
	if dm.Conversation != "direct" || dm.PeerID == nil || *dm.PeerID != bobID ||
		dm.PeerName == nil || *dm.PeerName != "小B" || dm.ChannelID != ch1.ID || dm.ChannelName != "信道甲" ||
		dm.MessageID != uuidString(dmRec.MessageID) || dm.CreatedAt != 150000 {
		t.Fatalf("dm item = %+v", dm)
	}
	if dm.SenderID != bobID || dm.SenderName != "小B" {
		t.Fatalf("dm sender = %+v", dm)
	}

	// 群聊项 senderName 为成员 alias，messageId 为带连字符 UUID，createdAt 毫秒。
	group := items[3]
	if group.Conversation != "group" || group.PeerID != nil || group.PeerName != nil ||
		group.SenderID != bobID || group.SenderName != "小B" ||
		group.MessageID != uuidString(groupRec.MessageID) || group.CreatedAt != 100000 ||
		group.Direction != "in" || group.File.Name != "group.txt" {
		t.Fatalf("group item = %+v", group)
	}
	if group.Encryption != (EncryptionState{Transport: "e2ee", AtRest: "encrypted", Preview: "plaintext-temp"}) {
		t.Fatalf("group encryption = %+v", group.Encryption)
	}
}
