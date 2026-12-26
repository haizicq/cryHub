package transfer

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"lukechampine.com/blake3"

	"cryhub/shared/crypto"
)

// 本地 blob 布局（docs/02 §8.1 + docs/04 §5）：
//
//	header(135) ‖ chunk_0 ‖ chunk_1 ‖ … ‖ chunk_{n-1}
//
// 除末块外每块密文固定 ChunkStride 字节，因此第 i 块偏移可 O(1) 计算，
// 支持随机落位与「以位图为唯一真源」的断点续传。末块长度 = 剩余明文 + 16B tag。
const blobHeaderBytes = int64(crypto.BlobHeaderBytes)

// BlobPaths 返回 (part, bin) 路径：files/<前2位hex>/<fileIDhex>.bin[.part]。
func BlobPaths(dir string, fileID [16]byte) (part, final string) {
	hexID := fmt.Sprintf("%x", fileID[:])
	sub := filepath.Join(dir, hexID[:2])
	return filepath.Join(sub, hexID+".bin.part"), filepath.Join(sub, hexID+".bin")
}

// Blob 是一个可随机写的本地加密 blob。
type Blob struct {
	f       *os.File
	part    string
	final   string
	fileID  [16]byte
	chunks  uint32
	size    int64
	prefix  [16]byte
	dek     []byte
	blobKey []byte
	resumed bool
	closed  bool
}

// BlobOptions 创建/恢复 blob 的参数。
type BlobOptions struct {
	Dir       string
	FileID    [16]byte
	PlainSize int64
	BLAKE3    [32]byte
	BlobKey   []byte
	// DEK 为 32 字节文件密钥；Resume=true 时忽略（从头部解包）。
	DEK []byte
	// Resume=true 且 .part 存在时按已有头部续写。
	Resume bool
}

