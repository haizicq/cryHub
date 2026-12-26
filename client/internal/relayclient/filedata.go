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
//   - 入站：client.go 的 deliverData 统一校验/解密后，把文件类 kind 2..5 的明文载荷交给 transfer 状态机。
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
	if len(ct) > wire.MaxFrameBytes {
		return wire.ErrFrameTooLarge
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

// SetInboundFileDataHandler 注册文件帧处理器；handler 串行调用，必须快速返回。
// 注册前缓存的入站文件帧（如提前到达的 FILE_OFFER）会按序回放。
func (c *Client) SetInboundFileDataHandler(fn func(transfer.Inbound)) {
	c.mu.Lock()
	c.onFileData = fn
	pending := c.pendingFile
	c.pendingFile = nil
	c.mu.Unlock()
	if fn == nil || len(pending) == 0 {
		return
	}
	c.fileMu.Lock()
	for _, in := range pending {
		fn(in)
	}
	c.fileMu.Unlock()
}
