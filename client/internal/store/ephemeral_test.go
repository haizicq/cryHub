package store

import (
	"bytes"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestEphemeralColumnsRoundTripAndBurnHelpers(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "store.db"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pk, err := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "群", KeyID: 1})
	if err != nil {
		t.Fatal(err)
	}
	mkID := func(b byte) []byte {
		id := make([]byte, 16)
		for i := range id {
			id[i] = b
		}
		return id
	}
	msg := func(b byte, ttl, state int, burnAt int64) Message {
		return Message{
			MsgID: mkID(b), SenderID: "sender", PeerID: "", KeyID: 1, Kind: 1, TS: 100 + int64(b), LocalTs: 200 + int64(b),
			Body: []byte("secret"), State: 0, TTLSec: ttl, BurnState: state, BurnAnchorTS: burnAt - int64(ttl)*1000, BurnAt: burnAt,
		}
	}
	due := msg(1, 5, BurnStateCounting, 1000)
	notDue := msg(2, 5, BurnStateCounting, 1001)
	already := msg(3, 5, BurnStateBurned, 500)
	normal := msg(4, 0, BurnStateNone, 0)
	for _, m := range []Message{due, notDue, already, normal} {
		if err := s.InsertMessage(pk, m); err != nil {
			t.Fatal(err)
		}
	}

	list, err := s.ListMessages(pk, 10)
	if err != nil || len(list) != 4 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	byID := map[byte]Message{}
	for _, m := range list {
		byID[m.MsgID[0]] = m
	}
	if got := byID[1]; got.TTLSec != 5 || got.BurnState != BurnStateCounting || got.BurnAt != 1000 || string(got.Body) != "secret" {
		t.Fatalf("roundtrip due = %+v", got)
	}
	if got := byID[4]; got.TTLSec != 0 || got.BurnState != BurnStateNone || got.BurnAt != 0 {
		t.Fatalf("roundtrip normal = %+v", got)
	}

	dueList, err := s.ListDueBurnMessages(1000, 10)
	if err != nil || len(dueList) != 1 || !bytes.Equal(dueList[0].MsgID, due.MsgID) || dueList[0].ChannelID != "ABCDEFGH12345678" {
		t.Fatalf("due at boundary = %+v err=%v", dueList, err)
	}
	if none, err := s.ListDueBurnMessages(999, 10); err != nil || len(none) != 0 {
		t.Fatalf("before boundary = %+v err=%v", none, err)
	}

	// outbox: 三种载荷格式均按 msgID 精确删除。
	payloads := [][]byte{
		append(append(append(append([]byte("CHOB1"), 0, 0, 0, 1), due.MsgID...), 0xAA), 0xBB),
		append(append(append(append([]byte("CHOB2"), 0, 0, 0, 1), due.MsgID...), bytes.Repeat([]byte{0xCC}, 8)...), 0xDD),
		append(append([]byte{}, due.MsgID...), 0xEE),
	}
	for _, p := range payloads {
		if err := s.AddOutbox(pk, p, 1, 100); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddOutbox(pk, append(append([]byte("CHOB1"), 0, 0, 0, 1), append(notDue.MsgID, 0xFF)...), 1, 100); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteOutboxByMsgID(pk, due.MsgID); err != nil {
		t.Fatal(err)
	}
	left, err := s.ListOutbox()
	if err != nil || len(left) != 1 {
		t.Fatalf("outbox after delete = %+v err=%v", left, err)
	}

	// 销毁：只命中 counting，正文变加密空串，TTL 保留。
	hit, err := s.MarkMessageBurned(pk, due.MsgID)
	if err != nil || !hit {
		t.Fatalf("burn hit=%v err=%v", hit, err)
	}
	got, err := s.GetMessage(pk, due.MsgID)
	if err != nil || got.BurnState != BurnStateBurned || got.TTLSec != 5 || len(got.Body) != 0 {
		t.Fatalf("burned row = %+v err=%v", got, err)
	}
	hit2, err := s.MarkMessageBurned(pk, due.MsgID)
	if err != nil || hit2 {
		t.Fatalf("second burn hit=%v err=%v", hit2, err)
	}
	// 非 counting 行不受影响。
	if hit, err := s.MarkMessageBurned(pk, normal.MsgID); err != nil || hit {
		t.Fatalf("normal hit=%v err=%v", hit, err)
	}
	if n, _ := s.ListDueBurnMessages(2000, 10); len(n) != 1 || !bytes.Equal(n[0].MsgID, notDue.MsgID) {
		t.Fatalf("due after burn = %+v", n)
	}
	if _, err := s.GetMessage(pk, mkID(99)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing get err = %v", err)
	}
}

func TestOldStoreMigrationAddsEphemeralColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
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
	for _, col := range []string{"ttl_sec", "burn_state", "burn_anchor_ts", "burn_at"} {
		ok, herr := s.hasColumn("messages", col)
		if herr != nil || !ok {
			t.Fatalf("column %s missing after migrate: %v", col, herr)
		}
	}
	pk, err := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "old", KeyID: 1})
	if err != nil {
		t.Fatal(err)
	}
	msgID := make([]byte, 16)
	msgID[0] = 9
	if err := s.InsertMessage(pk, Message{MsgID: msgID, SenderID: "a", KeyID: 1, Kind: 1, TS: 1, Body: []byte("legacy")}); err != nil {
		t.Fatalf("insert after migration: %v", err)
	}
	got, err := s.GetMessage(pk, msgID)
	if err != nil || got.TTLSec != 0 || got.BurnState != BurnStateNone || got.BurnAt != 0 || string(got.Body) != "legacy" {
		t.Fatalf("legacy row = %+v err=%v", got, err)
	}
}
