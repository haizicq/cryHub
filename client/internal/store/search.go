package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// ListAllMessagesBefore 按 (ts DESC, id DESC) 读取信道内全部会话（群聊 + 单聊）cursor 之后的消息。
// 仅用于全局搜索遍历；不区分 peer_id。
func (s *Store) ListAllMessagesBefore(channelPK int64, beforeMsgID []byte, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 200
	}
	var curTS int64
	var curID int64
	q := `SELECT msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at FROM messages
		WHERE channel_pk=? ORDER BY (CASE WHEN local_ts>0 THEN local_ts ELSE ts END) DESC, id DESC LIMIT ?`
	args := []any{channelPK, limit}
	if beforeMsgID != nil {
		err := s.db.QueryRow(`SELECT CASE WHEN local_ts>0 THEN local_ts ELSE ts END,id FROM messages WHERE channel_pk=? AND msg_id=?`, channelPK, beforeMsgID).Scan(&curTS, &curID)
		if errors.Is(err, sql.ErrNoRows) {
			return []Message{}, nil
		}
		if err != nil {
			return nil, err
		}
		q = `SELECT msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at FROM messages
			WHERE channel_pk=? AND ((CASE WHEN local_ts>0 THEN local_ts ELSE ts END) < ? OR ((CASE WHEN local_ts>0 THEN local_ts ELSE ts END) = ? AND id < ?)) ORDER BY (CASE WHEN local_ts>0 THEN local_ts ELSE ts END) DESC, id DESC LIMIT ?`
		args = []any{channelPK, curTS, curTS, curID, limit}
	}
	rows, err := s.db.Query(q, args...)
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
