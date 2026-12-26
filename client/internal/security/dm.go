package security

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/curve25519"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

// DomainDM 是单聊会话密钥派生的域分离标签（与 shared/crypto 约定一致）。
const DomainDM = "cryhub/v1/dm"

// ErrInvalidDM 表示单聊密钥派生输入非法（信道 ID、成员 ID、公钥或共享值为全零/低阶）。
var ErrInvalidDM = errors.New("security: invalid direct message key input")

// DMKey 派生两成员之间、方向绑定的单聊会话密钥：
//
//	shared = X25519(selfX25519Priv, peerX25519Pub)
//	key    = HKDF-SHA256(shared, salt=channelKey(keyID),
//	                     info="cryhub/v1/dm"||channelID||keyID(4BE)||senderID(8)||targetID(8), 32)
//
// selfPriv 为本机 X25519 私钥；当 senderID 为本机时 targetID 为对方，反之亦然。
// 双方按同一 (sender,target) 顺序计算得到同一密钥；方向、信道、密钥版本任一变化都不同。
func DMKey(selfPriv, peerPub, channelKey []byte, channelID string, keyID uint32, senderID, targetID []byte) ([]byte, error) {
	if len(selfPriv) != 32 || len(peerPub) != 32 || len(channelKey) != 32 {
		return nil, fmt.Errorf("%w: key material must be 32 bytes", ErrInvalidDM)
	}
	if len(senderID) != 8 || len(targetID) != 8 || bytes.Equal(senderID, targetID) {
		return nil, fmt.Errorf("%w: sender/target must be distinct 8-byte member ids", ErrInvalidDM)
	}
	norm := strings.ToUpper(strings.TrimSpace(channelID))
	if !wire.ValidChannelID(norm) {
		return nil, fmt.Errorf("%w: invalid channel id", ErrInvalidDM)
	}
	if allZero(selfPriv) || allZero(peerPub) {
		return nil, fmt.Errorf("%w: zero key", ErrInvalidDM)
	}
	shared, err := curve25519.X25519(selfPriv, peerPub)
	if err != nil || len(shared) != 32 || allZero(shared) {
		return nil, fmt.Errorf("%w: x25519 exchange rejected", ErrInvalidDM)
	}
	defer crypto.Zero(shared)

	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], keyID)
	info := make([]byte, 0, len(DomainDM)+16+4+8+8)
	info = append(info, DomainDM...)
	info = append(info, norm...)
	info = append(info, b4[:]...)
	info = append(info, senderID...)
	info = append(info, targetID...)
	key, err := crypto.HKDF(shared, channelKey, string(info), 32)
	if err != nil {
		return nil, fmt.Errorf("%w: hkdf", ErrInvalidDM)
	}
	return key, nil
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
