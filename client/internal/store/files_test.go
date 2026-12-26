package store

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func readAll(base string) ([]byte, error) {
	var out []byte
	for _, p := range []string{base, base + "-wal"} {
		b, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		out = append(out, b...)
	}
	return out, nil
}

func TestFileRecordRoundTripAndEncryption(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "store.db")
	s, err := Open(dbPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var fileID [16]byte
	fileID[0] = 42
	rec := FileRecord{
		FileID: fileID, SenderID: "0011223344556677", PeerID: "8899aabbccddeeff", ChannelPK: 1,
		BlobPath: "/tmp/x.bin", Size: 300000, Chunks: 2,
		Bitmap: []byte{0x01}, State: FileStateReceiving, Dir: DirIn,
		Name: "机密报告.pdf", MIME: "application/pdf",
		BLAKE3: bytes.Repeat([]byte{7}, 32), MessageID: bytes.Repeat([]byte{3}, 16),
	}
	if err := s.UpsertFile(rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetFile(rec.SenderID, fileID[:])
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != rec.Name || got.MIME != rec.MIME || got.Size != rec.Size || got.Chunks != rec.Chunks || got.PeerID != rec.PeerID {
		t.Fatalf("mismatch: %+v", got)
	}
	if !bytes.Equal(got.Bitmap, rec.Bitmap) || !bytes.Equal(got.MessageID, rec.MessageID) {
		t.Fatalf("bitmap/message id mismatch")
	}

	// 文件名不得以明文出现在库文件（含 WAL）里。
	raw, err := readAll(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(rec.Name)) {
		t.Fatalf("file name leaked to plaintext on disk")
	}

	if err := s.UpdateFileProgress(rec.SenderID, fileID[:], []byte{0x03}, FileStateDone); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetFile(rec.SenderID, fileID[:])
	if err != nil {
		t.Fatal(err)
	}
	if got.State != FileStateDone || !bytes.Equal(got.Bitmap, []byte{0x03}) {
		t.Fatalf("progress update failed: %+v", got)
	}

	list, err := s.ListFiles(1)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %d, err=%v", len(list), err)
	}
	if err := s.DeleteFile(rec.SenderID, fileID[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetFile(rec.SenderID, fileID[:]); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := s.UpdateFileProgress(rec.SenderID, fileID[:], nil, 0); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound on update, got %v", err)
	}
}

func TestOldStoreMigrationAddsFilesPeerIDColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-files.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// 旧版 files 表没有 peer_id 列。
	if _, err := db.Exec(`CREATE TABLE files (
		id INTEGER PRIMARY KEY,
		file_id BLOB NOT NULL,
		sender_id TEXT NOT NULL,
		channel_pk INTEGER NOT NULL,
		blob_path TEXT NOT NULL,
		size INTEGER NOT NULL,
		chunks INTEGER NOT NULL,
		bitmap BLOB NOT NULL,
		state INTEGER NOT NULL,
		dir INTEGER NOT NULL,
		message_id BLOB,
		name_ct BLOB NOT NULL,
		mime_ct BLOB,
		blake3 BLOB,
		created_at INTEGER NOT NULL,
		UNIQUE (sender_id, file_id)
	)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := Open(path, testKey())
	if err != nil {
		t.Fatalf("open old store: %v", err)
	}
	defer s.Close()
	var fileID [16]byte
	fileID[0] = 7
	rec := FileRecord{
		FileID: fileID, SenderID: "0011223344556677", ChannelPK: 1,
		BlobPath: "/tmp/legacy.bin", Size: 1, Chunks: 1, Bitmap: []byte{1},
		Name: "legacy.txt", MIME: "text/plain",
	}
	if err := s.UpsertFile(rec); err != nil {
		t.Fatalf("insert after migration: %v", err)
	}
	got, err := s.GetFile(rec.SenderID, fileID[:])
	if err != nil || got.PeerID != "" {
		t.Fatalf("legacy file = %+v err=%v", got, err)
	}
	// 单聊记录写入后读取保持一致。
	rec.PeerID = "0011223344556677"
	if err := s.UpsertFile(rec); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetFile(rec.SenderID, fileID[:])
	if err != nil || got.PeerID != rec.PeerID {
		t.Fatalf("peer update = %+v err=%v", got, err)
	}
}
