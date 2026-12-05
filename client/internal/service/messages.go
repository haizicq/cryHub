package service

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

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

// Send 加密一条文本消息并写入本地 outbox；返回时 state="sending"，送达由 message:state 推进。
func (s *Messages) Send(channelID, text string, replyTo *string) (Message, error) {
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

	inner, encErr := encodeTextBody(text, reply)
	if encErr != nil {
		return Message{}, encErr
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
	ct, err := crypto.Seal(crypto.MsgKey(key, ch.KeyID), inner, crypto.DataAAD(h))
	if err != nil {
		return Message{}, WrapError(err)
	}
	if err := st.InsertMessage(ch.PK, store.Message{
		MsgID: msgID[:], SenderID: selfID, KeyID: ch.KeyID, Kind: wire.KindText, TS: ts, Body: inner, State: stateSending,
	}); err != nil {
		return Message{}, WrapError(err)
	}
	if err := st.AddOutbox(ch.PK, packEnvelope(msgID[:], ct), int(wire.KindText), ts); err != nil {
		return Message{}, WrapError(err)
	}

	dto := c.messageDTO(ch, store.Message{
		MsgID: msgID[:], SenderID: selfID, KeyID: ch.KeyID, Kind: wire.KindText, TS: ts, Body: inner, State: stateSending,
	}, selfID, text, reply)
	c.bus.Emit(EventMessageNew, dto)
	if ob := c.outboxWorker(); ob != nil {
		ob.kick()
	}
	return dto, nil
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
	if before != nil && *before != "" {
		fetch = 1000
	}
	list, err := st.ListMessages(ch.PK, fetch)
	if err != nil {
		return MessagePage{}, WrapError(err)
	}
	start := 0
	if before != nil && *before != "" {
		start = len(list)
		for i, m := range list {
			if uuidString(m.MsgID) == *before {
				start = i + 1
				break
			}
		}
	}
	if start > len(list) {
		start = len(list)
	}
	rest := list[start:]
	hasMore := len(rest) > limit
	if hasMore {
		rest = rest[:limit]
	}
	items := make([]Message, 0, len(rest))
	for _, m := range rest {
		text, reply := decodeTextBody(m.Body)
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

// Recall 撤回消息：本地置 recalled，并广播 RECALL 控制帧。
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
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return errorf("信道不存在")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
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
	if err := st.AddOutbox(ch.PK, packEnvelope(msgID[:], ct), int(wire.KindRecall), ts); err != nil {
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

// MarkRead 发送已读回执（M3 链路：事件 + 中继广播）。
func (s *Messages) MarkRead(channelID, messageID string) error {
	c := s.core
	c.Touch()
	if _, err := parseUUID(messageID); err != nil {
		return NewAppError(CodeInternal, "消息 ID 无效")
	}
	c.bus.Emit(EventReadUpdate, map[string]any{
		"channelId": channelID,
		"memberId":  c.selfMemberID(),
		"messageId": messageID,
		"ts":        c.opts.Now().UnixMilli(),
	})
	return nil
}

// Search 在本地解密后做内存子串检索（docs/04：不建明文索引）。
func (s *Messages) Search(query string, limit int) ([]MessageHit, error) {
	c := s.core
	c.Touch()
	query = strings.TrimSpace(query)
	if query == "" {
		return []MessageHit{}, nil
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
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
	lower := strings.ToLower(query)
	var hits []MessageHit
	for _, ch := range channels {
		list, err := st.ListMessages(ch.PK, 500)
		if err != nil {
			continue
		}
		for _, m := range list {
			if m.Kind != wire.KindText {
				continue
			}
			text, reply := decodeTextBody(m.Body)
			idx := strings.Index(strings.ToLower(text), lower)
			if idx < 0 {
				continue
			}
			hits = append(hits, MessageHit{
				Message: c.messageDTO(&ch, m, selfID, text, reply),
				Snippet: snippet(text, idx, utf8.RuneCountInString(query)),
			})
			if len(hits) >= limit {
				return hits, nil
			}
		}
	}
	return hits, nil
}

// messageDTO 组装消息 DTO；text/reply 由调用方解密后传入，密文与密钥不出本包。
func (c *Core) messageDTO(ch *store.Channel, m store.Message, selfID, text string, reply []byte) Message {
	dto := Message{
		ID:         uuidString(m.MsgID),
		ChannelID:  ch.ID,
		SenderID:   m.SenderID,
		SenderName: shortID(m.SenderID),
		Kind:       int(m.Kind),
		TS:         m.TS,
		State:      messageStateName(m.State),
		Mine:       m.SenderID == selfID,
	}
	if dto.Mine {
		dto.SenderName = "我"
	}
	switch m.Kind {
	case wire.KindText:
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
	return dto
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

func encodeTextBody(text string, reply []byte) ([]byte, *AppError) {
	if strings.ContainsRune(text, 0) {
		return nil, NewAppError(CodeInternal, "消息不能包含 NUL 字符")
	}
	body := []byte(text)
	if len(reply) == 16 {
		body = append(body, 0)
		body = append(body, reply...)
	}
	return body, nil
}

func decodeTextBody(body []byte) (string, []byte) {
	if len(body) >= 17 && body[len(body)-17] == 0 {
		return string(body[:len(body)-17]), body[len(body)-16:]
	}
	return string(body), nil
}

func packEnvelope(msgID, ct []byte) []byte {
	out := make([]byte, 0, 16+len(ct))
	out = append(out, msgID...)
	return append(out, ct...)
}

func unpackEnvelope(b []byte) ([]byte, []byte, error) {
	if len(b) < 17 {
		return nil, nil, fmt.Errorf("service: bad outbox envelope")
	}
	return b[:16], b[16:], nil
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

func snippet(text string, byteIdx, runeLen int) string {
	runes := []rune(text)
	// byteIdx 来自小写文本的字节下标；用近似窗口避免超长片段。
	start := byteIdx - 20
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
