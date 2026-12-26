package transfer

import (
	"testing"
)

func TestBitmapSetCountRanges(t *testing.T) {
	bm := NewBitmap(20)
	if bm.Has(0) || bm.Count() != 0 {
		t.Fatalf("new bitmap should be empty")
	}
	for _, i := range []uint32{0, 1, 2, 9, 19} {
		bm.Set(i)
	}
	if bm.Count() != 5 {
		t.Fatalf("count = %d, want 5", bm.Count())
	}
	if bm.Complete(20) {
		t.Fatalf("should not be complete")
	}
	missing := bm.Missing(20)
	want := []Range{{3, 9}, {10, 19}}
	if len(missing) != len(want) {
		t.Fatalf("missing = %+v, want %+v", missing, want)
	}
	for i := range want {
		if missing[i] != want[i] {
			t.Fatalf("missing[%d] = %+v, want %+v", i, missing[i], want[i])
		}
	}
	bm.Clear(9)
	if bm.Has(9) {
		t.Fatalf("clear failed")
	}
}

func TestBitmapCompleteAndClone(t *testing.T) {
	bm := NewBitmap(10)
	for i := uint32(0); i < 10; i++ {
		bm.Set(i)
	}
	if !bm.Complete(10) {
		t.Fatalf("expected complete")
	}
	cp := bm.Clone()
	cp.Clear(0)
	if !bm.Has(0) {
		t.Fatalf("clone must not alias original")
	}
	if NewBitmap(0).Complete(0) != true {
		t.Fatalf("zero chunks is complete")
	}
}
