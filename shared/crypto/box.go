package crypto

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/curve25519"
)

func randRead(b []byte) error {
	_, err := rand.Read(b)
	return err
}

// SealBoxRecipient 用接收方 X25519 公钥封装数据，输出 ephPub(32)||nonce(24)||ct。
func SealBoxRecipient(recipientPub, plaintext, aad []byte) ([]byte, error) {
	if len(recipientPub) != 32 {
		return nil, fmt.Errorf("%w: recipient pub must be 32 bytes", ErrInvalidInput)
	}
	ephPriv := make([]byte, 32)
	if err := randRead(ephPriv); err != nil {
		return nil, err
	}
	ephPub, err := curve25519.X25519(ephPriv, curve25519.Basepoint)
	if err != nil {
		return nil, err
	}
	shared, err := curve25519.X25519(ephPriv, recipientPub)
	if err != nil {
		return nil, err
	}
	key, err := HKDF(shared, nil, DomainRotate, 32)
	Zero(shared)
	Zero(ephPriv)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, 24)
	if err := randRead(nonce); err != nil {
		return nil, err
	}
	fullAAD := append(append([]byte(nil), aad...), ephPub...)
	ct, err := SealWithNonce(key, nonce, plaintext, fullAAD)
	Zero(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 32+24+len(ct))
	out = append(out, ephPub...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// OpenBoxRecipient 解封 SealedBox。
func OpenBoxRecipient(recipientPriv, box, aad []byte) ([]byte, error) {
	if len(recipientPriv) != 32 || len(box) < 32+24+16 {
		return nil, ErrDecrypt
	}
	ephPub := box[:32]
	nonce := box[32:56]
	ct := box[56:]
	shared, err := curve25519.X25519(recipientPriv, ephPub)
	if err != nil {
		return nil, ErrDecrypt
	}
	key, err := HKDF(shared, nil, DomainRotate, 32)
	Zero(shared)
	if err != nil {
		return nil, ErrDecrypt
	}
	defer Zero(key)
	fullAAD := append(append([]byte(nil), aad...), ephPub...)
	return OpenWithNonce(key, nonce, ct, fullAAD)
}

// RotateAAD 构造轮换单播的 AAD（含 channelID、recipientID；ephPub 由 SealBox 追加）。
func RotateAAD(channelID string, recipientID []byte) []byte {
	out := make([]byte, 0, len(DomainRotate)+16+8)
	out = append(out, []byte(DomainRotate)...)
	out = append(out, []byte(channelID)...)
	out = append(out, recipientID...)
	return out
}

// SASMember 是参与 SAS 计算的成员。
type SASMember struct {
	MemberID   []byte
	Ed25519Pub []byte
}

// SAS 计算 6 组 4 位十进制短认证串，成员顺序不影响结果。
// 词表映射为 P2；本期输出数字串，格式与文档一致：6 组 × 0..2047。
func SAS(members []SASMember) string {
	sorted := append([]SASMember(nil), members...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].MemberID, sorted[j].MemberID) < 0
	})
	parts := [][]byte{[]byte(DomainSAS)}
	for _, m := range sorted {
		parts = append(parts, m.MemberID, m.Ed25519Pub)
	}
	d := B3(parts...)
	groups := make([]string, 6)
	for i := 0; i < 6; i++ {
		v := binary.BigEndian.Uint16(d[i*2 : i*2+2])
		groups[i] = fmt.Sprintf("%04d", v%2048)
	}
	return strings.Join(groups, "-")
}

// Invite 是信道邀请包（链接 / .cryhub 文件 / 二维码同源）。
type Invite struct {
	RelayAddr        string `json:"relay"`
	ChannelID        string `json:"channel_id"`
	ChannelKey       []byte `json:"channel_key"`
	ExpiresAt        int64  `json:"expires_at"`
	OwnerFingerprint string `json:"owner_fp"`
}

const inviteFileMagic = "CRYHUB-INVITE\n"

// Validate 校验邀请字段与 channelID 是否匹配。
func (inv Invite) Validate() error {
	if inv.RelayAddr == "" {
		return errors.New("crypto: invite missing relay address")
	}
	if len(inv.ChannelKey) != 32 {
		return errors.New("crypto: invite channel key must be 32 bytes")
	}
	if inv.ChannelID == "" {
		inv.ChannelID = ChannelID(inv.ChannelKey)
	}
	if ChannelID(inv.ChannelKey) != inv.ChannelID {
		return errors.New("crypto: invite channel id does not match key")
	}
	if inv.ExpiresAt > 0 && time.Now().Unix() > inv.ExpiresAt {
		return errors.New("crypto: invite expired")
	}
	return nil
}

// EncodeInviteLink 编码为 cryhub://invite/<base64url(json)>。
func EncodeInviteLink(inv Invite) (string, error) {
	if err := inv.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	return "cryhub://invite/" + base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeInviteLink 解析邀请链接。
func DecodeInviteLink(link string) (Invite, error) {
	var inv Invite
	const prefix = "cryhub://invite/"
	if !strings.HasPrefix(link, prefix) {
		return inv, errors.New("crypto: invalid invite link")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(link, prefix))
	if err != nil {
		return inv, fmt.Errorf("crypto: decode invite: %w", err)
	}
	if err := json.Unmarshal(b, &inv); err != nil {
		return inv, fmt.Errorf("crypto: parse invite: %w", err)
	}
	if err := inv.Validate(); err != nil {
		return inv, err
	}
	return inv, nil
}

// MarshalInviteFile 生成 .cryhub 文件内容。
func MarshalInviteFile(inv Invite) ([]byte, error) {
	if err := inv.Validate(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(inv)
	if err != nil {
		return nil, err
	}
	return append([]byte(inviteFileMagic), b...), nil
}

// ParseInviteFile 解析 .cryhub 文件。
func ParseInviteFile(b []byte) (Invite, error) {
	var inv Invite
	if !bytes.HasPrefix(b, []byte(inviteFileMagic)) {
		return inv, errors.New("crypto: invalid invite file")
	}
	if err := json.Unmarshal(bytes.TrimPrefix(b, []byte(inviteFileMagic)), &inv); err != nil {
		return inv, fmt.Errorf("crypto: parse invite file: %w", err)
	}
	if err := inv.Validate(); err != nil {
		return inv, err
	}
	return inv, nil
}
