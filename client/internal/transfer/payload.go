package transfer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"
)

// 载荷编解码错误。
var (
	ErrPayloadTooShort = errors.New("transfer: payload too short")
	ErrPayloadInvalid  = errors.New("transfer: payload invalid")
)

// Offer 是 FILE_OFFER 明文载荷（docs/03 §4 kind=2 / docs/02 §8.2）：
// fileID(16)‖nameLen(2)‖name‖size(8)‖blake3(32)‖totalChunks(4)‖dekMode(1)‖wrappedDEK(48)。
type Offer struct {
	FileID      [16]byte
	Name        string
	Size        uint64
	BLAKE3      [32]byte
	TotalChunks uint32
	DEKMode     byte
	WrappedDEK  [48]byte
	// RSAWrappedDEK 是 DEKModeChannelRSA 下用信道 RSA 私钥加密的 DEK（接收方公钥解密）。
	RSAWrappedDEK []byte
	// PeerID 是可选 8B 单聊目标 memberID；空表示群聊文件。
	PeerID []byte
	// Thumbnail 是可选的图片缩略图（JPEG）；接收方收到 OFFER 即可先展示模糊小图。
	Thumbnail []byte
}

// MaxThumbnailBytes 是 OFFER 内嵌缩略图上限（保证单帧不超限）。
const MaxThumbnailBytes = 96 << 10

// Marshal 序列化 OFFER 载荷。
func (o Offer) Marshal() ([]byte, error) {
	name := []byte(o.Name)
	if len(name) == 0 || len(name) > MaxNameBytes {
		return nil, fmt.Errorf("%w: bad file name length %d", ErrPayloadInvalid, len(name))
	}
	if !utf8.Valid(name) {
		return nil, fmt.Errorf("%w: file name is not utf-8", ErrPayloadInvalid)
	}
	out := make([]byte, 0, 16+2+len(name)+8+32+4+1+48)
	out = append(out, o.FileID[:]...)
	var b2 [2]byte
	binary.BigEndian.PutUint16(b2[:], uint16(len(name)))
	out = append(out, b2[:]...)
	out = append(out, name...)
	var b8 [8]byte
	binary.BigEndian.PutUint64(b8[:], o.Size)
	out = append(out, b8[:]...)
	out = append(out, o.BLAKE3[:]...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], o.TotalChunks)
	out = append(out, b4[:]...)
	out = append(out, o.DEKMode)
	out = append(out, o.WrappedDEK[:]...)
	if o.DEKMode == DEKModeChannelRSA {
		if len(o.PeerID) != 0 && len(o.PeerID) != 8 {
			return nil, fmt.Errorf("%w: bad peer id length %d", ErrPayloadInvalid, len(o.PeerID))
		}
		out = append(out, byte(len(o.PeerID)))
		out = append(out, o.PeerID...)
		if len(o.RSAWrappedDEK) == 0 || len(o.RSAWrappedDEK) > 1024 {
			return nil, fmt.Errorf("%w: bad rsa wrapped dek length %d", ErrPayloadInvalid, len(o.RSAWrappedDEK))
		}
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(o.RSAWrappedDEK)))
		out = append(out, l[:]...)
		out = append(out, o.RSAWrappedDEK...)
		if len(o.Thumbnail) > 0 {
			var tl [4]byte
			binary.BigEndian.PutUint32(tl[:], uint32(len(o.Thumbnail)))
			out = append(out, tl[:]...)
			out = append(out, o.Thumbnail...)
		}
		return out, nil
	}
	if len(o.PeerID) > 0 {
		if len(o.PeerID) != 8 {
			return nil, fmt.Errorf("%w: bad peer id length %d", ErrPayloadInvalid, len(o.PeerID))
		}
		out = append(out, o.PeerID...)
	}
	return out, nil
}

