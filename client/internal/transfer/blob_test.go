package transfer

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"lukechampine.com/blake3"
)

func testKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func testFileID(t *testing.T) [16]byte {
	t.Helper()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBlobRoundTripAndExport(t *testing.T) {
	dir := t.TempDir()
	blobKey := testKey(t)
	data := make([]byte, 600*1024+123)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := blake3.Sum256(data)
	fileID := testFileID(t)
	b, err := CreateBlob(BlobOptions{Dir: dir, FileID: fileID, PlainSize: int64(len(data)), BLAKE3: sum, BlobKey: blobKey})
	if err != nil {
		t.Fatal(err)
	}
	chunks := uint32((len(data) + ChunkSize - 1) / ChunkSize)
	for i := uint32(0); i < chunks; i++ {
		off := int(i) * ChunkSize
		end := off + ChunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := b.WriteChunk(i, data[off:end]); err != nil {
			t.Fatalf("write chunk %d: %v", i, err)
		}
	}
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	total, got, err := b.Verify(nil)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if total != int64(len(data)) || got != sum {
		t.Fatalf("verify total=%d sum ok=%v", total, got == sum)
	}
	final, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "out.bin")
	if _, err := Export(final, blobKey, dest); err != nil {
		t.Fatalf("export: %v", err)
	}
	out, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, data) {
		t.Fatalf("exported bytes differ")
	}
}

func TestBlobResumeAfterClose(t *testing.T) {
	dir := t.TempDir()
	blobKey := testKey(t)
	data := make([]byte, 4*ChunkSize+99)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := blake3.Sum256(data)
	fileID := testFileID(t)
	opts := BlobOptions{Dir: dir, FileID: fileID, PlainSize: int64(len(data)), BLAKE3: sum, BlobKey: blobKey}
	b, err := CreateBlob(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.WriteChunk(0, data[:ChunkSize]); err != nil {
		t.Fatal(err)
	}
	if err := b.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	opts.Resume = true
	b2, err := CreateBlob(opts)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !b2.Resumed() {
		t.Fatalf("expected resumed blob")
	}
	for i := uint32(1); i < 5; i++ {
		off := int(i) * ChunkSize
		end := off + ChunkSize
		if end > len(data) {
			end = len(data)
		}
		if err := b2.WriteChunk(i, data[off:end]); err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
	}
	total, got, err := b2.Verify(nil)
	if err != nil || total != int64(len(data)) || got != sum {
		t.Fatalf("verify after resume: total=%d err=%v", total, err)
	}
	if _, err := b2.Finish(); err != nil {
		t.Fatal(err)
	}
}

func TestBlobTamperDetected(t *testing.T) {
	dir := t.TempDir()
	blobKey := testKey(t)
	data := make([]byte, 2*ChunkSize)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	sum := blake3.Sum256(data)
	fileID := testFileID(t)
	b, err := CreateBlob(BlobOptions{Dir: dir, FileID: fileID, PlainSize: int64(len(data)), BLAKE3: sum, BlobKey: blobKey})
	if err != nil {
		t.Fatal(err)
	}
	for i := uint32(0); i < 2; i++ {
		if err := b.WriteChunk(i, data[int(i)*ChunkSize:(int(i)+1)*ChunkSize]); err != nil {
			t.Fatal(err)
		}
	}
	part := b.part
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	// 篡改第 0 块密文中的一个字节。
	f, err := os.OpenFile(part, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if _, err := f.ReadAt(one[:], blobHeaderBytes+20); err != nil {
		t.Fatal(err)
	}
	one[0] ^= 0xff
	if _, err := f.WriteAt(one[:], blobHeaderBytes+20); err != nil {
		t.Fatal(err)
	}
	f.Close()

	b2, err := CreateBlob(BlobOptions{Dir: dir, FileID: fileID, PlainSize: int64(len(data)), BLAKE3: sum, BlobKey: blobKey, Resume: true})
	if err != nil {
		t.Fatal(err)
	}
	defer b2.Close()
	if _, _, err := b2.Verify(nil); err == nil {
		t.Fatalf("tampered blob must fail verification")
	}
}

func TestBlobWrongKeyFails(t *testing.T) {
	dir := t.TempDir()
	blobKey := testKey(t)
	data := []byte("hello blob")
	sum := blake3.Sum256(data)
	fileID := testFileID(t)
	b, err := CreateBlob(BlobOptions{Dir: dir, FileID: fileID, PlainSize: int64(len(data)), BLAKE3: sum, BlobKey: blobKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.WriteChunk(0, data); err != nil {
		t.Fatal(err)
	}
	final, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBlob(final, testKey(t)); err == nil {
		t.Fatalf("wrong blob key must fail")
	}
}
