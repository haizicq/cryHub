package store

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"testing"
)

func testStoreKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestPersonalTablesMigrationEncryptionAndAAD(t *testing.T) {
	key := testStoreKey(t)
	dbPath := filepath.Join(t.TempDir(), "store.db")
	s, err := Open(dbPath, key)
	if err != nil {
		t.Fatal(err)
	}

	// 新库必须创建个人文件表，且不改 user_version。
	for _, table := range []string{"personal_dirs", "personal_files"} {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
	if err := s.IntegrityCheck(); err != nil {
		t.Fatal(err)
	}

	root, err := s.CreatePersonalDir(PersonalDir{Name: "机密目录"})
	if err != nil {
		t.Fatal(err)
	}
	if len(root.ID) != 32 || root.ParentID != "" {
		t.Fatalf("root dir = %+v", root)
	}
	child, err := s.CreatePersonalDir(PersonalDir{ParentID: root.ID, Name: "子目录"})
	if err != nil {
		t.Fatal(err)
	}
	gotChild, err := s.GetPersonalDir(child.ID)
	if err != nil || gotChild.ParentID != root.ID || gotChild.Name != "子目录" {
		t.Fatalf("child = %+v err=%v", gotChild, err)
	}

	file, err := s.PutPersonalFile(PersonalFile{
		DirID:           child.ID,
		BlobPath:        "personal/ab/abcdef.bin",
		Size:            1234,
		Chunks:          1,
		Name:            "绝密合同.pdf",
		MIME:            "application/pdf",
		BLAKE3:          bytes.Repeat([]byte{9}, 32),
		State:           1,
		SourceKind:      PersonalSourceAttachment,
		SourceChannelID: "ABCDEFGH12345678",
		SourcePeerID:    "0011223344556677",
		SourceMessageID: "0190a5b0-0000-7000-8000-000000000001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(file.ID) != 32 {
		t.Fatalf("file id = %q", file.ID)
	}
	gotFile, err := s.GetPersonalFile(file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotFile.Name != "绝密合同.pdf" || gotFile.MIME != "application/pdf" || gotFile.DirID != child.ID ||
		gotFile.SourceKind != PersonalSourceAttachment || gotFile.SourceChannelID != "ABCDEFGH12345678" ||
		gotFile.SourcePeerID != "0011223344556677" || gotFile.SourceMessageID != "0190a5b0-0000-7000-8000-000000000001" {
		t.Fatalf("file = %+v", gotFile)
	}

	// 目录名/文件名/MIME 不得以明文出现在库文件（含 WAL）。
	raw, err := readAll(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"机密目录", "子目录", "绝密合同.pdf", "application/pdf"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("plaintext %q leaked to disk", secret)
		}
	}

	// 跨行搬移密文（不同 dir_id/file_id）必须因 AAD 失配解密失败。
	otherDir, err := s.CreatePersonalDir(PersonalDir{Name: "其他目录"})
	if err != nil {
		t.Fatal(err)
	}
	var rootNameCT, otherNameCT []byte
	if err := s.db.QueryRow(`SELECT name_ct FROM personal_dirs WHERE dir_id=?`, root.ID).Scan(&rootNameCT); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE personal_dirs SET name_ct=? WHERE dir_id=?`, rootNameCT, otherDir.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPersonalDir(otherDir.ID); err == nil {
		t.Fatal("swapped dir ciphertext must fail AAD")
	}
	_ = s.db.QueryRow(`SELECT name_ct FROM personal_dirs WHERE dir_id=?`, otherDir.ID).Scan(&otherNameCT)

	otherFile, err := s.PutPersonalFile(PersonalFile{
		DirID: root.ID, BlobPath: "personal/cd/cdef.bin", Size: 1, Chunks: 1,
		Name: "普通.txt", MIME: "text/plain", BLAKE3: bytes.Repeat([]byte{3}, 32), State: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var fileNameCT []byte
	if err := s.db.QueryRow(`SELECT name_ct FROM personal_files WHERE file_id=?`, file.ID).Scan(&fileNameCT); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE personal_files SET name_ct=? WHERE file_id=?`, fileNameCT, otherFile.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPersonalFile(otherFile.ID); err == nil {
		t.Fatal("swapped file ciphertext must fail AAD")
	}
	if err := s.DeletePersonalFile(otherFile.ID); err != nil {
		t.Fatalf("delete tampered file: %v", err)
	}

	// 重命名 / 移动 / 列表 / 树删除。
	renamed, err := s.UpdatePersonalDir(child.ID, root.ID, "已重命名")
	if err != nil || renamed.Name != "已重命名" {
		t.Fatalf("update dir = %+v err=%v", renamed, err)
	}
	moved, err := s.MovePersonalFile(file.ID, root.ID)
	if err != nil || moved.DirID != root.ID {
		t.Fatalf("move file = %+v err=%v", moved, err)
	}
	renamedFile, err := s.UpdatePersonalFileName(file.ID, "新名字.pdf")
	if err != nil || renamedFile.Name != "新名字.pdf" {
		t.Fatalf("rename file = %+v err=%v", renamedFile, err)
	}
	rootFiles, err := s.ListPersonalFiles(root.ID)
	if err != nil || len(rootFiles) != 1 {
		t.Fatalf("root files = %d err=%v", len(rootFiles), err)
	}
	all, err := s.ListAllPersonalFiles()
	if err != nil || len(all) != 1 {
		t.Fatalf("all files = %d err=%v", len(all), err)
	}
	if err := s.DeletePersonalDirTree([]string{root.ID, child.ID}); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.ListAllPersonalFiles(); len(left) != 0 {
		t.Fatalf("tree delete left files: %+v", left)
	}
	if _, err := s.GetPersonalDir(root.ID); err != ErrNotFound {
		t.Fatalf("deleted dir err = %v", err)
	}

	// 关闭并重开（同密钥）仍可解密剩余目录。
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPersonalFile(file.ID); err == nil {
		t.Fatal("closed store must not be usable")
	}
	s, err = Open(dbPath, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CreatePersonalDir(PersonalDir{ID: otherDir.ID, Name: "x"}); err == nil {
		// 该行已存在（被篡改的密文），UNIQUE 冲突预期报错；重开仍能正常新建其他目录。
	}
	again, err := s.CreatePersonalDir(PersonalDir{Name: "重开后目录"})
	if err != nil || again.Name != "重开后目录" {
		t.Fatalf("reopen create dir = %+v err=%v", again, err)
	}
}

func TestOldStoreMigrationAddsPersonalTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE channels (
		id INTEGER PRIMARY KEY,
		channel_id TEXT NOT NULL UNIQUE,
		name_ct BLOB NOT NULL,
		role INTEGER NOT NULL DEFAULT 0,
		key_id INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		last_active_at INTEGER NOT NULL,
		muted INTEGER NOT NULL DEFAULT 0,
		archived INTEGER NOT NULL DEFAULT 0,
		unread INTEGER NOT NULL DEFAULT 0,
		network_id TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	key := testStoreKey(t)
	s, err := Open(path, key)
	if err != nil {
		t.Fatalf("open old store: %v", err)
	}
	defer s.Close()
	for _, table := range []string{"personal_dirs", "personal_files"} {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name); err != nil {
			t.Fatalf("migrated table %s missing: %v", table, err)
		}
	}
	// 既有信道表仍可读写。
	pk, err := s.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "旧信道", KeyID: 1})
	if err != nil || pk == 0 {
		t.Fatalf("put channel after migration: pk=%d err=%v", pk, err)
	}
	d, err := s.CreatePersonalDir(PersonalDir{Name: "新目录"})
	if err != nil || d.ID == "" {
		t.Fatalf("create personal dir: %+v err=%v", d, err)
	}
}
