package service

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

// Messages 实现 docs/09 §2 的 MessageApi。
type Messages struct {
	core *Core
}

// NewMessages 构造消息服务。
func NewMessages(core *Core) *Messages { return &Messages{core: core} }

// validateTTLSec 校验阅后即焚时长（1..30 秒）。
func validateTTLSec(ttlSec int) *AppError {
	if ttlSec < 1 || ttlSec > 30 {
		return NewAppError(CodeInternal, "阅后即焚时长必须为 1–30 秒")
	}
	return nil
}

// Send 加密一条文本消息并写入本地 outbox。有在线成员时立即尝试发送（state="sending"）；
// 无成员在线时保留为待接收（state="pending"），待检测到成员上线自动重发，超过 72 小时未接收标记为失败。
func (s *Messages) Send(channelID, text string, replyTo *string) (Message, error) {
	return s.send(channelID, text, replyTo, 0)
}

// SendEphemeral 发送阅后即焚文本（ttlSec 1..30 秒）：校验与 Send 完全一致，额外把 CHX1 TTL 后缀写入内层明文。
func (s *Messages) SendEphemeral(channelID, text string, replyTo *string, ttlSec int) (Message, error) {
	if err := validateTTLSec(ttlSec); err != nil {
		return Message{}, err
	}
	return s.send(channelID, text, replyTo, ttlSec)
}

