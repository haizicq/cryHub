package security

import (
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"

	"cryhub/shared/crypto"
)

// RotationReason 与 docs/02 §7.3 的触发规则一一对应（wire 值 1 字节）。
type RotationReason uint8

const (
	// RotateManual 是 Owner 手动轮换。
	RotateManual RotationReason = 0
	// RotateMemberRemoved 是移除成员后的强制轮换。
	RotateMemberRemoved RotationReason = 1
	// RotateMemberJoined 是新成员加入后的默认轮换。
	RotateMemberJoined RotationReason = 2
	// RotateScheduled 是定期轮换（默认关闭）。
	RotateScheduled RotationReason = 3
	// RotateCompromised 是疑似密钥泄露后的紧急轮换。
	RotateCompromised RotationReason = 4
)

// Valid 判断 reason 是否在协议已知取值内。
func (r RotationReason) Valid() bool { return r <= RotateCompromised }

// RotationPayloadSize 是 docs/02 §7.2 内层载荷固定长度：
// newKeyID(4) ‖ newKey(32) ‖ effectiveFrom(8) ‖ reason(1)。
const RotationPayloadSize = 4 + 32 + 8 + 1

// Rotation 是一次信道密钥轮换。
type Rotation struct {
	// KeyID 是新密钥的 4 字节版本标识（大端值）。
	KeyID uint32
	// Key 是 32 字节新信道密钥，只在内存中传递。
	Key []byte
	// EffectiveFrom 是 Unix 毫秒；同时作为单调 epoch，接收端必须严格递增才接受。
	EffectiveFrom int64
	// Reason 是轮换原因。
	Reason RotationReason
}

// Validate 校验轮换字段，尤其要求 keyID = KeyID(Key)，防止封装错钥。
func (r Rotation) Validate() error {
	if len(r.Key) != 32 {
		return ErrInvalidRotation
	}
	if r.EffectiveFrom <= 0 {
		return ErrInvalidRotation
	}
	if !r.Reason.Valid() {
		return ErrInvalidRotation
	}
	if crypto.KeyID(r.Key) != r.KeyID {
		return ErrInvalidRotation
	}
	return nil
}

// EncodeRotation 按 docs/02 §7.2 编码为固定 45 字节（多字节大端）。
func EncodeRotation(r Rotation) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	out := make([]byte, RotationPayloadSize)
	binary.BigEndian.PutUint32(out[0:4], r.KeyID)
	copy(out[4:36], r.Key)
	binary.BigEndian.PutUint64(out[36:44], uint64(r.EffectiveFrom))
	out[44] = byte(r.Reason)
	return out, nil
}

// DecodeRotation 解析轮换载荷；长度、reason 或 keyID 不匹配一律拒绝。
func DecodeRotation(b []byte) (Rotation, error) {
	if len(b) != RotationPayloadSize {
		return Rotation{}, ErrInvalidRotation
	}
	r := Rotation{
		KeyID:         binary.BigEndian.Uint32(b[0:4]),
		Key:           append([]byte(nil), b[4:36]...),
		EffectiveFrom: int64(binary.BigEndian.Uint64(b[36:44])),
		Reason:        RotationReason(b[44]),
	}
	if err := r.Validate(); err != nil {
		return Rotation{}, err
	}
	return r, nil
}

// MemberKey 是 SealedBox 单播的目标成员。
type MemberKey struct {
	MemberID  []byte
	X25519Pub []byte
}

// SealRotation 用接收方 X25519 公钥封装轮换载荷。
// AAD 固定为 "cryhub/v1/rotate"‖channelID‖recipientID（shared/crypto.RotateAAD）。
func SealRotation(recipient MemberKey, channelID string, r Rotation) ([]byte, error) {
	if len(recipient.MemberID) != 8 || len(recipient.X25519Pub) != 32 {
		return nil, ErrInvalidMember
	}
	payload, err := EncodeRotation(r)
	if err != nil {
		return nil, err
	}
	return crypto.SealBoxRecipient(recipient.X25519Pub, payload, crypto.RotateAAD(channelID, recipient.MemberID))
}

// OpenRotation 用本机 X25519 私钥解封轮换载荷。
// 被移除成员不在分发名单内，拿不到 box；即使拿到别人的 box，AAD 中的 recipientID 也不匹配。
func OpenRotation(recipientPriv []byte, channelID string, recipientID []byte, box []byte) (Rotation, error) {
	if len(recipientPriv) != 32 || len(recipientID) != 8 || len(box) == 0 {
		return Rotation{}, ErrInvalidMember
	}
	plain, err := crypto.OpenBoxRecipient(recipientPriv, box, crypto.RotateAAD(channelID, recipientID))
	if err != nil {
		return Rotation{}, err
	}
	defer crypto.Zero(plain)
	return DecodeRotation(plain)
}

// SealRotationForMembers 为所有目标成员各封装一份；返回值以 16 hex memberID 为键。
// 重复 memberID、非法公钥会整体失败（不做静默跳过，避免漏发）。
func SealRotationForMembers(members []MemberKey, channelID string, r Rotation) (map[string][]byte, error) {
	out := make(map[string][]byte, len(members))
	seen := make(map[string][]byte, len(members))
	for _, m := range members {
		if len(m.MemberID) != 8 || len(m.X25519Pub) != 32 {
			return nil, ErrInvalidMember
		}
		id := hex.EncodeToString(m.MemberID)
		if prev, ok := seen[id]; ok {
			if subtle.ConstantTimeCompare(prev, m.X25519Pub) != 1 {
				return nil, ErrInvalidMember
			}
			continue
		}
		seen[id] = m.X25519Pub
		box, err := SealRotation(m, channelID, r)
		if err != nil {
			return nil, err
		}
		out[id] = box
	}
	return out, nil
}
