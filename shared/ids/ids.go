// Package ids 提供 UUIDv7、Crockford Base32 与指纹格式化。
package ids

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// UUIDv7 生成 16 字节 RFC 9562 UUIDv7。
func UUIDv7() ([16]byte, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return b, err
	}
	ms := uint64(time.Now().UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70 // version 7
	b[8] = (b[8] & 0x3f) | 0x80 // variant
	return b, nil
}

// UUIDv7String 返回标准 8-4-4-4-12 形式。
func UUIDv7String() (string, error) {
	b, err := UUIDv7()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b[0:4]) + "-" +
		hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" +
		hex.EncodeToString(b[8:10]) + "-" +
		hex.EncodeToString(b[10:16]), nil
}

// UUIDv7Time 取 UUIDv7 内嵌的毫秒时间。
func UUIDv7Time(b []byte) int64 {
	if len(b) < 6 {
		return 0
	}
	var ms uint64
	for i := 0; i < 6; i++ {
		ms = ms<<8 | uint64(b[i])
	}
	return int64(ms)
}

// EncodeCrockford 将字节编码为 Crockford Base32（无填充）。
func EncodeCrockford(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	out := make([]byte, 0, (len(b)*8+4)/5)
	var buf uint32
	var bits uint
	for _, c := range b {
		buf = buf<<8 | uint32(c)
		bits += 8
		for bits >= 5 {
			bits -= 5
			out = append(out, crockford[(buf>>bits)&0x1f])
		}
	}
	if bits > 0 {
		out = append(out, crockford[(buf<<(5-bits))&0x1f])
	}
	return string(out)
}

// DecodeCrockford 解码 Crockford Base32，忽略连字符并统一大小写。
func DecodeCrockford(s string) ([]byte, error) {
	s = strings.ToUpper(strings.ReplaceAll(s, "-", ""))
	if s == "" {
		return nil, nil
	}
	var out []byte
	var buf uint32
	var bits uint
	for _, r := range s {
		idx := strings.IndexRune(crockford, r)
		if idx < 0 {
			// Crockford 别名：I/L → 1，O → 0
			switch r {
			case 'I', 'L':
				idx = 1
			case 'O':
				idx = 0
			default:
				return nil, fmt.Errorf("ids: invalid base32 character %q", r)
			}
		}
		buf = buf<<5 | uint32(idx)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(buf>>bits))
		}
	}
	return out, nil
}

// ChannelID 将 10 字节摘要编码为 16 字符 channelID。
func ChannelID(digest10 []byte) (string, error) {
	if len(digest10) != 10 {
		return "", errors.New("ids: channel id digest must be 10 bytes")
	}
	return EncodeCrockford(digest10), nil
}

// ParseChannelID 解码 16 字符 channelID 为 10 字节。
func ParseChannelID(s string) ([]byte, error) {
	if len(s) != 16 {
		return nil, errors.New("ids: channel id must be 16 characters")
	}
	b, err := DecodeCrockford(s)
	if err != nil {
		return nil, err
	}
	if len(b) < 10 {
		return nil, errors.New("ids: channel id too short")
	}
	return b[:10], nil
}

// Fingerprint 将公钥/ID 格式化为 4 字符分组的大写十六进制，便于人工核对。
func Fingerprint(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	hex := strings.ToUpper(fmt.Sprintf("%x", b))
	var parts []string
	for i := 0; i < len(hex); i += 4 {
		end := i + 4
		if end > len(hex) {
			end = len(hex)
		}
		parts = append(parts, hex[i:end])
	}
	return strings.Join(parts, "-")
}

// ShortFingerprint 返回前 4 个十六进制字符（UI 成员缩写）。
func ShortFingerprint(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	hex := strings.ToUpper(fmt.Sprintf("%x", b))
	if len(hex) > 4 {
		hex = hex[:4]
	}
	return hex
}

// DeviceID 生成 16 字节设备标识。
func DeviceID() ([16]byte, error) {
	var b [16]byte
	_, err := rand.Read(b[:])
	return b, err
}

// UnixMilli 是 time.Now().UnixMilli 的别名，便于测试替换。
func UnixMilli() int64 { return time.Now().UnixMilli() }
