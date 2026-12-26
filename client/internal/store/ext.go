package store

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Member 是本地成员记录（别名已解密）。
type Member struct {
	MemberID     string
	PubEd        []byte
	PubX         []byte
	Alias        string
	Trust        int
	Status       int
	FirstSeen    int64
	LastSeen     int64
	TerminalType string
}

// DueOutboxItem 是一条到期待发的 outbox 记录（含 join 出来的信道信息）。
type DueOutboxItem struct {
	Outbox
	ChannelID string
	KeyID     uint32
}

// ListChannels 读取全部信道（按最近活跃倒序）。名称在内存中解密。
func (s *Store) ListChannels() ([]Channel, error) {
	rows, err := s.db.Query(`SELECT id,channel_id,name_ct,role,key_id,network_id,created_at,last_active_at,unread,muted
		FROM channels ORDER BY last_active_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var ch Channel
		var nameCT []byte
		if err := rows.Scan(&ch.PK, &ch.ID, &nameCT, &ch.Role, &ch.KeyID, &ch.NetworkID, &ch.CreatedAt, &ch.LastActiveAt, &ch.Unread, &ch.Muted); err != nil {
			return nil, err
		}
		name, err := s.open("channels", []byte(ch.ID), nameCT)
		if err != nil {
			continue // 单条损坏不拖垮列表
		}
		ch.Name = string(name)
		out = append(out, ch)
	}
	return out, rows.Err()
}

// UpdateMessageState 推进单条消息状态（sending→sent/failed/recalled）。
func (s *Store) UpdateMessageState(channelPK int64, msgID []byte, state int) error {
	res, err := s.db.Exec(`UPDATE messages SET state=? WHERE channel_pk=? AND msg_id=?`, state, channelPK, msgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AdvanceMessageState 仅在当前状态为 from 时推进到 to；返回是否实际更新。
// 用于送达回调，避免把已撤回/失败的消息覆盖回 sent。
func (s *Store) AdvanceMessageState(channelPK int64, msgID []byte, from, to int) (bool, error) {
	res, err := s.db.Exec(`UPDATE messages SET state=? WHERE channel_pk=? AND msg_id=? AND state=?`, to, channelPK, msgID, from)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DeleteChannel 删除信道的全部本地数据（消息、密钥、成员、outbox）。
//
// 只删本地行，不解密、不导出；调用方负责在删除后 VACUUM 以抹掉页级残留。
func (s *Store) DeleteChannel(channelID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var pk int64
	if err := tx.QueryRow(`SELECT id FROM channels WHERE channel_id=?`, channelID).Scan(&pk); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	for _, stmt := range []string{
		`DELETE FROM messages WHERE channel_pk=?`,
		`DELETE FROM dm_unread WHERE channel_pk=?`,
		`DELETE FROM channel_keys WHERE channel_pk=?`,
		`DELETE FROM members WHERE channel_pk=?`,
		`DELETE FROM outbox WHERE channel_pk=?`,
		`DELETE FROM channels WHERE id=?`,
	} {
		if _, err := tx.Exec(stmt, pk); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Vacuum 重建数据库文件，抹掉已删除行的页级残留。
func (s *Store) Vacuum() error {
	_, err := s.db.Exec(`VACUUM`)
	return err
}

// PutMember 写入/更新成员公钥。
func (s *Store) PutMember(channelPK int64, m Member) error {
	var aliasCT []byte
	if m.Alias != "" {
		rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), []byte(m.MemberID)...)
		ct, err := s.seal("members", rowKey, []byte(m.Alias))
		if err != nil {
			return err
		}
		aliasCT = ct
	}
	if m.FirstSeen == 0 {
		m.FirstSeen = time.Now().Unix()
	}
	terminal := strings.TrimSpace(m.TerminalType)
	if terminal == "" {
		terminal = "desktop"
	}
	_, err := s.db.Exec(`INSERT INTO members(channel_pk,member_id,pub_ed,pub_x,alias_ct,trust,status,first_seen,last_seen,terminal_type)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(channel_pk,member_id) DO UPDATE SET pub_ed=excluded.pub_ed, pub_x=excluded.pub_x,
			alias_ct=COALESCE(excluded.alias_ct, members.alias_ct), trust=excluded.trust,
			status=excluded.status, last_seen=excluded.last_seen, terminal_type=excluded.terminal_type`,
		channelPK, m.MemberID, m.PubEd, m.PubX, aliasCT, m.Trust, m.Status, m.FirstSeen, m.LastSeen, terminal)
	return err
}

// SetMemberAlias 更新成员展示昵称（来自对端 Hello/Roster 上报）；成员不存在返回 ErrNotFound。
func (s *Store) SetMemberAlias(channelPK int64, memberID, alias string) error {
	m, err := s.GetMember(channelPK, memberID)
	if err != nil {
		return err
	}
	m.Alias = alias
	return s.PutMember(channelPK, *m)
}

// ListMembers 读取信道成员（按首次见到时间升序）。
func (s *Store) ListMembers(channelPK int64) ([]Member, error) {
	rows, err := s.db.Query(`SELECT member_id,pub_ed,pub_x,alias_ct,trust,status,first_seen,COALESCE(last_seen,0),COALESCE(terminal_type,'desktop')
		FROM members WHERE channel_pk=? ORDER BY first_seen, member_id`, channelPK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		var aliasCT []byte
		if err := rows.Scan(&m.MemberID, &m.PubEd, &m.PubX, &aliasCT, &m.Trust, &m.Status, &m.FirstSeen, &m.LastSeen, &m.TerminalType); err != nil {
			return nil, err
		}
		if len(aliasCT) > 0 {
			rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), []byte(m.MemberID)...)
			if plain, err := s.open("members", rowKey, aliasCT); err == nil {
				m.Alias = string(plain)
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// InsertMessageIfNew 写入消息并返回是否为新插入（重复 (channel_pk,msg_id) 返回 false）。
func (s *Store) InsertMessageIfNew(channelPK int64, m Message) (bool, error) {
	rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), m.MsgID...)
	bodyCT, err := s.seal("messages", rowKey, m.Body)
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO messages(channel_pk,msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, channelPK, m.MsgID, m.SenderID, m.PeerID, m.KeyID, m.Kind, m.TS, m.LocalTs, bodyCT, m.State, m.TTLSec, m.BurnState, m.BurnAnchorTS, m.BurnAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ListMessagesBefore 按 (ts DESC, id DESC) 顺序读取群聊 cursor 之后（更旧）的 limit 条消息。
// 用于历史分页与全量搜索遍历，不受单次最多读取 1000 条的限制。
func (s *Store) ListMessagesBefore(channelPK int64, beforeMsgID []byte, limit int) ([]Message, error) {
	return s.listMessagesBefore(channelPK, "", beforeMsgID, limit)
}

// ListDMMessagesBefore 按 (ts DESC, id DESC) 顺序读取与 peerID 的单聊 cursor 之后（更旧）的消息。
func (s *Store) ListDMMessagesBefore(channelPK int64, peerID string, beforeMsgID []byte, limit int) ([]Message, error) {
	return s.listMessagesBefore(channelPK, peerID, beforeMsgID, limit)
}

func (s *Store) listMessagesBefore(channelPK int64, peerID string, beforeMsgID []byte, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 200
	}
	var curTS int64
	var curID int64
	err := s.db.QueryRow(`SELECT CASE WHEN local_ts>0 THEN local_ts ELSE ts END,id FROM messages WHERE channel_pk=? AND peer_id=? AND msg_id=?`, channelPK, peerID, beforeMsgID).Scan(&curTS, &curID)
	if errors.Is(err, sql.ErrNoRows) {
		return []Message{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at FROM messages
		WHERE channel_pk=? AND peer_id=? AND ((CASE WHEN local_ts>0 THEN local_ts ELSE ts END) < ? OR ((CASE WHEN local_ts>0 THEN local_ts ELSE ts END) = ? AND id < ?)) ORDER BY (CASE WHEN local_ts>0 THEN local_ts ELSE ts END) DESC, id DESC LIMIT ?`, channelPK, peerID, curTS, curTS, curID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var bodyCT []byte
		if err := rows.Scan(&m.MsgID, &m.SenderID, &m.PeerID, &m.KeyID, &m.Kind, &m.TS, &m.LocalTs, &bodyCT, &m.State, &m.TTLSec, &m.BurnState, &m.BurnAnchorTS, &m.BurnAt); err != nil {
			return nil, err
		}
		rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), m.MsgID...)
		body, err := s.open("messages", rowKey, bodyCT)
		if err != nil {
			continue
		}
		m.Body = body
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetMessagePeer 返回消息所属会话的对端 memberID（群聊为空串）。
func (s *Store) GetMessagePeer(channelPK int64, msgID []byte) (string, error) {
	var peer string
	err := s.db.QueryRow(`SELECT peer_id FROM messages WHERE channel_pk=? AND msg_id=?`, channelPK, msgID).Scan(&peer)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return peer, err
}

