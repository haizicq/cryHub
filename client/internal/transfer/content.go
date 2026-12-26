package transfer

import (
	"errors"
	"io"
	"os"

	"cryhub/client/internal/store"
)

// Content 是一份可逐块读取的明文内容源，供「转发到其他信道」使用：
// 源可以是已完成入站 blob（本地密钥解密）或出站源文件；转发时逐块解密→目标信道重加密发送，
// 不落任何明文临时文件。Content 由 OpenContent 构造，所有权随 SendContent 转移。
type Content struct {
	Name   string
	Size   int64
	BLAKE3 [32]byte
	// Thumbnail 是可选图片缩略图（JPEG），随 OFFER 快速下发。
	Thumbnail []byte
	src       source
}

type source interface {
	ReadChunk(index uint32, dst []byte) (int, error)
	Close() error
}

// ReadChunk 读取第 index 块明文到 dst（长度须等于该块明文长度）。
func (c *Content) ReadChunk(index uint32, dst []byte) (int, error) {
	if c == nil || c.src == nil {
		return 0, errors.New("transfer: content closed")
	}
	return c.src.ReadChunk(index, dst)
}

// Close 释放底层句柄（幂等）。
func (c *Content) Close() error {
	if c == nil || c.src == nil {
		return nil
	}
	err := c.src.Close()
	c.src = nil
	return err
}

type fileSource struct {
	f      *os.File
	closed bool
}

func (s *fileSource) ReadChunk(index uint32, dst []byte) (int, error) {
	n, err := s.f.ReadAt(dst, int64(index)*ChunkSize)
	if err != nil && !(errors.Is(err, io.EOF) && n > 0) {
		return n, err
	}
	return n, nil
}

func (s *fileSource) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.f.Close()
}

type blobSource struct {
	b      *Blob
	closed bool
}

func (s *blobSource) ReadChunk(index uint32, dst []byte) (int, error) {
	return s.b.ReadChunkPlain(index, dst)
}

func (s *blobSource) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.b.Close()
}

// OpenContent 打开一条已完成传输的内容源（入站 blob 或出站源文件）。
// 仅允许 state=done 的记录；跨信道转发时由目标 Manager 的 SendContent 消费。
func (m *Manager) OpenContent(transferID string) (*Content, error) {
	m.mu.Lock()
	var rec *store.FileRecord
	if it := m.in[transferID]; it != nil && it.state == StateDone {
		r := it.rec
		rec = &r
	}
	if o := m.out[transferID]; o != nil && o.state == StateDone {
		r := o.rec
		rec = &r
	}
	m.mu.Unlock()
	if rec == nil {
		if got := m.findRecord(mustFileID(transferID)); got != nil && got.State == store.FileStateDone {
			rec = got
		}
	}
	if rec == nil {
		return nil, errContentNotFound
	}
	var sum [32]byte
	copy(sum[:], rec.BLAKE3)
	if rec.Dir == store.DirOut {
		f, err := os.Open(rec.BlobPath)
		if err != nil {
			return nil, err
		}
		return &Content{Name: rec.Name, Size: rec.Size, BLAKE3: sum, src: &fileSource{f: f}}, nil
	}
	b, err := OpenBlob(rec.BlobPath, m.cfg.BlobKey)
	if err != nil {
		return nil, err
	}
	return &Content{Name: rec.Name, Size: rec.Size, BLAKE3: sum, src: &blobSource{b: b}}, nil
}

var errContentNotFound = errors.New("transfer: completed content not found")
