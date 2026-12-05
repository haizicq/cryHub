package relayclient

import (
	"errors"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// SendSealedTo 发送一条定向（target_id）的已加密 Data 帧。
//
// 用途：密钥轮换的逐成员 SealedBox 单播（docs/02 §7.2）。密文由 service 层用
// 旧信道密钥加密、并已用目标成员公钥封装；本方法只补 sender_id、target_id 和
// Ed25519 签名，不接触任何明文或密钥。
func (c *Client) SendSealedTo(targetID, msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error {
	if len(targetID) != 8 {
		return errors.New("relayclient: target id must be 8 bytes")
	}
	if len(msgID) != 16 {
		return errors.New("relayclient: msg id must be 16 bytes")
	}
	if len(ciphertext) == 0 {
		return wire.ErrEmptyBody
	}
	if len(ciphertext) > wire.MaxFrameBytes {
		return wire.ErrFrameTooLarge
	}
	if !validKind(kind) {
		return errors.New("relayclient: kind out of range")
	}
	h := crypto.DataHeader{
		ChannelID: c.cfg.ChannelID,
		SenderID:  c.memberID,
		MsgID:     msgID,
		KeyID:     keyID,
		Kind:      kind,
		TS:        ts,
		TargetID:  targetID,
	}
	sig := crypto.SignData(c.cfg.Identity.Ed25519Priv, h, ciphertext)
	return c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
		ChannelId:  c.cfg.ChannelID,
		SenderId:   c.memberID,
		MsgId:      msgID,
		KeyId:      keyID,
		Kind:       kind,
		Ts:         ts,
		TargetId:   targetID,
		Ciphertext: ciphertext,
		Sig:        sig,
	}}})
}