// MessageInConversation 判断消息是否属于指定会话（peerID 为空表示群聊）。
func (s *Store) MessageInConversation(channelPK int64, peerID string, msgID []byte) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM messages WHERE channel_pk=? AND peer_id=? AND msg_id=?`, channelPK, peerID, msgID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// IncrementChannelUnread 增加信道群聊未读数。
func (s *Store) IncrementChannelUnread(channelPK int64) error {
	_, err := s.db.Exec(`UPDATE channels SET unread=unread+1 WHERE id=?`, channelPK)
	return err
}

// ClearChannelUnread 清零信道群聊未读数。
func (s *Store) ClearChannelUnread(channelPK int64) error {
	_, err := s.db.Exec(`UPDATE channels SET unread=0 WHERE id=?`, channelPK)
	return err
}

// IncrementDMUnread 增加与某成员的单聊未读数。
func (s *Store) IncrementDMUnread(channelPK int64, peerID string) error {
	_, err := s.db.Exec(`INSERT INTO dm_unread(channel_pk,peer_id,unread) VALUES(?,?,1)
		ON CONFLICT(channel_pk,peer_id) DO UPDATE SET unread=unread+1`, channelPK, peerID)
	return err
}

// ClearDMUnread 清零与某成员的单聊未读并记录最后已读时间（Unix 毫秒）。
func (s *Store) ClearDMUnread(channelPK int64, peerID string, readAtMS int64) error {
	_, err := s.db.Exec(`INSERT INTO dm_unread(channel_pk,peer_id,unread,last_read_ts) VALUES(?,?,0,?)
		ON CONFLICT(channel_pk,peer_id) DO UPDATE SET unread=0, last_read_ts=?`, channelPK, peerID, readAtMS, readAtMS)
	return err
}

// DMUnread 返回与某成员的单聊未读数。
func (s *Store) DMUnread(channelPK int64, peerID string) int {
	var n int
	if err := s.db.QueryRow(`SELECT unread FROM dm_unread WHERE channel_pk=? AND peer_id=?`, channelPK, peerID).Scan(&n); err != nil {
		return 0
	}
	return n
}

// TotalDMUnread 返回某信道全部单聊未读合计。
func (s *Store) TotalDMUnread(channelPK int64) int {
	var n int
	if err := s.db.QueryRow(`SELECT COALESCE(SUM(unread),0) FROM dm_unread WHERE channel_pk=?`, channelPK).Scan(&n); err != nil {
		return 0
	}
	return n
}

// CountMembers 返回成员数（频道列表展示用）。
func (s *Store) CountMembers(channelPK int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM members WHERE channel_pk=?`, channelPK).Scan(&n)
	return n, err
}

