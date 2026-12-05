package relayclient

import (
	"errors"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// SendSealed 发送一条已经完成业务加密的 Data 帧。
//
// 用途：本地 outbox 在断线重连后重发既有密文，避免「重新加密导致 msg_id / 密文漂移」。
// 密文与 msgID/ts/kind 由调用方（service 层）在入队时确定，这里只补当前会话的
// sender_id 与 Ed25519 签名，不接触任何明文。
func (c *Client) SendSealed(msgID []byte, keyID, kind uint32, ts int64, ciphertext []byte) error {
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
	}
	sig := crypto.SignData(c.cfg.Identity.Ed25519Priv, h, ciphertext)
	return c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
		ChannelId:  c.cfg.ChannelID,
		SenderId:   c.memberID,
		MsgId:      msgID,
		KeyId:      keyID,
		Kind:       kind,
		Ts:         ts,
		Ciphertext: ciphertext,
		Sig:        sig,
	}}})
}

// KeyID 返回当前会话使用的信道密钥版本。
func (c *Client) KeyID() uint32 { return c.cfg.KeyID }

// ChannelID 返回当前会话绑定的信道 ID。
func (c *Client) ChannelID() string { return c.cfg.ChannelID }

func validKind(kind uint32) bool { return kind >= wire.KindText && kind <= wire.KindChannelMeta }
