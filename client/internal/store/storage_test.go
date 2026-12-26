package store

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestVacuumIntoProducesConsistentSnapshotAndRefusesExisting(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte{0x11}, 32)
	st, err := Open(filepath.Join(dir, "store.db"), key)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	chPK, err := st.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "快照频道", KeyID: 1})
	if err != nil {
		t.Fatalf("put channel: %v", err)
	}
	fileID := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	if err := st.UpsertFile(FileRecord{
		FileID: fileID, SenderID: "peer", ChannelPK: chPK,
		BlobPath: filepath.Join(dir, "files", "01", "x.bin"), Size: 9, Chunks: 1,
		State: FileStateDone, Dir: DirIn, Name: "a.txt", MIME: "application/octet-stream",
		BLAKE3: []byte{9}, CreatedAt: 123,
	}); err != nil {
		t.Fatalf("upsert file: %v", err)
	}
	snap := filepath.Join(dir, "snap.db")
	if err := st.VacuumInto(snap); err != nil {
		t.Fatalf("vacuum into: %v", err)
	}
	if err := st.VacuumInto(snap); err == nil {
		t.Fatal("vacuum into existing destination must fail")
	}

	cp, err := Open(snap, key)
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer cp.Close()
	if err := cp.IntegrityCheck(); err != nil {
		t.Fatalf("integrity: %v", err)
	}
	rec, err := cp.GetFile("peer", fileID[:])
	if err != nil || rec.Name != "a.txt" || rec.Size != 9 {
		t.Fatalf("snapshot record = %+v err=%v", rec, err)
	}
}

func TestRewriteInboundBlobPrefixOnlyTouchesInboundRecords(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte{0x22}, 32)
	st, err := Open(filepath.Join(dir, "store.db"), key)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	chPK, err := st.PutChannel(Channel{ID: "ABCDEFGH12345678", Name: "迁移频道", KeyID: 1})
	if err != nil {
		t.Fatalf("put channel: %v", err)
	}
	oldRoot := filepath.Join(dir, "old-files")
	newRoot := filepath.Join(dir, "new-files")

	inID := [16]byte{1}
	inPath := filepath.Join(oldRoot, "ab", "in.bin")
	outID := [16]byte{2}
	outPath := filepath.Join(dir, "user-source.pdf")
	otherInID := [16]byte{3}
	otherInPath := filepath.Join(dir, "elsewhere", "other.bin")

	for _, rec := range []FileRecord{
		{FileID: inID, SenderID: "peer", ChannelPK: chPK, BlobPath: inPath, State: FileStateDone, Dir: DirIn, Name: "in.txt", CreatedAt: 1},
		{FileID: outID, SenderID: "self", ChannelPK: chPK, BlobPath: outPath, State: FileStateDone, Dir: DirOut, Name: "out.pdf", CreatedAt: 2},
		{FileID: otherInID, SenderID: "peer", ChannelPK: chPK, BlobPath: otherInPath, State: FileStateDone, Dir: DirIn, Name: "other.txt", CreatedAt: 3},
	} {
		if err := st.UpsertFile(rec); err != nil {
			t.Fatalf("upsert %s: %v", rec.Name, err)
		}
	}
	changed, err := st.RewriteInboundBlobPrefix(oldRoot, newRoot)
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if changed != 1 {
		t.Fatalf("changed = %d, want 1", changed)
	}
	gotIn, err := st.GetFile("peer", inID[:])
	if err != nil {
		t.Fatalf("get inbound: %v", err)
	}
	wantIn := filepath.Join(newRoot, "ab", "in.bin")
	if gotIn.BlobPath != wantIn {
		t.Fatalf("inbound blob_path = %q, want %q", gotIn.BlobPath, wantIn)
	}
	gotOut, err := st.GetFile("self", outID[:])
	if err != nil {
		t.Fatalf("get outbound: %v", err)
	}
	if gotOut.BlobPath != outPath {
		t.Fatalf("outbound blob_path changed: %q", gotOut.BlobPath)
	}
	gotOther, err := st.GetFile("peer", otherInID[:])
	if err != nil {
		t.Fatalf("get other: %v", err)
	}
	if gotOther.BlobPath != otherInPath {
		t.Fatalf("unrelated inbound path changed: %q", gotOther.BlobPath)
	}
	// 幂等：再次按旧前缀改写应为 0 条。
	again, err := st.RewriteInboundBlobPrefix(oldRoot, newRoot)
	if err != nil || again != 0 {
		t.Fatalf("second rewrite = %d err=%v", again, err)
	}
}