// DueOutbox 读取 next_try_at <= nowMS 的待发条目，按入队顺序返回。
func (s *Store) DueOutbox(nowMS int64, limit int) ([]DueOutboxItem, error) {
	if limit <= 0 || limit > 256 {
		limit = 32
	}
	rows, err := s.db.Query(`SELECT o.id,o.channel_pk,o.payload,o.kind,o.display_ts,o.attempts,c.channel_id,c.key_id
		FROM outbox o JOIN channels c ON c.id=o.channel_pk
		WHERE o.next_try_at<=? ORDER BY o.id LIMIT ?`, nowMS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueOutboxItem
	for rows.Next() {
		var it DueOutboxItem
		if err := rows.Scan(&it.ID, &it.ChannelPK, &it.Payload, &it.Kind, &it.DisplayTS, &it.Attempts, &it.ChannelID, &it.KeyID); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// WakePendingOutbox 将有成员上线时仍处于待发送（attempts=0）的 outbox 条目立即唤醒。
// 已重试过的条目（attempts>0）不受影响，以保持最小重发间隔。
func (s *Store) WakePendingOutbox(channelPK int64, nowMS int64) error {
	_, err := s.db.Exec(`UPDATE outbox SET next_try_at=? WHERE channel_pk=? AND attempts=0 AND next_try_at>?`, nowMS, channelPK, nowMS)
	return err
}

// RescheduleOutbox 记录一次失败并把条目推迟到 nextTryAt。
func (s *Store) RescheduleOutbox(id int64, attempts int, nextTryAt int64) error {
	_, err := s.db.Exec(`UPDATE outbox SET attempts=?, next_try_at=? WHERE id=?`, attempts, nextTryAt, id)
	return err
}

// HasChannel 判断本地是否已有该信道。
func (s *Store) HasChannel(channelID string) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM channels WHERE channel_id=?`, channelID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// GetMessage 读取单条消息（含阅后即焚元数据，不含正文以外的任何密钥）。
func (s *Store) GetMessage(channelPK int64, msgID []byte) (*Message, error) {
	var m Message
	var bodyCT []byte
	err := s.db.QueryRow(`SELECT msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at
		FROM messages WHERE channel_pk=? AND msg_id=?`, channelPK, msgID).Scan(
		&m.MsgID, &m.SenderID, &m.PeerID, &m.KeyID, &m.Kind, &m.TS, &m.LocalTs, &bodyCT, &m.State,
		&m.TTLSec, &m.BurnState, &m.BurnAnchorTS, &m.BurnAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), m.MsgID...)
	body, oerr := s.open("messages", rowKey, bodyCT)
	if oerr != nil {
		return nil, oerr
	}
	m.Body = body
	return &m, nil
}

// ListDueBurnMessages 读取已到期（burn_at <= nowMS）且仍处于 counting 的消息，按截止时间升序。
func (s *Store) ListDueBurnMessages(nowMS int64, limit int) ([]BurnDue, error) {
	if limit <= 0 || limit > 1024 {
		limit = 64
	}
	rows, err := s.db.Query(`SELECT m.channel_pk,COALESCE(c.channel_id,''),m.msg_id,m.sender_id,m.peer_id
		FROM messages m LEFT JOIN channels c ON c.id=m.channel_pk
		WHERE m.burn_state=1 AND m.burn_at>0 AND m.burn_at<=?
		ORDER BY m.burn_at ASC, m.id ASC LIMIT ?`, nowMS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BurnDue
	for rows.Next() {
		var b BurnDue
		if err := rows.Scan(&b.ChannelPK, &b.ChannelID, &b.MsgID, &b.SenderID, &b.PeerID); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// MarkMessageBurned 把 counting 消息置为 burned：正文密文替换为加密空串并清空 meta_ct。
// 只对 burn_state=1 生效（幂等）；返回是否实际命中行。
func (s *Store) MarkMessageBurned(channelPK int64, msgID []byte) (bool, error) {
	rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), msgID...)
	emptyCT, err := s.seal("messages", rowKey, []byte{})
	if err != nil {
		return false, err
	}
	res, err := s.db.Exec(`UPDATE messages SET body_ct=?, meta_ct=NULL, burn_state=2
		WHERE channel_pk=? AND msg_id=? AND burn_state=1`, emptyCT, channelPK, msgID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// outboxPayloadMsgID 从各版本 outbox 载荷中取出 msgID（与 service.unpackEnvelope 布局一致）。
func outboxPayloadMsgID(b []byte) []byte {
	const magicLen = 5
	if len(b) >= magicLen+4+16+8 && string(b[:magicLen]) == "CHOB2" {
		return b[magicLen+4 : magicLen+4+16]
	}
	if len(b) >= magicLen+4+16 && string(b[:magicLen]) == "CHOB1" {
		return b[magicLen+4 : magicLen+4+16]
	}
	if len(b) >= 16 {
		return b[:16]
	}
	return nil
}

// DeleteOutboxByMsgID 删除指定信道下 msgID 匹配的 outbox 条目（不区分版本格式）。
func (s *Store) DeleteOutboxByMsgID(channelPK int64, msgID []byte) error {
	rows, err := s.db.Query(`SELECT id,payload FROM outbox WHERE channel_pk=?`, channelPK)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var payload []byte
		if serr := rows.Scan(&id, &payload); serr != nil {
			rows.Close()
			return serr
		}
		if bytes.Equal(outboxPayloadMsgID(payload), msgID) {
			ids = append(ids, id)
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return rerr
	}
	_ = rows.Close()
	for _, id := range ids {
		if _, err := s.db.Exec(`DELETE FROM outbox WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}
