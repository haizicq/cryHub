package crypto

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"

	"golang.org/x/crypto/curve25519"
)

// X25519Shared 计算 X25519(selfPriv, peerPub)，拒绝非法长度、低阶点/全零输出。
func X25519Shared(priv, peerPub []byte) ([]byte, error) {
	if len(priv) != 32 || len(peerPub) != 32 {
		return nil, fmt.Errorf("%w: x25519 keys must be 32 bytes", ErrInvalidInput)
	}
	shared, err := curve25519.X25519(priv, peerPub)
	if err != nil {
		return nil, fmt.Errorf("%w: x25519: %v", ErrInvalidInput, err)
	}
	if allZero(shared) {
		Zero(shared)
		return nil, fmt.Errorf("%w: low-order x25519 point", ErrInvalidInput)
	}
	return shared, nil
}

func allZero(b []byte) bool {
	var acc byte
	for _, v := range b {
		acc |= v
	}
	return acc == 0
}

// DirectMsgInfo 构造单聊密钥派生 info：
//
//	"cryhub/v1/dm" || channelID(16B ASCII 大写) || keyID(4B BE) || senderID(8B) || targetID(8B)
//
// senderID/targetID 为帧头中的发送者与接收者 memberID；方向绑定由二者顺序保证。
func DirectMsgInfo(channelID string, keyID uint32, senderID, targetID []byte) ([]byte, error) {
	ch, err := normalizeChannelID(channelID)
	if err != nil {
		return nil, err
	}
	if len(senderID) != 8 || len(targetID) != 8 {
		return nil, fmt.Errorf("%w: sender/target member id must be 8 bytes", ErrInvalidInput)
	}
	if bytes.Equal(senderID, targetID) {
		return nil, fmt.Errorf("%w: direct target must differ from sender", ErrInvalidInput)
	}
	out := make([]byte, 0, len(DomainDM)+16+4+8+8)
	out = append(out, []byte(DomainDM)...)
	out = append(out, []byte(ch)...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], keyID)
	out = append(out, b4[:]...)
	out = append(out, senderID...)
	out = append(out, targetID...)
	return out, nil
}

// DirectMsgKeyFromShared 用已计算的 X25519 共享密钥派生单聊消息密钥：
//
//	dmKey = HKDF-SHA256(ikm=shared, salt=channelKey(keyID), info=DirectMsgInfo(...), len=32)
//
// channelKey 必须为该 keyID 对应的当前或历史信道密钥（32B）；调用方保留 shared 所有权。
func DirectMsgKeyFromShared(shared, channelKey []byte, channelID string, keyID uint32, senderID, targetID []byte) ([]byte, error) {
	if len(shared) != 32 || len(channelKey) != 32 {
		return nil, fmt.Errorf("%w: shared/channel key must be 32 bytes", ErrInvalidInput)
	}
	info, err := DirectMsgInfo(channelID, keyID, senderID, targetID)
	if err != nil {
		return nil, err
	}
	return HKDF(shared, channelKey, string(info), 32)
}

// DirectMsgKey 派生 A→B（或 B→A，取决于 senderID/targetID 顺序）的单聊消息密钥。
// privSelf 为本端 X25519 私钥，peerPub 为对端 X25519 公钥；内部清零共享密钥。
func DirectMsgKey(privSelf, peerPub, channelKey []byte, channelID string, keyID uint32, senderID, targetID []byte) ([]byte, error) {
	shared, err := X25519Shared(privSelf, peerPub)
	if err != nil {
		return nil, err
	}
	defer Zero(shared)
	return DirectMsgKeyFromShared(shared, channelKey, channelID, keyID, senderID, targetID)
}

// NormalizeChannelID 归一化并校验 16 字符 Crockford Base32 channelID（大写）。
func NormalizeChannelID(channelID string) (string, error) {
	ch, err := normalizeChannelID(channelID)
	if err != nil {
		return "", err
	}
	return strings.ToUpper(ch), nil
}