// ParseOffer 解析 OFFER 载荷并做结构校验（不校验信道密钥，由调用方完成）。
func ParseOffer(b []byte) (*Offer, error) {
	if len(b) < 16+2+1+8+32+4+1+48 {
		return nil, ErrPayloadTooShort
	}
	o := &Offer{}
	copy(o.FileID[:], b[0:16])
	nameLen := int(binary.BigEndian.Uint16(b[16:18]))
	if nameLen == 0 || nameLen > MaxNameBytes {
		return nil, fmt.Errorf("%w: name length", ErrPayloadInvalid)
	}
	rest := b[18:]
	if len(rest) < nameLen+8+32+4+1+48 {
		return nil, ErrPayloadTooShort
	}
	name := rest[:nameLen]
	if !utf8.Valid(name) {
		return nil, fmt.Errorf("%w: file name is not utf-8", ErrPayloadInvalid)
	}
	o.Name = string(name)
	rest = rest[nameLen:]
	o.Size = binary.BigEndian.Uint64(rest[0:8])
	copy(o.BLAKE3[:], rest[8:40])
	o.TotalChunks = binary.BigEndian.Uint32(rest[40:44])
	o.DEKMode = rest[44]
	copy(o.WrappedDEK[:], rest[45:93])
	rest = rest[93:]
	if o.DEKMode == DEKModeChannelRSA {
		if len(rest) < 1 {
			return nil, ErrPayloadTooShort
		}
		peerLen := int(rest[0])
		rest = rest[1:]
		if peerLen != 0 && peerLen != 8 {
			return nil, fmt.Errorf("%w: peer length", ErrPayloadInvalid)
		}
		if len(rest) < peerLen+2 {
			return nil, ErrPayloadTooShort
		}
		if peerLen > 0 {
			o.PeerID = append([]byte(nil), rest[:peerLen]...)
		}
		rest = rest[peerLen:]
		rsaLen := int(binary.BigEndian.Uint16(rest[:2]))
		rest = rest[2:]
		if rsaLen == 0 || rsaLen > len(rest) {
			return nil, fmt.Errorf("%w: rsa wrapped dek", ErrPayloadInvalid)
		}
		o.RSAWrappedDEK = append([]byte(nil), rest[:rsaLen]...)
		rest = rest[rsaLen:]
		if len(rest) >= 4 {
			thumbLen := int(binary.BigEndian.Uint32(rest[:4]))
			if thumbLen > 0 {
				if thumbLen > MaxThumbnailBytes || len(rest) < 4+thumbLen {
					return nil, fmt.Errorf("%w: thumbnail", ErrPayloadInvalid)
				}
				o.Thumbnail = append([]byte(nil), rest[4:4+thumbLen]...)
			}
		}
		return o, nil
	}
	if len(rest) >= 8 {
		o.PeerID = append([]byte(nil), rest[:8]...)
	}
	return o, nil
}

// Validate 校验 OFFER 与协议约束：块数 == ceil(size/chunkSize)，大小 ≤ 上限。
func (o *Offer) Validate(maxFileBytes int64) error {
	if o.TotalChunks == 0 && o.Size != 0 {
		return fmt.Errorf("%w: zero chunks for non-empty file", ErrPayloadInvalid)
	}
	wantChunks := uint32((o.Size + uint64(ChunkSize) - 1) / uint64(ChunkSize))
	if o.Size == 0 {
		wantChunks = 0
	}
	if o.TotalChunks != wantChunks {
		return fmt.Errorf("%w: totalChunks %d != ceil(size/chunkSize) %d", ErrPayloadInvalid, o.TotalChunks, wantChunks)
	}
	if maxFileBytes <= 0 {
		maxFileBytes = MaxFileBytes
	}
	if o.Size > uint64(maxFileBytes) {
		return fmt.Errorf("%w: file size exceeds limit", ErrPayloadInvalid)
	}
	if o.DEKMode != DEKModeChannelFileKey && o.DEKMode != DEKModeChannelRSA {
		return fmt.Errorf("%w: unsupported dek mode %d", ErrPayloadInvalid, o.DEKMode)
	}
	if o.DEKMode == DEKModeChannelRSA && len(o.RSAWrappedDEK) == 0 {
		return fmt.Errorf("%w: missing rsa wrapped dek", ErrPayloadInvalid)
	}
	if len(o.Thumbnail) > MaxThumbnailBytes {
		return fmt.Errorf("%w: thumbnail too large", ErrPayloadInvalid)
	}
	return nil
}

