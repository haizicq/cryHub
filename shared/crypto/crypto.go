// Package crypto 实现 CryHub 的密码学原语。所有域标签与 AAD 集中在本文件。
package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
	"lukechampine.com/blake3"
)

// 域分离标签（逐字对应 docs/02 §3–§9）。
const (
	DomainStore        = "cryhub/v1/store"
	DomainBlob         = "cryhub/v1/blob"
	DomainIdentity     = "cryhub/v1/identity"
	DomainBox          = "cryhub/v1/box"
	DomainBackup       = "cryhub/v1/backup"
	DomainChannelID    = "cryhub/v1/channel-id"
	DomainJoinVerifier = "cryhub/v1/join-verifier"
	DomainKeyID        = "cryhub/v1/key-id"
	DomainMsg          = "cryhub/v1/msg/"
	DomainDM           = "cryhub/v1/dm"
	DomainFile         = "cryhub/v1/file/"
	DomainJoin         = "cryhub/v1/join"
	DomainHello        = "cryhub/v1/hello"
	DomainData         = "cryhub/v1/data"
	DomainRotate       = "cryhub/v1/rotate"
	DomainChunk        = "cryhub/v1/chunk"
	DomainSAS          = "cryhub/v1/sas"
	DomainDEKNonce     = "cryhub/v1/dek-nonce"
	DomainTable        = "cryhub/v1/store/"
)

// 错误：解密失败统一返回 ErrDecrypt，调用方不得区分原因。
var (
	ErrDecrypt      = errors.New("crypto: decrypt failed")
	ErrInvalidKey   = errors.New("crypto: invalid key length")
	ErrInvalidInput = errors.New("crypto: invalid input")
	// ErrInvalidMember 表示 SAS 成员 ID/公钥长度、绑定关系或重复成员非法。
	ErrInvalidMember = errors.New("crypto: invalid member key")
)

// ArgonParams 是 Vault 头中记录的 KDF 参数。
type ArgonParams struct {
	MemoryKiB uint32
	Time      uint32
	Threads   uint8
}

// DefaultArgonParams 对应 docs/07 §8：64 MiB / 3 / 2 / salt 32B。
var DefaultArgonParams = ArgonParams{MemoryKiB: 64 * 1024, Time: 3, Threads: 2}

// SaltLen 是 Vault salt 长度。
const SaltLen = 32

// DeriveKEK 用 Argon2id 派生 32 字节 KEK。
func DeriveKEK(password string, salt []byte, p ArgonParams) ([]byte, error) {
	if len(salt) != SaltLen {
		return nil, fmt.Errorf("%w: salt must be %d bytes", ErrInvalidInput, SaltLen)
	}
	if p.MemoryKiB == 0 || p.Time == 0 || p.Threads == 0 {
		p = DefaultArgonParams
	}
	k := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, 32)
	return k, nil
}

// HKDF 用 HKDF-SHA256 派生指定长度密钥。
func HKDF(ikm, salt []byte, info string, length int) ([]byte, error) {
	if length <= 0 || length > 64*1024 {
		return nil, fmt.Errorf("%w: bad hkdf length %d", ErrInvalidInput, length)
	}
	r := hkdf.New(sha256.New, ikm, salt, []byte(info))
	out := make([]byte, length)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, fmt.Errorf("crypto: hkdf: %w", err)
	}
	return out, nil
}

// B3 计算 BLAKE3(parts...)，用于域分离派生。
func B3(parts ...[]byte) []byte {
	h := blake3.New(32, nil)
	for _, p := range parts {
		_, _ = h.Write(p)
	}
	return h.Sum(nil)
}

// Seal 用 XChaCha20-Poly1305 加密，返回 nonce(24)||ciphertext+tag。
func Seal(key, plaintext, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(nonce)+len(plaintext)+aead.Overhead())
	out = append(out, nonce...)
	out = aead.Seal(out, nonce, plaintext, aad)
	return out, nil
}

// Open 解密 Seal 的输出。
func Open(key, box, aad []byte) ([]byte, error) {
	if len(box) < chacha20poly1305.NonceSizeX+chacha20poly1305.Overhead {
		return nil, ErrDecrypt
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, ErrDecrypt
	}
	nonce := box[:chacha20poly1305.NonceSizeX]
	ct := box[chacha20poly1305.NonceSizeX:]
	pt, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// SealWithNonce 用显式 nonce 加密，返回 ciphertext+tag（不含 nonce）。
func SealWithNonce(key, nonce, plaintext, aad []byte) ([]byte, error) {
	if len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, fmt.Errorf("%w: nonce must be %d bytes", ErrInvalidInput, chacha20poly1305.NonceSizeX)
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	return aead.Seal(nil, nonce, plaintext, aad), nil
}

// OpenWithNonce 用显式 nonce 解密 ciphertext+tag。
func OpenWithNonce(key, nonce, ciphertext, aad []byte) ([]byte, error) {
	if len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, ErrDecrypt
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, ErrDecrypt
	}
	pt, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// WrapMasterKey 用 KEK 包裹 MasterKey，返回 nonce(24) 与 wrapped(48)。
func WrapMasterKey(kek, masterKey, aad []byte) ([]byte, []byte, error) {
	if len(masterKey) != 32 {
		return nil, nil, fmt.Errorf("%w: master key must be 32 bytes", ErrInvalidInput)
	}
	aead, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	wrapped := aead.Seal(nil, nonce, masterKey, aad)
	return nonce, wrapped, nil
}

// UnwrapMasterKey 解包 MasterKey。
func UnwrapMasterKey(kek, nonce, wrapped, aad []byte) ([]byte, error) {
	if len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, ErrDecrypt
	}
	aead, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, ErrDecrypt
	}
	pt, err := aead.Open(nil, nonce, wrapped, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	if len(pt) != 32 {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// Zero 清零普通缓冲；密钥的长期保存应使用受保护内存（见 docs/02 §10）。
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
