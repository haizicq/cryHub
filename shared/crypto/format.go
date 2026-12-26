package crypto

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Blob 格式常量（docs/02 §8.1）。
const (
	BlobMagic       = "CRYBLB1\x00" // 文档写 8 字节 magic "CRYBLB1"，实际 7 字符，补 NUL 对齐 8 字节
	BlobVersion     = 1
	BlobAlgXChaCha  = 1
	BlobChunkSize   = 256 * 1024
	BlobHeaderBytes = 8 + 2 + 1 + 4 + 16 + 16 + 48 + 8 + 32
)

// BlobHeader 是本地加密文件块的头。
type BlobHeader struct {
	Version     uint16
	Alg         uint8
	ChunkSize   uint32
	FileID      [16]byte
	NoncePrefix [16]byte
	WrappedDEK  [48]byte
	PlainSize   uint64
	BLAKE3      [32]byte
}

// Marshal 序列化为 135 字节。
func (h BlobHeader) Marshal() []byte {
	out := make([]byte, BlobHeaderBytes)
	copy(out[0:8], []byte(BlobMagic))
	binary.BigEndian.PutUint16(out[8:10], h.Version)
	out[10] = h.Alg
	binary.BigEndian.PutUint32(out[11:15], h.ChunkSize)
	copy(out[15:31], h.FileID[:])
	copy(out[31:47], h.NoncePrefix[:])
	copy(out[47:95], h.WrappedDEK[:])
	binary.BigEndian.PutUint64(out[95:103], h.PlainSize)
	copy(out[103:135], h.BLAKE3[:])
	return out
}

// ParseBlobHeader 解析并校验 blob 头。
func ParseBlobHeader(b []byte) (*BlobHeader, error) {
	if len(b) < BlobHeaderBytes {
		return nil, errors.New("crypto: blob header too short")
	}
	if string(b[0:8]) != BlobMagic {
		return nil, errors.New("crypto: bad blob magic")
	}
	h := &BlobHeader{
		Version:   binary.BigEndian.Uint16(b[8:10]),
		Alg:       b[10],
		ChunkSize: binary.BigEndian.Uint32(b[11:15]),
		PlainSize: binary.BigEndian.Uint64(b[95:103]),
	}
	if h.Version != BlobVersion || h.Alg != BlobAlgXChaCha {
		return nil, errors.New("crypto: unsupported blob version/alg")
	}
	if h.ChunkSize == 0 || h.ChunkSize > BlobChunkSize {
		return nil, errors.New("crypto: bad blob chunk size")
	}
	copy(h.FileID[:], b[15:31])
	copy(h.NoncePrefix[:], b[31:47])
	copy(h.WrappedDEK[:], b[47:95])
	copy(h.BLAKE3[:], b[103:135])
	return h, nil
}

// NewBlobHeader 生成随机 noncePrefix 的 blob 头。
func NewBlobHeader(fileID [16]byte, plainSize uint64, sum []byte) (*BlobHeader, error) {
	h := &BlobHeader{
		Version:   BlobVersion,
		Alg:       BlobAlgXChaCha,
		ChunkSize: BlobChunkSize,
		FileID:    fileID,
		PlainSize: plainSize,
	}
	copy(h.BLAKE3[:], sum)
	if err := randRead(h.NoncePrefix[:]); err != nil {
		return nil, err
	}
	return h, nil
}

// WrapDEK 用文件密钥包裹 DEK，返回固定 48 字节。
// nonce 由 fileID 确定性派生，保证同一文件同一密钥只包裹一次。
func WrapDEK(key, dek, fileID []byte) ([48]byte, error) {
	var out [48]byte
	if len(fileID) != 16 {
		return out, fmt.Errorf("%w: file id must be 16 bytes", ErrInvalidInput)
	}
	if len(dek) != 32 {
		return out, fmt.Errorf("%w: dek must be 32 bytes", ErrInvalidInput)
	}
	nonce := B3([]byte(DomainDEKNonce), fileID)[:24]
	aad := B3([]byte(DomainBlob), fileID)
	ct, err := SealWithNonce(key, nonce, dek, aad)
	if err != nil {
		return out, err
	}
	if len(ct) != 48 {
		return out, errors.New("crypto: unexpected wrapped dek length")
	}
	copy(out[:], ct)
	return out, nil
}

// UnwrapDEK 解包 DEK。
func UnwrapDEK(key []byte, wrapped [48]byte, fileID []byte) ([]byte, error) {
	if len(fileID) != 16 {
		return nil, ErrDecrypt
	}
	nonce := B3([]byte(DomainDEKNonce), fileID)[:24]
	aad := B3([]byte(DomainBlob), fileID)
	dek, err := OpenWithNonce(key, nonce, wrapped[:], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	if len(dek) != 32 {
		return nil, ErrDecrypt
	}
	return dek, nil
}

// ChunkNonce 返回 24 字节块 nonce：prefix(16) || index(8 BE)。
func ChunkNonce(prefix []byte, index uint64) []byte {
	out := make([]byte, 24)
	copy(out[:16], prefix)
	binary.BigEndian.PutUint64(out[16:24], index)
	return out
}

// ChunkAAD 构造传输块 AAD。
func ChunkAAD(channelID string, senderID, fileID []byte, index uint64, total uint32) []byte {
	out := make([]byte, 0, len(DomainChunk)+16+8+16+8+4)
	out = append(out, []byte(DomainChunk)...)
	out = append(out, []byte(channelID)...)
	out = append(out, senderID...)
	out = append(out, fileID...)
	var b8 [8]byte
	binary.BigEndian.PutUint64(b8[:], index)
	out = append(out, b8[:]...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], total)
	out = append(out, b4[:]...)
	return out
}

// BlobChunkAAD 构造本地落盘块 AAD。
func BlobChunkAAD(fileID []byte, index uint64, total uint32) []byte {
	out := make([]byte, 0, len(DomainBlob)+16+8+4)
	out = append(out, []byte(DomainBlob)...)
	out = append(out, fileID...)
	var b8 [8]byte
	binary.BigEndian.PutUint64(b8[:], index)
	out = append(out, b8[:]...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], total)
	out = append(out, b4[:]...)
	return out
}
