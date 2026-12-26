package transfer

// Bitmap 是接收方位图：bit i = 第 i 块已落盘并已持久化。
// 与 files.bitmap 列同构（docs/04-storage.md §5），崩溃后以它为唯一真源。
type Bitmap []byte

// NewBitmap 创建全零位图。
func NewBitmap(chunks uint32) Bitmap {
	if chunks == 0 {
		return Bitmap{}
	}
	return make(Bitmap, (chunks+7)/8)
}

// Set 标记第 i 块已收。
func (b Bitmap) Set(i uint32) {
	idx := int(i >> 3)
	if idx < 0 || idx >= len(b) {
		return
	}
	b[idx] |= 1 << (i & 7)
}

// Clear 取消第 i 块标记。
func (b Bitmap) Clear(i uint32) {
	idx := int(i >> 3)
	if idx < 0 || idx >= len(b) {
		return
	}
	b[idx] &^= 1 << (i & 7)
}

// Has 报告第 i 块是否已收。
func (b Bitmap) Has(i uint32) bool {
	idx := int(i >> 3)
	if idx < 0 || idx >= len(b) {
		return false
	}
	return b[idx]&(1<<(i&7)) != 0
}

// Count 返回已收块数。
func (b Bitmap) Count() int {
	n := 0
	for _, v := range b {
		for v != 0 {
			n += int(v & 1)
			v >>= 1
		}
	}
	return n
}

// Complete 报告 chunks 块是否全部已收。
func (b Bitmap) Complete(chunks uint32) bool {
	if chunks == 0 {
		return true
	}
	if len(b) < int((chunks+7)/8) {
		return false
	}
	full := int(chunks >> 3)
	for i := 0; i < full; i++ {
		if b[i] != 0xff {
			return false
		}
	}
	rem := chunks & 7
	if rem == 0 {
		return true
	}
	mask := byte(1<<rem) - 1
	return b[full]&mask == mask
}

// Clone 返回副本，避免调用方共享底层数组。
func (b Bitmap) Clone() Bitmap {
	if b == nil {
		return nil
	}
	out := make(Bitmap, len(b))
	copy(out, b)
	return out
}

// Range 是块区间 [Start, End)。
type Range struct {
	Start uint32
	End   uint32
}

// Missing 返回未收块区间。
func (b Bitmap) Missing(chunks uint32) []Range {
	return b.rangesFor(chunks, false)
}

// Received 返回已收块区间。
func (b Bitmap) Received(chunks uint32) []Range {
	return b.rangesFor(chunks, true)
}

func (b Bitmap) rangesFor(chunks uint32, want bool) []Range {
	var out []Range
	start := -1
	for i := uint32(0); i < chunks; i++ {
		has := b.Has(i)
		if has == want {
			if start < 0 {
				start = int(i)
			}
			continue
		}
		if start >= 0 {
			out = append(out, Range{Start: uint32(start), End: i})
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, Range{Start: uint32(start), End: chunks})
	}
	return out
}

// ApplyRanges 把区间标记为已收（用于恢复/测试）。
func (b Bitmap) ApplyRanges(ranges []Range, chunks uint32) {
	for _, r := range ranges {
		end := r.End
		if end > chunks {
			end = chunks
		}
		for i := r.Start; i < end; i++ {
			b.Set(i)
		}
	}
}