func (s *Messages) send(channelID, text string, replyTo *string, ttlSec int) (Message, error) {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return Message{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	if strings.TrimSpace(text) == "" {
		return Message{}, NewAppError(CodeEmptyBody, "消息内容为空")
	}
	if len([]byte(text)) > wire.MaxMessageBytes {
		return Message{}, NewAppError(CodeFrameTooLarge, "单条消息不能超过 64 KiB")
	}
	var reply []byte
	if replyTo != nil && *replyTo != "" {
		id, err := parseUUID(*replyTo)
		if err != nil {
			return Message{}, NewAppError(CodeInternal, "引用消息 ID 无效")
		}
		reply = id
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Message{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if c.migrating {
		c.mu.Unlock()
		return Message{}, NewAppError(CodeInternal, "正在迁移数据，请稍候")
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Message{}, errorf("信道不存在")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return Message{}, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	// 无成员在线时也允许发送：消息以待接收状态入 outbox，等待成员上线后自动重发。
	// 先尽力建连（准入成功会同步 Joined.roster），以判断当前是否已有在线成员。
	initialState := statePending
	if c.ensureOnlineForSend(channelID) == nil {
		initialState = stateSending
	}

	inner, encErr := encodeTextBody(text, reply, ttlSec)
	if encErr != nil {
		return Message{}, encErr
	}
	wireBody, err := c.encryptChatBody(st, channelID, inner)
	if err != nil {
		return Message{}, err
	}
	msgID, err := ids.UUIDv7()
	if err != nil {
		return Message{}, WrapError(err)
	}
	ts := c.opts.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  mustHex(selfID),
		MsgID:     msgID[:],
		KeyID:     ch.KeyID,
		Kind:      wire.KindText,
		TS:        ts,
	}
	ct, err := crypto.Seal(crypto.MsgKey(key, ch.KeyID), wireBody, crypto.DataAAD(h))
	if err != nil {
		return Message{}, WrapError(err)
	}
	msg := store.Message{
		MsgID: msgID[:], SenderID: selfID, KeyID: ch.KeyID, Kind: wire.KindText, TS: ts, LocalTs: ts, Body: wireBody, State: initialState,
		TTLSec: ttlSec, BurnState: store.BurnStateNone,
	}
	if ttlSec > 0 {
		msg.BurnState = store.BurnStateCounting
		msg.BurnAnchorTS = ts
		msg.BurnAt = ts + int64(ttlSec)*1000
	}
	if err := st.InsertMessage(ch.PK, msg); err != nil {
		return Message{}, WrapError(err)
	}
	if err := st.AddOutbox(ch.PK, packEnvelope(ch.KeyID, msgID[:], ct), int(wire.KindText), ts); err != nil {
		return Message{}, WrapError(err)
	}

	dto := c.messageDTO(ch, msg, selfID, text, reply)
	c.bus.Emit(EventMessageNew, dto)
	c.emitMessageDebug(ch.ID, dto.ID, selfID, nil, "out", wireBody, ts)
	if ttlSec > 0 {
		c.kickBurn()
	}
	if ob := c.outboxWorker(); ob != nil {
		ob.kick()
	}
	return dto, nil
}

// SendDirect 加密一条定向单聊文本并写入本地 outbox。
// 对方不在线时仍可发送（待接收状态入 outbox，上线后自动重发）；本地尚无对方公钥时暂不能加密，返回 TARGET_OFFLINE。
func (s *Messages) SendDirect(channelID, targetID, text string, replyTo *string) (Message, error) {
	return s.sendDirect(channelID, targetID, text, replyTo, 0)
}

// SendDirectEphemeral 发送单聊阅后即焚文本（ttlSec 1..30 秒）：校验与 SendDirect 一致。
func (s *Messages) SendDirectEphemeral(channelID, targetID, text string, replyTo *string, ttlSec int) (Message, error) {
	if err := validateTTLSec(ttlSec); err != nil {
		return Message{}, err
	}
	return s.sendDirect(channelID, targetID, text, replyTo, ttlSec)
}

func (s *Messages) sendDirect(channelID, targetID, text string, replyTo *string, ttlSec int) (Message, error) {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return Message{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	if strings.TrimSpace(text) == "" {
		return Message{}, NewAppError(CodeEmptyBody, "消息内容为空")
	}
	if len([]byte(text)) > wire.MaxMessageBytes {
		return Message{}, NewAppError(CodeFrameTooLarge, "单条消息不能超过 64 KiB")
	}
	targetMID, err := parseMemberID(targetID)
	if err != nil {
		return Message{}, NewAppError(CodeInternal, "成员 ID 无效")
	}
	var reply []byte
	if replyTo != nil && *replyTo != "" {
		id, rerr := parseUUID(*replyTo)
		if rerr != nil {
			return Message{}, NewAppError(CodeInternal, "引用消息 ID 无效")
		}
		reply = id
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Message{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if c.migrating {
		c.mu.Unlock()
		return Message{}, NewAppError(CodeInternal, "正在迁移数据，请稍候")
	}
	st := c.st
	selfID := c.selfID
	identity := c.vault.Identity
	c.mu.Unlock()

	if targetMID == selfID {
		return Message{}, NewAppError(CodeInternal, "不能给自己发送单聊")
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Message{}, errorf("信道不存在")
	}
	target, err := st.GetMember(ch.PK, targetMID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Message{}, NewAppError(CodeInternal, "成员不存在")
		}
		return Message{}, WrapError(err)
	}
	// 目标不在线也允许发送：本地已有对方公钥即可先加密入 outbox，等待对方上线后自动重发。
	// 尽力建连刷新在线状态与成员公钥，用于决定初始状态（待接收/发送中）。
	_ = c.ensureDirectTargetOnline(channelID, targetMID)
	target, err = st.GetMember(ch.PK, targetMID)
	if err != nil || len(target.PubEd) != 32 || len(target.PubX) != 32 {
		return Message{}, NewAppError(CodeTargetOffline, "对方公钥尚未同步，暂时无法发送单聊消息")
	}
	if len(reply) == 16 {
		ok, rerr := st.MessageInConversation(ch.PK, targetMID, reply)
		if rerr != nil {
			return Message{}, WrapError(rerr)
		}
		if !ok {
			return Message{}, NewAppError(CodeInternal, "引用消息 ID 无效")
		}
	}
	initialState := statePending
	if c.presenceOf(channelID, targetMID) == MemberOnline {
		initialState = stateSending
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return Message{}, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	selfBytes := mustHex(selfID)
	targetBytes := mustHex(targetMID)
	dmKey, err := security.DMKey(identity.X25519Priv, target.PubX, key, channelID, ch.KeyID, selfBytes, targetBytes)
	if err != nil {
		return Message{}, NewAppError(CodeTargetOffline, "对方不在线或公钥尚未同步，单聊消息无法送达")
	}
	defer crypto.Zero(dmKey)

	inner, encErr := encodeTextBody(text, reply, ttlSec)
	if encErr != nil {
		return Message{}, encErr
	}
	wireBody, err := c.encryptChatBody(st, channelID, inner)
	if err != nil {
		return Message{}, err
	}
	msgID, err := ids.UUIDv7()
	if err != nil {
		return Message{}, WrapError(err)
	}
	ts := c.opts.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  selfBytes,
		MsgID:     msgID[:],
		KeyID:     ch.KeyID,
		Kind:      kindDirectText,
		TS:        ts,
		TargetID:  targetBytes,
	}
	ct, err := crypto.Seal(dmKey, wireBody, crypto.DataAAD(h))
	if err != nil {
		return Message{}, WrapError(err)
	}
	msg := store.Message{
		MsgID: msgID[:], SenderID: selfID, PeerID: targetMID, KeyID: ch.KeyID, Kind: kindDirectText,
		TS: ts, LocalTs: ts, Body: wireBody, State: initialState, TTLSec: ttlSec, BurnState: store.BurnStateNone,
	}
	if ttlSec > 0 {
		msg.BurnState = store.BurnStateCounting
		msg.BurnAnchorTS = ts
		msg.BurnAt = ts + int64(ttlSec)*1000
	}
	if err := st.InsertMessage(ch.PK, msg); err != nil {
		return Message{}, WrapError(err)
	}
	if err := st.AddOutbox(ch.PK, packEnvelopeDirect(ch.KeyID, msgID[:], targetBytes, ct), int(kindDirectText), ts); err != nil {
		return Message{}, WrapError(err)
	}
	dto := c.messageDTO(ch, msg, selfID, text, reply)
	c.bus.Emit(EventMessageNew, dto)
	peer := targetMID
	c.emitMessageDebug(ch.ID, dto.ID, selfID, &peer, "out", wireBody, ts)
	if ttlSec > 0 {
		c.kickBurn()
	}
	if ob := c.outboxWorker(); ob != nil {
		ob.kick()
	}
	return dto, nil
}

// ensureDirectTargetOnline 确保单聊目标在当前会话的在线列表中；必要时先建连再判定。
func (c *Core) ensureDirectTargetOnline(channelID, targetID string) error {
	if c.presenceOf(channelID, targetID) == MemberOnline {
		return nil
	}
	c.mu.Lock()
	sess := c.sessions[channelID]
	joined := c.joined[channelID]
	c.mu.Unlock()
	if sess == nil || !joined {
		if _, err := c.dialChannel(channelID); err != nil {
			if appErr := AsAppError(err); appErr != nil {
				return appErr
			}
			return WrapError(err)
		}
	}
	if c.presenceOf(channelID, targetID) == MemberOnline {
		return nil
	}
	return NewAppError(CodeTargetOffline, "对方不在线或公钥尚未同步，单聊消息无法送达")
}

// DMHistory 读取与 peerID 的单聊历史（与 History 同样的游标/分页规则，正序返回）。
func (s *Messages) DMHistory(channelID, peerID string, before *string, limit int) (MessagePage, error) {
	c := s.core
	c.Touch()
	peer, err := parseMemberID(peerID)
	if err != nil {
		return MessagePage{}, NewAppError(CodeInternal, "成员 ID 无效")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return MessagePage{Items: []Message{}}, nil
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return MessagePage{}, errorf("信道不存在")
	}
	fetch := limit + 1
	var list []store.Message
	var listErr error
	if before != nil && *before != "" {
		cursor, perr := parseUUID(*before)
		if perr != nil {
			return MessagePage{Items: []Message{}}, nil
		}
		list, listErr = st.ListDMMessagesBefore(ch.PK, peer, cursor, fetch)
	} else {
		list, listErr = st.ListDMMessages(ch.PK, peer, fetch)
	}
	if listErr != nil {
		return MessagePage{}, WrapError(listErr)
	}
	rest := list
	hasMore := len(rest) > limit
	if hasMore {
		rest = rest[:limit]
	}
	items := make([]Message, 0, len(rest))
	for _, m := range rest {
		body := m.Body
		if decoded, derr := c.decryptChatBody(st, ch.ID, m.Body); derr == nil {
			body = decoded
		}
		text, reply, _ := decodeTextBody(body)
		items = append(items, c.messageDTO(ch, m, selfID, text, reply))
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	page := MessagePage{Items: items, HasMore: hasMore}
	if hasMore && len(items) > 0 {
		cursor := items[0].ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// History 读取历史消息（before 为上一页最后一条的 messageId，null 表示最新一页）。
func (s *Messages) History(channelID string, before *string, limit int) (MessagePage, error) {
	c := s.core
	c.Touch()
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return MessagePage{Items: []Message{}}, nil
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return MessagePage{}, errorf("信道不存在")
	}
	fetch := limit + 1
	var list []store.Message
	var listErr error
	if before != nil && *before != "" {
		cursor, perr := parseUUID(*before)
		if perr != nil {
			return MessagePage{Items: []Message{}}, nil
		}
		list, listErr = st.ListMessagesBefore(ch.PK, cursor, fetch)
	} else {
		list, listErr = st.ListMessages(ch.PK, fetch)
	}
	if listErr != nil {
		return MessagePage{}, WrapError(listErr)
	}
	rest := list
	hasMore := len(rest) > limit
	if hasMore {
		rest = rest[:limit]
	}
	items := make([]Message, 0, len(rest))
	for _, m := range rest {
		body := m.Body
		if decoded, derr := c.decryptChatBody(st, ch.ID, m.Body); derr == nil {
			body = decoded
		}
		text, reply, _ := decodeTextBody(body)
		items = append(items, c.messageDTO(ch, m, selfID, text, reply))
	}
	// ListMessages 是倒序，UI 需要正序（保持库内 (ts desc, id desc) 的严格逆序，
	// 避免同毫秒消息排序不稳定）。
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	page := MessagePage{Items: items, HasMore: hasMore}
	if hasMore && len(items) > 0 {
		cursor := items[0].ID
		page.NextCursor = &cursor
	}
	return page, nil
}

// Recall 撤回消息：本地置 recalled，并按消息所属会话（群聊/单聊）发送 RECALL 控制帧。
func (s *Messages) Recall(channelID, messageID string) error {
	c := s.core
	c.Touch()
	target, err := parseUUID(messageID)
	if err != nil {
		return NewAppError(CodeInternal, "消息 ID 无效")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	selfID := c.selfID
	identity := c.vault.Identity
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return errorf("信道不存在")
	}
	peer, perr := st.GetMessagePeer(ch.PK, target)
	if perr != nil && !errors.Is(perr, store.ErrNotFound) {
		return WrapError(perr)
	}
	if peer != "" {
		return c.recallDirect(st, channelID, ch, peer, target, selfID, identity, messageID)
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	if err := c.ensureOnlineForSend(channelID); err != nil {
		return err
	}
	msgID, err := ids.UUIDv7()
	if err != nil {
		return WrapError(err)
	}
	ts := c.opts.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  mustHex(selfID),
		MsgID:     msgID[:],
		KeyID:     ch.KeyID,
		Kind:      wire.KindRecall,
		TS:        ts,
	}
	ct, err := crypto.Seal(crypto.MsgKey(key, ch.KeyID), target, crypto.DataAAD(h))
	if err != nil {
		return WrapError(err)
	}
	if err := st.AddOutbox(ch.PK, packEnvelope(ch.KeyID, msgID[:], ct), int(wire.KindRecall), ts); err != nil {
		return WrapError(err)
	}
	if err := st.UpdateMessageState(ch.PK, target, stateRecalled); err != nil && err != store.ErrNotFound {
		return WrapError(err)
	}
	c.bus.Emit(EventMessageState, map[string]any{
		"channelId": channelID,
		"messageId": messageID,
		"state":     MessageStateRecalled,
		"error":     nil,
	})
	if ob := c.outboxWorker(); ob != nil {
		ob.kick()
	}
	return nil
}

// recallDirect 向单聊对端发送定向 RECALL（DMKey + target_id，走 outbox 可重试）。
func (c *Core) recallDirect(st *store.Store, channelID string, ch *store.Channel, peer string, target []byte, selfID string, identity *crypto.Identity, messageID string) error {
	if err := c.ensureDirectTargetOnline(channelID, peer); err != nil {
		return err
	}
	member, err := st.GetMember(ch.PK, peer)
	if err != nil || len(member.PubX) != 32 {
		return NewAppError(CodeTargetOffline, "对方不在线或公钥尚未同步，单聊消息无法送达")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	selfBytes := mustHex(selfID)
	peerBytes := mustHex(peer)
	dmKey, err := security.DMKey(identity.X25519Priv, member.PubX, key, channelID, ch.KeyID, selfBytes, peerBytes)
	if err != nil {
		return NewAppError(CodeTargetOffline, "对方不在线或公钥尚未同步，单聊消息无法送达")
	}
	defer crypto.Zero(dmKey)
	msgID, err := ids.UUIDv7()
	if err != nil {
		return WrapError(err)
	}
	ts := c.opts.Now().UnixMilli()
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  selfBytes,
		MsgID:     msgID[:],
		KeyID:     ch.KeyID,
		Kind:      wire.KindRecall,
		TS:        ts,
		TargetID:  peerBytes,
	}
	ct, err := crypto.Seal(dmKey, target, crypto.DataAAD(h))
	if err != nil {
		return WrapError(err)
	}
	if err := st.AddOutbox(ch.PK, packEnvelopeDirect(ch.KeyID, msgID[:], peerBytes, ct), int(wire.KindRecall), ts); err != nil {
		return WrapError(err)
	}
	if err := st.UpdateMessageState(ch.PK, target, stateRecalled); err != nil && err != store.ErrNotFound {
		return WrapError(err)
	}
	c.bus.Emit(EventMessageState, map[string]any{
		"channelId": channelID,
		"messageId": messageID,
		"state":     MessageStateRecalled,
		"error":     nil,
	})
	if ob := c.outboxWorker(); ob != nil {
		ob.kick()
	}
	return nil
}

// MarkRead 标记已读并发送回执：按消息所属会话处理群聊未读/单聊未读。
func (s *Messages) MarkRead(channelID, messageID string) error {
	c := s.core
	c.Touch()
	target, err := parseUUID(messageID)
	if err != nil {
		return NewAppError(CodeInternal, "消息 ID 无效")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return errorf("信道不存在")
	}
	ts := c.opts.Now().UnixMilli()
	peer, perr := st.GetMessagePeer(ch.PK, target)
	if perr != nil && !errors.Is(perr, store.ErrNotFound) {
		return WrapError(perr)
	}
	if peer != "" {
		_ = st.ClearDMUnread(ch.PK, peer, ts)
		if updated, uerr := st.GetChannel(channelID); uerr == nil {
			c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *updated))
		}
		c.bus.Emit(EventReadUpdate, map[string]any{
			"channelId": channelID,
			"memberId":  selfID,
			"messageId": messageID,
			"ts":        ts,
		})
		c.sendDirectReadReceipt(channelID, peer, target, ts)
		return nil
	}
	_ = st.ClearChannelUnread(ch.PK)
	if updated, uerr := st.GetChannel(channelID); uerr == nil {
		c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *updated))
	}
	c.bus.Emit(EventReadUpdate, map[string]any{
		"channelId": channelID,
		"memberId":  selfID,
		"messageId": messageID,
		"ts":        ts,
	})
	c.sendReadReceipt(channelID, target, ts)
	return nil
}

// sendDirectReadReceipt 向单聊对端定向发送 READ 回执（DMKey + target_id）。
func (c *Core) sendDirectReadReceipt(channelID, peerID string, target []byte, ts int64) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	sess := c.sessions[channelID]
	selfID := c.selfID
	identity := c.vault.Identity
	c.mu.Unlock()
	targeted, ok := sess.(TargetedSession)
	if !ok || len(target) != 16 {
		return
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	member, err := st.GetMember(ch.PK, peerID)
	if err != nil || len(member.PubX) != 32 {
		return
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil || len(key) != 32 {
		return
	}
	selfBytes := mustHex(selfID)
	peerBytes := mustHex(peerID)
	dmKey, err := security.DMKey(identity.X25519Priv, member.PubX, key, channelID, ch.KeyID, selfBytes, peerBytes)
	if err != nil {
		return
	}
	defer crypto.Zero(dmKey)
	msgID, err := ids.UUIDv7()
	if err != nil {
		return
	}
	body := make([]byte, 24)
	copy(body[:16], target)
	binary.BigEndian.PutUint64(body[16:24], uint64(ts))
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  selfBytes,
		MsgID:     msgID[:],
		KeyID:     ch.KeyID,
		Kind:      wire.KindRead,
		TS:        ts,
		TargetID:  peerBytes,
	}
	ct, err := crypto.Seal(dmKey, body, crypto.DataAAD(h))
	if err != nil {
		return
	}
	_ = targeted.SendSealedTo(peerBytes, msgID[:], ch.KeyID, wire.KindRead, ts, ct)
}

// sendReadReceipt 在当前会话上尽力广播一条 READ 帧（payload = targetMsgID(16)‖ts(8)）。
// 离线/无会话时只保留本地事件，不阻塞 UI。
func (c *Core) sendReadReceipt(channelID string, target []byte, ts int64) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	sess := c.sessions[channelID]
	selfID := c.selfID
	c.mu.Unlock()
	if sess == nil || len(target) != 16 {
		return
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil || len(key) != 32 {
		return
	}
	msgID, err := ids.UUIDv7()
	if err != nil {
		return
	}
	body := make([]byte, 24)
	copy(body[:16], target)
	binary.BigEndian.PutUint64(body[16:24], uint64(ts))
	h := crypto.DataHeader{
		ChannelID: channelID,
		SenderID:  mustHex(selfID),
		MsgID:     msgID[:],
		KeyID:     ch.KeyID,
		Kind:      wire.KindRead,
		TS:        ts,
	}
	ct, err := crypto.Seal(crypto.MsgKey(key, ch.KeyID), body, crypto.DataAAD(h))
	if err != nil {
		return
	}
	_ = sess.SendSealed(msgID[:], ch.KeyID, wire.KindRead, ts, ct)
}

// normalizeSearchQuery 规范化关键词：trim、最长 128 rune、转小写；空返回 false。
func normalizeSearchQuery(query string) (string, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return "", false
	}
	runes := []rune(q)
	if len(runes) > 128 {
		runes = runes[:128]
	}
	return strings.ToLower(string(runes)), true
}

// matchSearchText 做大小写不敏感子串匹配，返回匹配起始位置（按 rune 计数）。
func matchSearchText(text, lowerQuery string) (int, bool) {
	lowerText := strings.ToLower(text)
	idx := strings.Index(lowerText, lowerQuery)
	if idx < 0 {
		return 0, false
	}
	return utf8.RuneCountInString(lowerText[:idx]), true
}

func clampSearchLimit(limit int) int {
	if limit < 1 {
		return 20
	}
	if limit > 100 {
		return 100
	}
	return limit
}

// peerDisplayName 返回单聊对端显示名：成员 alias（trim 非空）否则 shortID。
func peerDisplayName(st *store.Store, channelPK int64, peerID string) string {
	if m, err := st.GetMember(channelPK, peerID); err == nil {
		if alias := strings.TrimSpace(m.Alias); alias != "" {
			return alias
		}
	}
	return shortID(peerID)
}

func (c *Core) newMessageHit(ch *store.Channel, m store.Message, selfID, text string, reply []byte, runeIdx int, peerName string) MessageHit {
	hit := MessageHit{
		Message:      c.messageDTO(ch, m, selfID, text, reply),
		Snippet:      snippet(text, runeIdx),
		Conversation: "group",
		ChannelName:  ch.Name,
	}
	if m.PeerID != "" {
		hit.Conversation = "direct"
		pid := strings.ToLower(m.PeerID)
		hit.PeerID = &pid
		if peerName == "" {
			peerName = shortID(pid)
		}
		pn := peerName
		hit.PeerName = &pn
	}
	return hit
}

// SearchInConversation 在指定会话内做本地解密后的内存子串搜索：
// peerID=nil 只搜群聊；非 nil 只搜与指定 peer 的单聊；命中按 ts DESC 返回。
func (s *Messages) SearchInConversation(channelID string, peerID *string, query string, limit int) ([]MessageHit, error) {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return nil, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	peer := ""
	if peerID != nil {
		norm, err := parseMemberID(*peerID)
		if err != nil {
			return nil, NewAppError(CodeInternal, "成员 ID 无效")
		}
		peer = norm
	}
	lower, ok := normalizeSearchQuery(query)
	if !ok {
		return []MessageHit{}, nil
	}
	limit = clampSearchLimit(limit)
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return []MessageHit{}, nil
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return nil, NewAppError(CodeInternal, "信道不存在")
	}
	peerName := ""
	if peer != "" {
		peerName = peerDisplayName(st, ch.PK, peer)
	}
	wantKind := uint32(wire.KindText)
	if peer != "" {
		wantKind = kindDirectText
	}
	hits := make([]MessageHit, 0)
	var cursor []byte
	for {
		const pageSize = 500
		var (
			list []store.Message
			err  error
		)
		if peer == "" {
			if cursor == nil {
				list, err = st.ListMessages(ch.PK, pageSize)
			} else {
				list, err = st.ListMessagesBefore(ch.PK, cursor, pageSize)
			}
		} else {
			if cursor == nil {
				list, err = st.ListDMMessages(ch.PK, peer, pageSize)
			} else {
				list, err = st.ListDMMessagesBefore(ch.PK, peer, cursor, pageSize)
			}
		}
		if err != nil {
			return nil, WrapError(err)
		}
		for _, m := range list {
			if m.Kind != wantKind || m.State == stateRecalled || m.BurnState == store.BurnStateBurned {
				continue
			}
			body, derr := c.decryptChatBody(st, ch.ID, m.Body)
			if derr != nil {
				continue
			}
			text, reply, _ := decodeTextBody(body)
			runeIdx, matched := matchSearchText(text, lower)
			if !matched {
				continue
			}
			hits = append(hits, c.newMessageHit(ch, m, selfID, text, reply, runeIdx, peerName))
			if len(hits) >= limit {
				return hits, nil
			}
		}
		if len(list) < pageSize {
			break
		}
		cursor = append([]byte(nil), list[len(list)-1].MsgID...)
	}
	return hits, nil
}

// Search 在本地解密后做内存子串检索（docs/04：不建明文索引）。
// 覆盖全部信道的群聊消息与所有单聊消息，按 ts DESC, message.id DESC 全局排序并截断。
func (s *Messages) Search(query string, limit int) ([]MessageHit, error) {
	c := s.core
	c.Touch()
	lower, ok := normalizeSearchQuery(query)
	if !ok {
		return []MessageHit{}, nil
	}
	limit = clampSearchLimit(limit)
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return []MessageHit{}, nil
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	channels, err := st.ListChannels()
	if err != nil {
		return nil, WrapError(err)
	}
	nameCache := map[string]string{}
	hits := make([]MessageHit, 0)
	for _, ch := range channels {
		var cursor []byte
		for {
			const pageSize = 500
			list, lerr := st.ListAllMessagesBefore(ch.PK, cursor, pageSize)
			if lerr != nil {
				break
			}
			for _, m := range list {
				if (m.Kind != wire.KindText && m.Kind != kindDirectText) || m.State == stateRecalled || m.BurnState == store.BurnStateBurned {
					continue
				}
				body, derr := c.decryptChatBody(st, ch.ID, m.Body)
				if derr != nil {
					continue
				}
				text, reply, _ := decodeTextBody(body)
				runeIdx, matched := matchSearchText(text, lower)
				if !matched {
					continue
				}
				peerName := ""
				if m.PeerID != "" {
					key := fmt.Sprintf("%d:%s", ch.PK, strings.ToLower(m.PeerID))
					cached, exists := nameCache[key]
					if !exists {
						cached = peerDisplayName(st, ch.PK, strings.ToLower(m.PeerID))
						nameCache[key] = cached
					}
					peerName = cached
				}
				hits = append(hits, c.newMessageHit(&ch, m, selfID, text, reply, runeIdx, peerName))
			}
			if len(list) < pageSize {
				break
			}
			cursor = append([]byte(nil), list[len(list)-1].MsgID...)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		lt := func(m Message) int64 {
			if m.LocalTs > 0 {
				return m.LocalTs
			}
			return m.TS
		}
		if lt(hits[i].Message) != lt(hits[j].Message) {
			return lt(hits[i].Message) > lt(hits[j].Message)
		}
		return hits[i].Message.ID > hits[j].Message.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// messageDTO 组装消息 DTO；text/reply 由调用方解密后传入，密文仅在调试开关开启时经 message:debug 事件输出。
func (c *Core) messageDTO(ch *store.Channel, m store.Message, selfID, text string, reply []byte) Message {
	dto := Message{
		ID:         uuidString(m.MsgID),
		ChannelID:  ch.ID,
		SenderID:   m.SenderID,
		SenderName: shortID(m.SenderID),
		Kind:       int(m.Kind),
		TS:         m.TS,
		LocalTs:    m.LocalTs,
		State:      messageStateName(m.State),
		Mine:       m.SenderID == selfID,
		TTLSec:     m.TTLSec,
		BurnState:  burnStateName(m.BurnState),
	}
	if m.BurnState == store.BurnStateCounting && m.BurnAt > 0 {
		at := m.BurnAt
		dto.BurnAt = &at
	}
	if dto.LocalTs <= 0 {
		dto.LocalTs = m.TS
	}
	if dto.Mine {
		if nick := c.effectiveNickname(ch.ID); nick != "" {
			dto.SenderName = nick
		} else {
			dto.SenderName = "我"
		}
	} else {
		c.mu.Lock()
		st := c.st
		c.mu.Unlock()
		if st != nil {
			dto.SenderName = peerDisplayName(st, ch.PK, m.SenderID)
		}
	}
	if m.PeerID != "" {
		target := m.PeerID
		if !dto.Mine {
			target = selfID
		}
		dto.TargetID = &target
	}
	switch m.Kind {
	case wire.KindText, kindDirectText:
		t := text
		dto.Text = &t
		if len(reply) == 16 {
			ref := uuidString(reply)
			dto.ReplyTo = &ref
		}
	case wire.KindRecall:
		dto.Recalled = true
	}
	if m.State == stateRecalled {
		dto.Recalled = true
		dto.Text = nil
	}
	if m.BurnState == store.BurnStateBurned {
		// 销毁后只保留占位（ttlSec 保留、state 保持原状），正文/引用/截止时间不再输出。
		dto.Text = nil
		dto.ReplyTo = nil
		dto.Recalled = false
		dto.BurnState = BurnStateBurned
		dto.BurnAt = nil
	}
	if dto.Mine && m.Kind == wire.KindText && m.PeerID == "" {
		c.mu.Lock()
		if perMsg, ok := c.receipts[ch.ID]; ok {
			if list, ok2 := perMsg[dto.ID]; ok2 {
				dto.DeliveredTo = append([]string{}, list...)
			}
		}
		c.mu.Unlock()
	}
	return dto
}

// ensureOnlineForSend 先检查在线成员；presence 为空时尝试建连并用当前会话的
// 在线成员快照重新判断，避免解锁后首条消息被误判为 NOT_REGISTERED。
func (c *Core) ensureOnlineForSend(channelID string) error {
	c.mu.Lock()
	migrating := c.migrating
	c.mu.Unlock()
	if migrating {
		return NewAppError(CodeInternal, "正在迁移数据，请稍候")
	}
	if err := c.EnsureChannelOnline(channelID); err == nil {
		return nil
	}
	if _, err := c.dialChannel(channelID); err != nil {
		return WrapError(err)
	}
	return c.EnsureChannelOnline(channelID)
}

// Failed 返回全部信道的发送失败消息（跨群聊/单聊，按时间倒序），供失败消息列表与铃铛徽标使用。
func (s *Messages) Failed() ([]FailedMessage, error) {
	c := s.core
	c.Touch()
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return []FailedMessage{}, nil
	}
	st := c.st
	c.mu.Unlock()
	channels, err := st.ListChannels()
	if err != nil {
		return nil, WrapError(err)
	}
	now := c.opts.Now().UnixMilli()
	const timeoutMS = int64(72 * time.Hour / time.Millisecond)
	out := make([]FailedMessage, 0)
	for _, ch := range channels {
		list, lerr := st.ListMessagesByState(ch.PK, stateFailed)
		if lerr != nil {
			continue
		}
		for _, m := range list {
			item := FailedMessage{
				ID:           uuidString(m.MsgID),
				ChannelID:    ch.ID,
				ChannelName:  ch.Name,
				Conversation: "group",
				Kind:         int(m.Kind),
				TS:           m.TS,
				Reason:       "发送失败",
			}
			if now-m.TS >= timeoutMS {
				item.Reason = "超过 72 小时未接收，已标记为失败"
			}
			if m.Kind == wire.KindText || m.Kind == kindDirectText {
				if m.BurnState != store.BurnStateBurned {
					decoded := m.Body
					if plain, derr := c.decryptChatBody(st, ch.ID, m.Body); derr == nil {
						decoded = plain
					}
					text, _, _ := decodeTextBody(decoded)
					t := text
					item.Text = &t
				}
			}
			if m.PeerID != "" {
				pid := strings.ToLower(m.PeerID)
				name := peerDisplayName(st, ch.PK, pid)
				if name == "" {
					name = shortID(pid)
				}
				item.Conversation = "direct"
				item.PeerID = &pid
				item.PeerName = &name
			}
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS > out[j].TS })
	return out, nil
}

// DeleteFailed 清除单条发送失败消息（同时删除对应 outbox 待发条目）。
func (s *Messages) DeleteFailed(channelID, messageID string) error {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	msgID, err := parseUUID(messageID)
	if err != nil {
		return NewAppError(CodeInternal, "消息 ID 无效")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return errorf("信道不存在")
	}
	if _, err := st.DeleteMessageByState(ch.PK, msgID[:], stateFailed); err != nil {
		return WrapError(err)
	}
	_ = st.DeleteOutboxByMsgID(ch.PK, msgID[:])
	return nil
}

// ClearFailed 清除全部发送失败消息（跨信道/单聊）。
func (s *Messages) ClearFailed() error {
	c := s.core
	c.Touch()
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()
	channels, err := st.ListChannels()
	if err != nil {
		return WrapError(err)
	}
	for _, ch := range channels {
		if _, derr := st.DeleteMessagesByState(ch.PK, stateFailed); derr != nil {
			return WrapError(derr)
		}
	}
	return nil
}

func (c *Core) outboxWorker() *outboxWorker {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outbox
}

// ---- 文本内层格式 ----
//
// TEXT 明文 = UTF-8 文本 [+ 0x00 + refMsgID(16)]。不带引用时与 docs/03 §4 的纯文本完全一致，
// 因此与既有 e2e 明文互通；带引用时用 NUL 作为分隔符（发送侧禁止文本含 NUL）。

func encodeTextBody(text string, reply []byte, ttlSec int) ([]byte, *AppError) {
	if strings.ContainsRune(text, 0) {
		return nil, NewAppError(CodeInternal, "消息不能包含 NUL 字符")
	}
	body := []byte(text)
	if len(reply) == 16 {
		body = append(body, 0)
		body = append(body, reply...)
	}
	if ttlSec != 0 {
		if ttlSec < 1 || ttlSec > 30 {
			return nil, NewAppError(CodeInternal, "阅后即焚时长必须为 1–30 秒")
		}
		if len(body)+8 > wire.MaxMessageBytes {
			return nil, NewAppError(CodeFrameTooLarge, "单条消息不能超过 64 KiB")
		}
		// CHX1 扩展后缀（固定 8B）：00 'C''H''X''1' VER(0x01) TTL FLAGS(0x00)。
		body = append(body, 0, 'C', 'H', 'X', '1', 0x01, byte(ttlSec), 0x00)
	}
	return body, nil
}

func decodeTextBody(body []byte) (string, []byte, int) {
	ttlSec := 0
	if len(body) >= 8 {
		n := len(body)
		if body[n-8] == 0 && string(body[n-7:n-3]) == "CHX1" && body[n-3] == 0x01 {
			ttlSec = int(body[n-2])
			if ttlSec == 0 {
				ttlSec = 1
			} else if ttlSec > 30 {
				ttlSec = 30
			}
			body = body[:n-8]
		}
	}
	if len(body) >= 17 && body[len(body)-17] == 0 {
		return string(body[:len(body)-17]), body[len(body)-16:], ttlSec
	}
	return string(body), nil, ttlSec
}

// outbox 载荷格式（向后兼容旧行）：
//
//	CHOB1: "CHOB1"(5) ‖ keyID(4, 大端) ‖ msgID(16) ‖ ciphertext（群聊）
//	CHOB2: "CHOB2"(5) ‖ keyID(4, 大端) ‖ msgID(16) ‖ targetID(8) ‖ ciphertext（单聊/定向）
//
// 旧格式为 msgID(16) ‖ ciphertext，此时退回按信道当前 keyID 发送。
var outboxEnvelopeMagic = []byte("CHOB1")

var outboxEnvelopeMagicV2 = []byte("CHOB2")

func packEnvelopeDirect(keyID uint32, msgID, targetID, ct []byte) []byte {
	out := make([]byte, 0, len(outboxEnvelopeMagicV2)+4+16+8+len(ct))
	out = append(out, outboxEnvelopeMagicV2...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], keyID)
	out = append(out, b4[:]...)
	out = append(out, msgID...)
	out = append(out, targetID...)
	return append(out, ct...)
}

func packEnvelope(keyID uint32, msgID, ct []byte) []byte {
	out := make([]byte, 0, len(outboxEnvelopeMagic)+4+16+len(ct))
	out = append(out, outboxEnvelopeMagic...)
	var b4 [4]byte
	binary.BigEndian.PutUint32(b4[:], keyID)
	out = append(out, b4[:]...)
	out = append(out, msgID...)
	return append(out, ct...)
}

func unpackEnvelope(b []byte, fallbackKeyID uint32) (msgID []byte, keyID uint32, targetID []byte, ct []byte, err error) {
	const magicLen = 5
	if len(b) >= magicLen+4+16+8+1 && string(b[:magicLen]) == string(outboxEnvelopeMagicV2) {
		keyID = binary.BigEndian.Uint32(b[magicLen : magicLen+4])
		rest := b[magicLen+4:]
		return rest[:16], keyID, rest[16:24], rest[24:], nil
	}
	if len(b) >= magicLen+4+16+1 && string(b[:magicLen]) == string(outboxEnvelopeMagic) {
		keyID = binary.BigEndian.Uint32(b[magicLen : magicLen+4])
		rest := b[magicLen+4:]
		return rest[:16], keyID, nil, rest[16:], nil
	}
	if len(b) < 17 {
		return nil, 0, nil, nil, fmt.Errorf("service: bad outbox envelope")
	}
	return b[:16], fallbackKeyID, nil, b[16:], nil
}

// envelopeMsgID 从各格式的 outbox 载荷中取出帧 msgID。
func envelopeMsgID(b []byte) []byte {
	const magicLen = 5
	if len(b) >= magicLen+4+16+8 && string(b[:magicLen]) == string(outboxEnvelopeMagicV2) {
		return b[magicLen+4 : magicLen+4+16]
	}
	if len(b) >= magicLen+4+16 && string(b[:magicLen]) == string(outboxEnvelopeMagic) {
		return b[magicLen+4 : magicLen+4+16]
	}
	if len(b) >= 16 {
		return b[:16]
	}
	return nil
}

// ---- ID 工具 ----

func uuidString(b []byte) string {
	if len(b) != 16 {
		return hex.EncodeToString(b)
	}
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func parseUUID(s string) ([]byte, error) {
	clean := strings.ReplaceAll(strings.TrimSpace(s), "-", "")
	if len(clean) != 32 {
		return nil, fmt.Errorf("service: invalid uuid")
	}
	return hex.DecodeString(clean)
}

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

func snippet(text string, runeIdx int) string {
	runes := []rune(text)
	// runeIdx 是匹配位置（按 rune 计数），用近似窗口避免超长片段。
	start := runeIdx - 20
	if start < 0 {
		start = 0
	}
	if start > len(runes) {
		start = len(runes)
	}
	end := start + 60
	if end > len(runes) {
		end = len(runes)
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}
