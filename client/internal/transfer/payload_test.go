package transfer

import (
	"bytes"
	"testing"
)

func TestOfferRoundTrip(t *testing.T) {
	var id [16]byte
	for i := range id {
		id[i] = byte(i)
	}
	o := Offer{FileID: id, Name: "报告 2026.pdf", Size: 1234567, TotalChunks: 5, DEKMode: DEKModeChannelFileKey}
	for i := range o.BLAKE3 {
		o.BLAKE3[i] = byte(255 - i)
	}
	for i := range o.WrappedDEK {
		o.WrappedDEK[i] = byte(i * 3)
	}
	raw, err := o.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseOffer(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.FileID != o.FileID || got.Name != o.Name || got.Size != o.Size || got.TotalChunks != o.TotalChunks {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
	if got.BLAKE3 != o.BLAKE3 || got.WrappedDEK != o.WrappedDEK {
		t.Fatalf("hash/dek mismatch")
	}
}

func TestOfferValidate(t *testing.T) {
	o := &Offer{Size: 600 * 1024, TotalChunks: 3, DEKMode: DEKModeChannelFileKey, Name: "a.bin"}
	if err := o.Validate(0); err != nil {
		t.Fatalf("valid offer rejected: %v", err)
	}
	bad := *o
	bad.TotalChunks = 2
	if err := bad.Validate(0); err == nil {
		t.Fatalf("chunk count mismatch must be rejected")
	}
	tooBig := *o
	tooBig.Size = uint64(MaxFileBytes) + 1
	tooBig.TotalChunks = uint32((tooBig.Size + ChunkSize - 1) / ChunkSize)
	if err := tooBig.Validate(0); err == nil {
		t.Fatalf("oversize file must be rejected")
	}
	if _, err := ParseOffer([]byte("short")); err == nil {
		t.Fatalf("short payload must fail")
	}
}

func TestChunkRoundTrip(t *testing.T) {
	var id [16]byte
	id[0] = 7
	cipher := bytes.Repeat([]byte{0xAA}, 100)
	raw := MarshalChunk(id, 3, 9, cipher)
	gid, idx, total, got, err := ParseChunk(raw)
	if err != nil {
		t.Fatal(err)
	}
	if gid != id || idx != 3 || total != 9 || !bytes.Equal(got, cipher) {
		t.Fatalf("chunk mismatch")
	}
}

func TestCtrlRoundTrip(t *testing.T) {
	var id [16]byte
	id[1] = 9
	ranges := []Range{{Start: 2, End: 5}, {Start: 10, End: 12}}
	raw := MarshalCtrl(id, CtrlBitmap, ranges)
	c, err := ParseCtrl(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.FileID != id || c.Action != CtrlBitmap || len(c.Ranges) != 2 || c.Ranges[1] != (Range{10, 12}) {
		t.Fatalf("ctrl mismatch: %+v", c)
	}
	if _, err := ParseCtrl(raw[:20]); err == nil {
		t.Fatalf("truncated ctrl must fail")
	}
}