// 单块载荷固定头：fileID(16)‖index(4)‖total(4)。
const chunkHeaderBytes = 16 + 4 + 4

// MarshalChunk 序列化 FILE_CHUNK 载荷。
func MarshalChunk(fileID [16]byte, index, total uint32, cipher []byte) []byte {
	out := make([]byte, chunkHeaderBytes+len(cipher))
	copy(out[0:16], fileID[:])
	binary.BigEndian.PutUint32(out[16:20], index)
	binary.BigEndian.PutUint32(out[20:24], total)
	copy(out[chunkHeaderBytes:], cipher)
	return out
}

// ParseChunk 解析 FILE_CHUNK 载荷。
func ParseChunk(b []byte) (fileID [16]byte, index, total uint32, cipher []byte, err error) {
	if len(b) < chunkHeaderBytes+ChunkOverhead {
		err = ErrPayloadTooShort
		return
	}
	copy(fileID[:], b[0:16])
	index = binary.BigEndian.Uint32(b[16:20])
	total = binary.BigEndian.Uint32(b[20:24])
	cipher = b[chunkHeaderBytes:]
	return
}

// MarshalEnd 序列化 FILE_END 载荷：fileID(16)。
func MarshalEnd(fileID [16]byte) []byte {
	out := make([]byte, 16)
	copy(out, fileID[:])
	return out
}

// ParseFileID 解析只含 fileID 的载荷（FILE_END）。
func ParseFileID(b []byte) ([16]byte, error) {
	var id [16]byte
	if len(b) < 16 {
		return id, ErrPayloadTooShort
	}
	copy(id[:], b[:16])
	return id, nil
}

// MarshalCtrl 序列化 FILE_CTRL 载荷：fileID(16)‖action(1)‖missingRanges。
// missingRanges = u32 count ‖ count × (u32 start ‖ u32 end)，end 为开区间。
func MarshalCtrl(fileID [16]byte, action byte, ranges []Range) []byte {
	out := make([]byte, 0, 16+1+4+len(ranges)*8)
	out = append(out, fileID[:]...)
	out = append(out, action)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], uint32(len(ranges)))
	out = append(out, b4[:]...)
	for _, r := range ranges {
		binary.BigEndian.PutUint32(b4[:], r.Start)
		out = append(out, b4[:]...)
		binary.BigEndian.PutUint32(b4[:], r.End)
		out = append(out, b4[:]...)
	}
	return out
}

// Ctrl 是解析后的 FILE_CTRL 载荷。
type Ctrl struct {
	FileID [16]byte
	Action byte
	Ranges []Range
}

// ParseCtrl 解析 FILE_CTRL 载荷。
func ParseCtrl(b []byte) (*Ctrl, error) {
	if len(b) < 16+1+4 {
		return nil, ErrPayloadTooShort
	}
	c := &Ctrl{}
	copy(c.FileID[:], b[0:16])
	c.Action = b[16]
	n := binary.BigEndian.Uint32(b[17:21])
	if n > 1<<16 {
		return nil, fmt.Errorf("%w: too many ranges", ErrPayloadInvalid)
	}
	rest := b[21:]
	if len(rest) < int(n)*8 {
		return nil, ErrPayloadTooShort
	}
	for i := uint32(0); i < n; i++ {
		start := binary.BigEndian.Uint32(rest[i*8 : i*8+4])
		end := binary.BigEndian.Uint32(rest[i*8+4 : i*8+8])
		if end <= start {
			return nil, fmt.Errorf("%w: bad range", ErrPayloadInvalid)
		}
		c.Ranges = append(c.Ranges, Range{Start: start, End: end})
	}
	return c, nil
}
