package security

import (
	"bytes"
	"sort"
	"sync"

	"cryhub/shared/crypto"
)

// Keyring 是单信道的版本化密钥环（内存视图，对应 docs/02 §7.4 的 channel_keys）。
//
// 语义：
//   - Active 只返回当前版本，发送侧必须用它加密；
//   - 轮换后旧版本被标记 retired，但仍保留在 Lookup 中供历史消息解密；
//   - 同一 keyID 不允许绑定不同密钥（碰撞/回滚），必须拒绝。
type Keyring struct {
	mu      sync.RWMutex
	current uint32
	keys    map[uint32][]byte
	retired map[uint32]bool
}

// NewKeyring 创建只含当前版本的密钥环。
func NewKeyring(keyID uint32, key []byte) (*Keyring, error) {
	if len(key) != 32 || crypto.KeyID(key) != keyID {
		return nil, ErrInvalidRotation
	}
	return &Keyring{
		current: keyID,
		keys:    map[uint32][]byte{keyID: append([]byte(nil), key...)},
		retired: map[uint32]bool{},
	}, nil
}

// Active 返回当前版本 keyID 与密钥副本。
func (k *Keyring) Active() (uint32, []byte) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.current, append([]byte(nil), k.keys[k.current]...)
}

// Lookup 返回指定版本密钥副本（含历史版本）；不存在时 ok=false。
func (k *Keyring) Lookup(keyID uint32) ([]byte, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	key, ok := k.keys[keyID]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), key...), true
}

// Retired 判断某版本是否已被轮换（仅供解密，不再用于发送）。
func (k *Keyring) Retired(keyID uint32) bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.retired[keyID]
}

// Rotate 追加新版本并把旧当前版本标记为 retired。
// 新版本 keyID 必须与现有任何版本不同，且 keyID = KeyID(key)。
func (k *Keyring) Rotate(next Rotation) error {
	if err := next.Validate(); err != nil {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if prev, ok := k.keys[next.KeyID]; ok {
		if bytes.Equal(prev, next.Key) && next.KeyID == k.current {
			// 幂等重复应用同一轮换。
			return nil
		}
		return ErrKeyConflict
	}
	k.retired[k.current] = true
	k.keys[next.KeyID] = append([]byte(nil), next.Key...)
	k.current = next.KeyID
	return nil
}

// Forget 显式销毁某历史版本（当前版本不允许销毁）。
func (k *Keyring) Forget(keyID uint32) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if keyID == k.current {
		return ErrKeyConflict
	}
	if _, ok := k.keys[keyID]; !ok {
		return ErrKeyNotFound
	}
	crypto.Zero(k.keys[keyID])
	delete(k.keys, keyID)
	delete(k.retired, keyID)
	return nil
}

// Len 返回保留的版本数（含当前）。
func (k *Keyring) Len() int {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return len(k.keys)
}

// IDs 返回全部保留版本，升序。
func (k *Keyring) IDs() []uint32 {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make([]uint32, 0, len(k.keys))
	for id := range k.keys {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
