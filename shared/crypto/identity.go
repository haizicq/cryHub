package crypto

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"fmt"

	"golang.org/x/crypto/curve25519"

	"cryhub/shared/ids"
)

// Identity 是一个 Vault 的身份密钥对。
type Identity struct {
	Ed25519Pub  []byte
	Ed25519Priv []byte
	X25519Pub   []byte
	X25519Priv  []byte
}

// DeriveIdentity 由 MasterKey 派生 Ed25519 与 X25519 身份密钥。
func DeriveIdentity(masterKey []byte) (*Identity, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("%w: master key must be 32 bytes", ErrInvalidInput)
	}
	seed, err := HKDF(masterKey, nil, DomainIdentity, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	edPriv := ed25519.NewKeyFromSeed(seed)
	edPub := append([]byte(nil), edPriv.Public().(ed25519.PublicKey)...)

	xPriv, err := HKDF(masterKey, nil, DomainBox, 32)
	if err != nil {
		return nil, err
	}
	xPub, err := curve25519.X25519(xPriv, curve25519.Basepoint)
	if err != nil {
		return nil, err
	}
	Zero(seed)
	return &Identity{
		Ed25519Pub:  edPub,
		Ed25519Priv: append([]byte(nil), edPriv...),
		X25519Pub:   xPub,
		X25519Priv:  xPriv,
	}, nil
}

// MemberID 返回 BLAKE3(ed25519Pub)[:8]。
func MemberID(edPub []byte) []byte {
	d := B3(edPub)
	return d[:8]
}

// Sign 对消息签名（调用方传入待签数据；本函数不做哈希）。
func Sign(priv, msg []byte) []byte {
	return ed25519.Sign(ed25519.PrivateKey(priv), msg)
}

// Verify 验证签名。
func Verify(pub, msg, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), msg, sig)
}

// NewChannelKey 生成 32 字节信道密钥。
func NewChannelKey() ([]byte, error) {
	k := make([]byte, 32)
	if err := randRead(k); err != nil {
		return nil, err
	}
	return k, nil
}

// ChannelID 由 channelKey 派生 16 字符公开标识。
func ChannelID(channelKey []byte) string {
	return ids.EncodeCrockford(B3(channelKey, []byte(DomainChannelID))[:10])
}

// VerifierSeed 派生服务端准入承诺（单向）。
func VerifierSeed(channelKey []byte) []byte {
	return B3(channelKey, []byte(DomainJoinVerifier))
}

// KeyID 返回 channelKey 的 4 字节版本标识（大端值）。
func KeyID(channelKey []byte) uint32 {
	d := B3(channelKey, []byte(DomainKeyID))
	return binary.BigEndian.Uint32(d[:4])
}

func keyedInfo(prefix string, keyID uint32) string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], keyID)
	return prefix + string(b[:])
}

// MsgKey 派生消息密钥。
func MsgKey(channelKey []byte, keyID uint32) []byte {
	k, _ := HKDF(channelKey, nil, keyedInfo(DomainMsg, keyID), 32)
	return k
}

// FileKey 派生文件包裹密钥。
func FileKey(channelKey []byte, keyID uint32) []byte {
	k, _ := HKDF(channelKey, nil, keyedInfo(DomainFile, keyID), 32)
	return k
}

// JoinProof 计算 HMAC-SHA256(verifierSeed, ctx||channelID||memberID||nonce)。
func JoinProof(seed []byte, channelID string, memberID, nonce []byte) []byte {
	m := hmac.New(sha256.New, seed)
	m.Write([]byte(DomainJoin))
	m.Write([]byte(channelID))
	m.Write(memberID)
	m.Write(nonce)
	return m.Sum(nil)
}

// VerifyJoinProof 常量时间校验准入 proof。
func VerifyJoinProof(seed []byte, channelID string, memberID, nonce, proof []byte) bool {
	want := JoinProof(seed, channelID, memberID, nonce)
	return subtle.ConstantTimeCompare(want, proof) == 1
}

// DataHeader 是 Data 帧参与 AAD/签名的元数据。
type DataHeader struct {
	ChannelID string
	SenderID  []byte
	MsgID     []byte
	KeyID     uint32
	Kind      uint32
	TS        int64
	TargetID  []byte
}

