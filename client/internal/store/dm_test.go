package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestDMMessagesUnreadAndConversationFilters(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "store.db"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pk, err := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "dm", Role: 1, KeyID: 1})
	if err != nil {
		t.Fatal(err)
	}
	mkID := func(b byte) []byte {
		id := make([]byte, 16)
		id[15] = b
		return id
	}
	group := Message{MsgID: mkID(1), SenderID: "0000000000000001", KeyID: 1, Kind: 1, TS: 100, Body: []byte("group")}
	dmOut := Message{MsgID: mkID(2), SenderID: "self", PeerID: "0000000000000002", KeyID: 1, Kind: 12, TS: 200, Body: []byte("dm-out")}
	dmIn := Message{MsgID: mkID(3), SenderID: "0000000000000002", PeerID: "0000000000000002", KeyID: 1, Kind: 12, TS: 300, Body: []byte("dm-in")}
	otherDM := Message{MsgID: mkID(4), SenderID: "0000000000000003", PeerID: "0000000000000003", KeyID: 1, Kind: 12, TS: 400, Body: []byte("other")}
	for _, m := range []Message{group, dmOut, dmIn, otherDM} {
		if err := s.InsertMessage(pk, m); err != nil {
			t.Fatal(err)
		}
	}
	// 群历史只含 peer_id=''。
	groupList, err := s.ListMessages(pk, 10)
	if err != nil || len(groupList) != 1 || string(groupList[0].Body) != "group" || groupList[0].PeerID != "" {
		t.Fatalf("group list = %+v err=%v", groupList, err)
	}
	// 单聊会话隔离。
	dmList, err := s.ListDMMessages(pk, "0000000000000002", 10)
	if err != nil || len(dmList) != 2 || string(dmList[0].Body) != "dm-in" || dmList[0].PeerID != "0000000000000002" {
		t.Fatalf("dm list = %+v err=%v", dmList, err)
	}
	before, err := s.ListDMMessagesBefore(pk, "0000000000000002", mkID(3), 10)
	if err != nil || len(before) != 1 || string(before[0].Body) != "dm-out" {
		t.Fatalf("dm before = %+v err=%v", before, err)
	}
	if _, err := s.ListDMMessagesBefore(pk, "0000000000000002", mkID(1), 10); err != nil {
		t.Fatalf("group cursor must not match dm conversation: %v", err)
	}
	// peer 查询与会话判定。
	if peer, err := s.GetMessagePeer(pk, mkID(1)); err != nil || peer != "" {
		t.Fatalf("group peer = %q err=%v", peer, err)
	}
	if peer, err := s.GetMessagePeer(pk, mkID(3)); err != nil || peer != "0000000000000002" {
		t.Fatalf("dm peer = %q err=%v", peer, err)
	}
	if ok, err := s.MessageInConversation(pk, "0000000000000002", mkID(2)); err != nil || !ok {
		t.Fatalf("dm conversation should contain outbound: %v %v", ok, err)
	}
	if ok, _ := s.MessageInConversation(pk, "0000000000000002", mkID(1)); ok {
		t.Fatal("group message must not match dm conversation")
	}
	if ok, _ := s.MessageInConversation(pk, "0000000000000003", mkID(2)); ok {
		t.Fatal("other conversation must not match")
	}

	// DM 未读独立计数与清零。
	if err := s.IncrementDMUnread(pk, "0000000000000002"); err != nil {
		t.Fatal(err)
	}
	if err := s.IncrementDMUnread(pk, "0000000000000002"); err != nil {
		t.Fatal(err)
	}
	if err := s.IncrementDMUnread(pk, "0000000000000003"); err != nil {
		t.Fatal(err)
	}
	if n := s.DMUnread(pk, "0000000000000002"); n != 2 {
		t.Fatalf("dm unread = %d, want 2", n)
	}
	if n := s.TotalDMUnread(pk); n != 3 {
		t.Fatalf("total dm unread = %d, want 3", n)
	}
	if err := s.ClearDMUnread(pk, "0000000000000002", 12345); err != nil {
		t.Fatal(err)
	}
	if n := s.DMUnread(pk, "0000000000000002"); n != 0 {
		t.Fatalf("dm unread after clear = %d", n)
	}
	if n := s.TotalDMUnread(pk); n != 1 {
		t.Fatalf("total dm unread after clear = %d", n)
	}
	if err := s.IncrementChannelUnread(pk); err != nil {
		t.Fatal(err)
	}
	if ch, _ := s.GetChannel("ABCDEFGH12345678"); ch.Unread != 1 {
		t.Fatalf("channel unread = %d", ch.Unread)
	}
	if err := s.ClearChannelUnread(pk); err != nil {
		t.Fatal(err)
	}
	// 删除信道同时清理 dm_unread。
	if err := s.DeleteChannel("ABCDEFGH12345678"); err != nil {
		t.Fatal(err)
	}
	if n := s.TotalDMUnread(pk); n != 0 {
		t.Fatalf("dm unread should be deleted with channel: %d", n)
	}
}

func TestOldStoreMigrationAddsPeerIDColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// 旧版 messages 表没有 peer_id 列。
	if _, err := db.Exec(`CREATE TABLE messages (
		id INTEGER PRIMARY KEY,
		channel_pk INTEGER NOT NULL,
		msg_id BLOB NOT NULL,
		sender_id TEXT NOT NULL,
		key_id INTEGER NOT NULL,
		kind INTEGER NOT NULL,
		ts INTEGER NOT NULL,
		body_ct BLOB NOT NULL,
		meta_ct BLOB,
		state INTEGER NOT NULL DEFAULT 0,
		UNIQUE (channel_pk, msg_id)
	)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(path, testKey())
	if err != nil {
		t.Fatalf("open old store: %v", err)
	}
	defer s.Close()
	pk, err := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "old", KeyID: 1})
	if err != nil {
		t.Fatal(err)
	}
	oldRow := Message{MsgID: make([]byte, 16), SenderID: "a", KeyID: 1, Kind: 1, TS: 1, Body: []byte("legacy")}
	if err := s.InsertMessage(pk, oldRow); err != nil {
		t.Fatalf("insert after migration: %v", err)
	}
	// 旧行默认 peer_id=''，按群消息读取；DM 查询不包含旧行。
	list, err := s.ListMessages(pk, 10)
	if err != nil || len(list) != 1 || list[0].PeerID != "" {
		t.Fatalf("legacy list = %+v err=%v", list, err)
	}
	if dm, err := s.ListDMMessages(pk, "0000000000000002", 10); err != nil || len(dm) != 0 {
		t.Fatalf("legacy dm list = %+v err=%v", dm, err)
	}
}
