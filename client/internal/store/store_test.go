package store

import (
	"path/filepath"
	"testing"
)

func testKey() []byte {
	k := make([]byte, 32)
	for i := range k {
		k[i] = byte(i + 1)
	}
	return k
}

func TestChannelAndMessageRoundTrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "store.db"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	pk, err := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "研发信道", Role: 1, KeyID: 7})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.GetChannel("ABCDEFGH12345678")
	if err != nil || ch.Name != "研发信道" || ch.KeyID != 7 {
		t.Fatalf("get channel: %v %+v", err, ch)
	}

	key := make([]byte, 32)
	if err := s.PutChannelKey(pk, 7, key); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetChannelKey(pk, 7)
	if err != nil || len(got) != 32 {
		t.Fatalf("get key: %v", err)
	}

	m := Message{MsgID: make([]byte, 16), SenderID: "e8e8de1edcf70319", KeyID: 7, Kind: 1, TS: 1000, Body: []byte("secret"), State: 2}
	if err := s.InsertMessage(pk, m); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertMessage(pk, m); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(pk, 10)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("list: %v len=%d", err, len(msgs))
	}
	if string(msgs[0].Body) != "secret" {
		t.Fatalf("body = %q", msgs[0].Body)
	}
}

func TestRowSwapFails(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "store.db"), testKey())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pk, _ := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "n", KeyID: 1})
	m1 := Message{MsgID: make([]byte, 16), SenderID: "a", KeyID: 1, Kind: 1, TS: 1, Body: []byte("one")}
	m2 := m1
	m2.MsgID = make([]byte, 16)
	m2.MsgID[0] = 1
	m2.Body = []byte("two")
	if err := s.InsertMessage(pk, m1); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertMessage(pk, m2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE messages SET body_ct=(SELECT body_ct FROM messages WHERE msg_id=?) WHERE msg_id=?`, m2.MsgID, m1.MsgID); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.ListMessages(pk, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("row swap should drop the moved ciphertext, got %d", len(msgs))
	}
}
