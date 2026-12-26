// Package vault 实现 CryHub 的 vault.head 建库、解锁、改密与锁定。
package vault

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cryhub/shared/crypto"
)

const (
	// FileName 是 Vault 头文件名。
	FileName = "vault.head"
	// HeaderSize 是固定头长度（docs/02 §4）。
	HeaderSize = 232
	magic      = "CRYHUB01"
	version    = 1
	keyLen     = 32
)

// 错误：不区分具体原因，避免泄露信息。
var (
	ErrPassword = errors.New("vault: wrong password or corrupted vault")
	ErrCorrupt  = errors.New("vault: corrupted vault header")
)

// Vault 是已解锁的内存状态。
type Vault struct {
	Dir      string
	Master   []byte
	Identity *crypto.Identity
	StoreKey []byte
	BlobKey  []byte
}

// Create 在 dir 下建库并写入 vault.head。
func Create(dir, password string) (*Vault, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	salt := make([]byte, crypto.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	master := make([]byte, 32)
	if _, err := rand.Read(master); err != nil {
		return nil, err
	}
	p := crypto.DefaultArgonParams
	kek, err := crypto.DeriveKEK(password, salt, p)
	if err != nil {
		return nil, err
	}
	defer crypto.Zero(kek)

	head := make([]byte, HeaderSize)
	copy(head[0:8], magic)
	binary.BigEndian.PutUint16(head[8:10], version)
	binary.BigEndian.PutUint16(head[10:12], 0)
	binary.BigEndian.PutUint32(head[12:16], p.MemoryKiB)
	binary.BigEndian.PutUint32(head[16:20], p.Time)
	head[20] = p.Threads
	head[21] = keyLen
	copy(head[22:54], salt)
	// identity 公钥在包裹后写入
	id, err := crypto.DeriveIdentity(master)
	if err != nil {
		return nil, err
	}
	// AAD 只取生成包裹前已确定的头前缀（magic..salt）；nonce/wrappedLen 在包裹后才有值。
	nonce, wrapped, err := crypto.WrapMasterKey(kek, master, head[0:54])
	if err != nil {
		return nil, err
	}
	copy(head[54:78], nonce)
	binary.BigEndian.PutUint16(head[78:80], uint16(len(wrapped)))
	copy(head[80:128], wrapped)
	copy(head[128:160], id.Ed25519Pub)
	copy(head[160:192], id.X25519Pub)
	binary.BigEndian.PutUint64(head[192:200], uint64(time.Now().Unix()))
	sum := crypto.B3(head[0:200])
	copy(head[200:232], sum)

	if err := writeAtomic(filepath.Join(dir, FileName), head); err != nil {
		return nil, err
	}
	storeKey, _ := crypto.HKDF(master, nil, crypto.DomainStore, 32)
	blobKey, _ := crypto.HKDF(master, nil, crypto.DomainBlob, 32)
	return &Vault{Dir: dir, Master: master, Identity: id, StoreKey: storeKey, BlobKey: blobKey}, nil
}

// HeadInfo 是 vault.head 的公开元数据（不含任何密钥/明文）。
type HeadInfo struct {
	Version   uint16
	Params    crypto.ArgonParams
	Salt      []byte
	CreatedAt int64
}

// ParseHead 校验长度、magic 与校验和，返回 KDF 参数与创建时间。
// 备份导入必须先读它来复算 KEK（docs/04 §8）。
func ParseHead(head []byte) (HeadInfo, error) {
	if len(head) != HeaderSize || string(head[0:8]) != magic {
		return HeadInfo{}, ErrCorrupt
	}
	if binary.BigEndian.Uint16(head[8:10]) != version {
		return HeadInfo{}, ErrCorrupt
	}
	if !bytes.Equal(crypto.B3(head[0:200]), head[200:232]) {
		return HeadInfo{}, ErrCorrupt
	}
	return HeadInfo{
		Version: binary.BigEndian.Uint16(head[8:10]),
		Params: crypto.ArgonParams{
			MemoryKiB: binary.BigEndian.Uint32(head[12:16]),
			Time:      binary.BigEndian.Uint32(head[16:20]),
			Threads:   head[20],
		},
		Salt:      append([]byte(nil), head[22:54]...),
		CreatedAt: int64(binary.BigEndian.Uint64(head[192:200])),
	}, nil
}

// UnwrapHead 用密码解出 MasterKey（32B），并校验头内公钥与派生身份一致。
// 密码错误或头被篡改都返回 ErrPassword/ErrCorrupt，不做原因区分之外的提示。
func UnwrapHead(head []byte, password string) ([]byte, error) {
	info, err := ParseHead(head)
	if err != nil {
		return nil, err
	}
	kek, err := crypto.DeriveKEK(password, info.Salt, info.Params)
	if err != nil {
		return nil, ErrPassword
	}
	defer crypto.Zero(kek)
	master, err := crypto.UnwrapMasterKey(kek, head[54:78], head[80:128], head[0:54])
	if err != nil {
		return nil, ErrPassword
	}
	id, err := crypto.DeriveIdentity(master)
	if err != nil {
		crypto.Zero(master)
		return nil, ErrPassword
	}
	if !bytes.Equal(id.Ed25519Pub, head[128:160]) || !bytes.Equal(id.X25519Pub, head[160:192]) {
		crypto.Zero(master)
		return nil, ErrCorrupt
	}
	return master, nil
}

// Open 解锁 vault.head。
func Open(dir, password string) (*Vault, error) {
	head, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	master, err := UnwrapHead(head, password)
	if err != nil {
		return nil, err
	}
	id, err := crypto.DeriveIdentity(master)
	if err != nil {
		crypto.Zero(master)
		return nil, ErrPassword
	}
	storeKey, _ := crypto.HKDF(master, nil, crypto.DomainStore, 32)
	blobKey, _ := crypto.HKDF(master, nil, crypto.DomainBlob, 32)
	return &Vault{Dir: dir, Master: master, Identity: id, StoreKey: storeKey, BlobKey: blobKey}, nil
}

// ChangePassword 重新包裹同一 MasterKey，不重加密数据。
func (v *Vault) ChangePassword(newPassword string) error {
	salt := make([]byte, crypto.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	p := crypto.DefaultArgonParams
	kek, err := crypto.DeriveKEK(newPassword, salt, p)
	if err != nil {
		return err
	}
	defer crypto.Zero(kek)

	head := make([]byte, HeaderSize)
	copy(head[0:8], magic)
	binary.BigEndian.PutUint16(head[8:10], version)
	binary.BigEndian.PutUint32(head[12:16], p.MemoryKiB)
	binary.BigEndian.PutUint32(head[16:20], p.Time)
	head[20] = p.Threads
	head[21] = keyLen
	copy(head[22:54], salt)
	nonce, wrapped, err := crypto.WrapMasterKey(kek, v.Master, head[0:54])
	if err != nil {
		return err
	}
	copy(head[54:78], nonce)
	binary.BigEndian.PutUint16(head[78:80], uint16(len(wrapped)))
	copy(head[80:128], wrapped)
	copy(head[128:160], v.Identity.Ed25519Pub)
	copy(head[160:192], v.Identity.X25519Pub)
	binary.BigEndian.PutUint64(head[192:200], uint64(time.Now().Unix()))
	copy(head[200:232], crypto.B3(head[0:200]))
	return writeAtomic(filepath.Join(v.Dir, FileName), head)
}

// Lock 清零内存密钥。
func (v *Vault) Lock() {
	crypto.Zero(v.Master)
	crypto.Zero(v.StoreKey)
	crypto.Zero(v.BlobKey)
	if v.Identity != nil {
		crypto.Zero(v.Identity.Ed25519Priv)
		crypto.Zero(v.Identity.X25519Priv)
	}
	v.Master, v.StoreKey, v.BlobKey, v.Identity = nil, nil, nil, nil
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	_ = fmt.Sprintf("%d", len(data))
	return nil
}