// NewDataHeader 校验并构造 DataHeader（群聊/单聊统一 AAD 与签名的入口）。
// channelID 归一化大写；senderID 8B、msgID 16B；targetID 为空或 8B；kind ≤ 255（编码为 1B）。
func NewDataHeader(channelID string, senderID, msgID []byte, keyID, kind uint32, ts int64, targetID []byte) (DataHeader, error) {
	ch, err := normalizeChannelID(channelID)
	if err != nil {
		return DataHeader{}, err
	}
	if len(senderID) != 8 {
		return DataHeader{}, fmt.Errorf("%w: sender id must be 8 bytes", ErrInvalidInput)
	}
	if len(msgID) != 16 {
		return DataHeader{}, fmt.Errorf("%w: msg id must be 16 bytes", ErrInvalidInput)
	}
	if kind > 255 {
		return DataHeader{}, fmt.Errorf("%w: kind must fit in one byte", ErrInvalidInput)
	}
	if len(targetID) != 0 && len(targetID) != 8 {
		return DataHeader{}, fmt.Errorf("%w: target id must be 0 or 8 bytes", ErrInvalidInput)
	}
	return DataHeader{
		ChannelID: ch,
		SenderID:  append([]byte(nil), senderID...),
		MsgID:     append([]byte(nil), msgID...),
		KeyID:     keyID,
		Kind:      kind,
		TS:        ts,
		TargetID:  append([]byte(nil), targetID...),
	}, nil
}

func (h DataHeader) encode() []byte {
	out := make([]byte, 0, 16+8+16+4+1+8+1+len(h.TargetID))
	out = append(out, []byte(h.ChannelID)...)
	out = append(out, h.SenderID...)
	out = append(out, h.MsgID...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], h.KeyID)
	out = append(out, b4[:]...)
	out = append(out, byte(h.Kind))
	var b8 [8]byte
	binary.BigEndian.PutUint64(b8[:], uint64(h.TS))
	out = append(out, b8[:]...)
	out = append(out, byte(len(h.TargetID)))
	out = append(out, h.TargetID...)
	return out
}

// DataAAD 构造 Data 帧 AAD。
func DataAAD(h DataHeader) []byte {
	aad := make([]byte, 0, len(DomainData)+64)
	aad = append(aad, []byte(DomainData)...)
	return append(aad, h.encode()...)
}

// DataSignInput 构造 Data 帧签名原文（含密文）。
func DataSignInput(h DataHeader, ciphertext []byte) []byte {
	in := DataAAD(h)
	return append(in, ciphertext...)
}

// SignData 对 BLAKE3(sign_input) 签名。
func SignData(priv []byte, h DataHeader, ciphertext []byte) []byte {
	return Sign(priv, B3(DataSignInput(h, ciphertext)))
}

// VerifyData 验证 Data 帧签名。
func VerifyData(pub []byte, h DataHeader, ciphertext, sig []byte) bool {
	return Verify(pub, B3(DataSignInput(h, ciphertext)), sig)
}

// HelloSignInput 构造 Hello 自签名原文。
func HelloSignInput(seq uint32, channelID string, memberID, deviceID, edPub, xPub, nonce []byte, ts int64) []byte {
	out := make([]byte, 0, 64+32+32+32+16)
	out = append(out, []byte(DomainHello)...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], seq)
	out = append(out, b4[:]...)
	out = append(out, []byte(channelID)...)
	out = append(out, memberID...)
	out = append(out, deviceID...)
	out = append(out, edPub...)
	out = append(out, xPub...)
	out = append(out, nonce...)
	var b8 [8]byte
	binary.BigEndian.PutUint64(b8[:], uint64(ts))
	out = append(out, b8[:]...)
	return out
}

// SignHello 对 Hello 原文的 BLAKE3 摘要签名。
func SignHello(priv []byte, seq uint32, channelID string, memberID, deviceID, edPub, xPub, nonce []byte, ts int64) []byte {
	return Sign(priv, B3(HelloSignInput(seq, channelID, memberID, deviceID, edPub, xPub, nonce, ts)))
}

// VerifyHello 验证 Hello 自签名。
func VerifyHello(pub []byte, seq uint32, channelID string, memberID, deviceID, edPub, xPub, nonce []byte, ts int64, sig []byte) bool {
	return Verify(pub, B3(HelloSignInput(seq, channelID, memberID, deviceID, edPub, xPub, nonce, ts)), sig)
}
