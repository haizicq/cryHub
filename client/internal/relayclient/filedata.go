package relayclient

import (
	"errors"
	"fmt"
	"time"

	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// 本文件是 relayclient 与 transfer 之间的唯一接缝：
//   - 出站：transfer 提交明文载荷，这里负责 Data 帧的加密/签名/发送（协议契约不变）；
//   - 入站：这里按 kind 2..5 分流、验签、解密，再把明文载荷交给 transfer 状态机。
//
// 协议约束（docs/03 §3.3）：target_id 只允许 FILE_CTRL 等白名单 kind；FILE_CHUNK 不携带 target_id。

// ErrBadFileKind 表示非文件类 kind 被提交给文件发送通道。
var ErrBadFileKind = errors.New("relayclient: not a file data kind")

func isFileKind(kind uint32) bool {
	switch kind {
	case wire.KindFileOffer, wire.KindFileChunk, wire.KindFileEnd, wire.KindFileCtrl:
		return true
	default:
		return false
	}
}

// SendFileData 加密并发送一条文件类 Data 帧（实现 transfer.Transport）。
func (c *Client) SendFileData(kind uint32, payload []byte, targetID []byte) error {
	return c.sendFileData(kind, payload, targetID, nil)
}

// SendFileDataWithID 用调用方指定的 msgID 发送文件帧（OFFER 需要稳定 msgID 供 UI 关联消息）。
func (c *Client) SendFileDataWithID(kind uint32, payload, targetID, msgID []byte) error {
	if len(msgID) != 16 {
		return errors.New("relayclient: msg id must be 16 bytes")
	}
	return c.sendFileData(kind, payload, targetID, msgID)
}

func (c *Client) sendFileData(kind uint32, payload []byte, targetID, msgID []byte) error {
	if !isFileKind(kind) {
		return ErrBadFileKind
	}
	if len(payload) == 0 {
		return errors.New("relayclient: empty file payload")
	}
	if len(targetID) > 0 && !wire.TargetAllowed(kind) {
		return fmt.Errorf("%w: target_id not allowed for kind %d", ErrBadFileKind, kind)
	}
	if len(msgID) != 16 {
		id, err := ids.UUIDv7()
		if err != nil {
			return err
		}
		msgID = id[:]
	}
	ts := time.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: c.cfg.ChannelID,
		SenderID:  c.memberID,
		MsgID:     msgID[:],
		KeyID:     c.cfg.KeyID,
		Kind:      kind,
		TS:        ts,
		TargetID:  targetID,
	}
	key := crypto.MsgKey(c.cfg.ChannelKey, c.cfg.KeyID)
	ct, err := crypto.Seal(key, payload, crypto.DataAAD(h))
	if err != nil {
		return err
	}
	sig := crypto.SignData(c.cfg.Identity.Ed25519Priv, h, ct)
	return c.send(&wirepb.ClientFrame{Seq: c.nextSeq(), Body: &wirepb.ClientFrame_Data{Data: &wirepb.Data{
		ChannelId:  c.cfg.ChannelID,
		SenderId:   c.memberID,
		MsgId:      msgID,
		KeyId:      c.cfg.KeyID,
		Kind:       kind,
		Ts:         ts,
		Ciphertext: ct,
		Sig:        sig,
		TargetId:   targetID,
	}}})
}

// SelfMemberID 返回自身成员 ID（8B），实现 transfer.Transport。
func (c *Client) SelfMemberID() []byte { return c.memberID }

// SetInboundFileDataHandler 注册文件帧处理器；handler 在接收协程内串行调用，必须快速返回。
func (c *Client) SetInboundFileDataHandler(fn func(transfer.Inbound)) {
	c.mu.Lock()
	c.onFileData = fn
	c.mu.Unlock()
}

// handleInboundFileData 尝试把一条 Data 帧当作文件帧处理；返回 true 表示已消费（无论成功/丢弃）。
func (c *Client) handleInboundFileData(d *wirepb.Data) bool {
	if d == nil || !isFileKind(d.Kind) {
		return false
	}
	c.mu.RLock()
	fn := c.onFileData
	pub := c.pubs[string(d.SenderId)]
	c.mu.RUnlock()
	if fn == nil {
		return true // 未接线：静默丢弃，避免落入文本消息回调
	}
	if len(d.Ciphertext) == 0 {
		return true
	}
	h := crypto.DataHeader{
		ChannelID: d.ChannelId,
		SenderID:  d.SenderId,
		MsgID:     d.MsgId,
		KeyID:     d.KeyId,
		Kind:      d.Kind,
		TS:        d.Ts,
		TargetID:  d.TargetId,
	}
	if pub != nil && len(d.Sig) > 0 && !crypto.VerifyData(pub, h, d.Ciphertext, d.Sig) {
		c.log.Warn("file frame signature verification failed", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
		return true
	}
	key := c.keyFor(d.KeyId)
	if key == nil {
		return true
	}
	pt, err := crypto.Open(key, d.Ciphertext, crypto.DataAAD(h))
	if err != nil {
		c.log.Warn("file frame decrypt failed", "sender", fmt.Sprintf("%x", d.SenderId), "kind", d.Kind)
		return true
	}
	fn(transfer.Inbound{
		SenderID: d.SenderId,
		KeyID:    d.KeyId,
		MsgID:    d.MsgId,
		Kind:     d.Kind,
		TS:       d.Ts,
		TargetID: d.TargetId,
		Payload:  pt,
	})
	return true
}