// CreateBlob 新建（或续写）.part，写入 blob 头。不产生任何明文文件。
func CreateBlob(opt BlobOptions) (*Blob, error) {
	if len(opt.BlobKey) != 32 {
		return nil, crypto.ErrInvalidKey
	}
	if opt.PlainSize < 0 {
		return nil, crypto.ErrInvalidInput
	}
	chunks := uint32(0)
	if opt.PlainSize > 0 {
		chunks = uint32((opt.PlainSize + ChunkSize - 1) / ChunkSize)
	}
	part, final := BlobPaths(opt.Dir, opt.FileID)
	if err := os.MkdirAll(filepath.Dir(part), 0o700); err != nil {
		return nil, err
	}
	b := &Blob{part: part, final: final, fileID: opt.FileID, chunks: chunks, size: opt.PlainSize, blobKey: append([]byte(nil), opt.BlobKey...)}

	if opt.Resume {
		if err := b.openExisting(); err == nil {
			b.resumed = true
			return b, nil
		} else if !os.IsNotExist(err) {
			// .part 存在但头部不匹配/损坏：只能重建，调用方必须同步清空位图。
			_ = os.Remove(part)
		}
	}
	f, err := os.OpenFile(part, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	b.f = f
	if _, err := rand.Read(b.prefix[:]); err != nil {
		f.Close()
		return nil, err
	}
	dek := opt.DEK
	if len(dek) != 32 {
		dek = make([]byte, 32)
		if _, err := rand.Read(dek); err != nil {
			f.Close()
			return nil, err
		}
	}
	b.dek = append([]byte(nil), dek...)
	hdr, err := crypto.NewBlobHeader(opt.FileID, uint64(opt.PlainSize), opt.BLAKE3[:])
	if err != nil {
		f.Close()
		return nil, err
	}
	hdr.NoncePrefix = b.prefix
	wrapped, err := crypto.WrapDEK(b.blobKey, b.dek, opt.FileID[:])
	if err != nil {
		f.Close()
		return nil, err
	}
	hdr.WrappedDEK = wrapped
	if _, err := f.WriteAt(hdr.Marshal(), 0); err != nil {
		f.Close()
		return nil, err
	}
	b.prefix = hdr.NoncePrefix
	return b, nil
}

func (b *Blob) openExisting() error {
	f, err := os.OpenFile(b.part, os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	hdrBytes := make([]byte, crypto.BlobHeaderBytes)
	if _, err := io.ReadFull(f, hdrBytes); err != nil {
		f.Close()
		return err
	}
	hdr, err := crypto.ParseBlobHeader(hdrBytes)
	if err != nil {
		f.Close()
		return err
	}
	if hdr.FileID != b.fileID || hdr.PlainSize != uint64(b.size) {
		f.Close()
		return errors.New("transfer: blob header does not match offer")
	}
	dek, err := crypto.UnwrapDEK(b.blobKey, hdr.WrappedDEK, hdr.FileID[:])
	if err != nil {
		f.Close()
		return err
	}
	b.f = f
	b.dek = dek
	b.prefix = hdr.NoncePrefix
	return nil
}

// Resumed 报告本次是续写既有 .part（位图可信）还是新建。
func (b *Blob) Resumed() bool { return b.resumed }

// DEK 返回本地 blob 的 DEK 副本（调用方负责清零）。
func (b *Blob) DEK() []byte { return append([]byte(nil), b.dek...) }

// Header 返回已写入的头（用于落盘后校验）。
func (b *Blob) Header() (*crypto.BlobHeader, error) {
	buf := make([]byte, crypto.BlobHeaderBytes)
	if _, err := b.f.ReadAt(buf, 0); err != nil {
		return nil, err
	}
	return crypto.ParseBlobHeader(buf)
}

// ChunkPlainLen 返回第 index 块的明文长度。
func (b *Blob) ChunkPlainLen(index uint32) int {
	if b.size <= 0 {
		return 0
	}
	off := int64(index) * ChunkSize
	rest := b.size - off
	if rest <= 0 {
		return 0
	}
	if rest > ChunkSize {
		return ChunkSize
	}
	return int(rest)
}

// ChunkOffset 返回第 index 块在文件中的偏移。
func (b *Blob) ChunkOffset(index uint32) int64 {
	return blobHeaderBytes + int64(index)*ChunkStride
}

// WriteChunk 用本地 BlobKey 包裹的 DEK 重加密一块并落位（调用方传入明文块，长度必须匹配）。
func (b *Blob) WriteChunk(index uint32, plain []byte) error {
	if index >= b.chunks {
		return fmt.Errorf("%w: chunk index out of range", crypto.ErrInvalidInput)
	}
	if want := b.ChunkPlainLen(index); len(plain) != want {
		return fmt.Errorf("%w: chunk %d length %d != %d", crypto.ErrInvalidInput, index, len(plain), want)
	}
	nonce := crypto.ChunkNonce(b.prefix[:], uint64(index))
	aad := crypto.BlobChunkAAD(b.fileID[:], uint64(index), b.chunks)
	ct, err := crypto.SealWithNonce(b.dek, nonce, plain, aad)
	if err != nil {
		return err
	}
	_, err = b.f.WriteAt(ct, b.ChunkOffset(index))
	return err
}

// Sync 把已写入的块刷盘；调用方必须在成功后才更新位图。
func (b *Blob) Sync() error { return b.f.Sync() }

// ReadChunkPlain 读出第 index 块明文（用于转发/导出；不缓存明文）。
func (b *Blob) ReadChunkPlain(index uint32, dst []byte) (int, error) {
	if index >= b.chunks {
		return 0, crypto.ErrInvalidInput
	}
	want := b.ChunkPlainLen(index)
	if len(dst) < want {
		return 0, ErrChunkMismatch
	}
	ct := make([]byte, want+ChunkOverhead)
	if _, err := b.f.ReadAt(ct, b.ChunkOffset(index)); err != nil {
		return 0, err
	}
	nonce := crypto.ChunkNonce(b.prefix[:], uint64(index))
	aad := crypto.BlobChunkAAD(b.fileID[:], uint64(index), b.chunks)
	pt, err := crypto.OpenWithNonce(b.dek, nonce, ct, aad)
	if err != nil || len(pt) != want {
		return 0, ErrChunkMismatch
	}
	copy(dst, pt)
	crypto.Zero(pt)
	return want, nil
}

// ErrChunkMismatch 表示本地 blob 中的块解密/长度不符。
var ErrChunkMismatch = errors.New("transfer: blob chunk mismatch")

// Verify 顺序读取全部块、校验整体 BLAKE3，并可选把明文写入 dest。
// 返回明文总字节数。解密失败或哈希不符返回错误。
func (b *Blob) Verify(dest io.Writer) (int64, [32]byte, error) {
	var sum [32]byte
	h := blake3.New(32, nil)
	var total int64
	for i := uint32(0); i < b.chunks; i++ {
		want := b.ChunkPlainLen(i)
		ct := make([]byte, want+ChunkOverhead)
		if _, err := b.f.ReadAt(ct, b.ChunkOffset(i)); err != nil {
			return total, sum, err
		}
		nonce := crypto.ChunkNonce(b.prefix[:], uint64(i))
		aad := crypto.BlobChunkAAD(b.fileID[:], uint64(i), b.chunks)
		pt, err := crypto.OpenWithNonce(b.dek, nonce, ct, aad)
		if err != nil || len(pt) != want {
			return total, sum, ErrChunkMismatch
		}
		_, _ = h.Write(pt)
		if dest != nil {
			if _, err := dest.Write(pt); err != nil {
				crypto.Zero(pt)
				return total, sum, err
			}
		}
		total += int64(len(pt))
		crypto.Zero(pt)
	}
	copy(sum[:], h.Sum(nil))
	return total, sum, nil
}

// Finish 刷盘、关闭并把 .part 原子重命名为 .bin。
func (b *Blob) Finish() (string, error) {
	if b.closed {
		return b.final, nil
	}
	if err := b.f.Sync(); err != nil {
		b.f.Close()
		return "", err
	}
	if err := b.f.Close(); err != nil {
		return "", err
	}
	b.closed = true
	crypto.Zero(b.dek)
	if err := os.Rename(b.part, b.final); err != nil {
		// Windows 下目标存在时 Rename 失败：先删除再重命名。
		_ = os.Remove(b.final)
		if err2 := os.Rename(b.part, b.final); err2 != nil {
			return "", err2
		}
	}
	syncDir(filepath.Dir(b.final))
	return b.final, nil
}

// Close 关闭句柄（不重命名，保留 .part 以便续传）。
func (b *Blob) Close() error {
	if b == nil || b.closed {
		return nil
	}
	b.closed = true
	crypto.Zero(b.dek)
	return b.f.Close()
}

// Discard 关闭并删除 .part（取消/校验失败全量重传）。
func (b *Blob) Discard() error {
	if b == nil {
		return nil
	}
	if !b.closed {
		b.closed = true
		crypto.Zero(b.dek)
		_ = b.f.Close()
	}
	return os.Remove(b.part)
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Sync()
}

// OpenBlob 打开已完成的 .bin（或 .part）用于读取/导出。
func OpenBlob(path string, blobKey []byte) (*Blob, error) {
	if len(blobKey) != 32 {
		return nil, crypto.ErrInvalidKey
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	hdrBytes := make([]byte, crypto.BlobHeaderBytes)
	if _, err := io.ReadFull(f, hdrBytes); err != nil {
		f.Close()
		return nil, err
	}
	hdr, err := crypto.ParseBlobHeader(hdrBytes)
	if err != nil {
		f.Close()
		return nil, err
	}
	dek, err := crypto.UnwrapDEK(blobKey, hdr.WrappedDEK, hdr.FileID[:])
	if err != nil {
		f.Close()
		return nil, err
	}
	chunks := uint32(0)
	if hdr.PlainSize > 0 {
		chunks = uint32((hdr.PlainSize + ChunkSize - 1) / ChunkSize)
	}
	return &Blob{
		f: f, part: path, final: path, fileID: hdr.FileID, chunks: chunks,
		size: int64(hdr.PlainSize), prefix: hdr.NoncePrefix, dek: dek,
		blobKey: append([]byte(nil), blobKey...),
	}, nil
}

// Export 把本地 blob 解密后流式写入 dest（SaveAs 专用；不创建明文临时文件）。
func Export(blobPath string, blobKey []byte, dest string) (int64, error) {
	b, err := OpenBlob(blobPath, blobKey)
	if err != nil {
		return 0, err
	}
	defer b.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, _, err := b.Verify(f)
	if err != nil {
		f.Close()
		return n, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return n, err
	}
	return n, f.Close()
}
