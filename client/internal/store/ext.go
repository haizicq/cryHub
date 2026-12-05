package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Member 是本地成员记录（别名已解密）。
type Member struct {
	MemberID  string
	PubEd     []byte
	PubX      []byte
	Alias     string
	Trust     int
	Status    int
	FirstSeen int64
	LastSeen  int64
}

// DueOutboxItem 是一条到期待发的 outbox 记录（含 join 出来的信道信息）。
type DueOutboxItem struct {
	Outbox
	ChannelID string
	KeyID     uint32
}

// ListChannels 读取全部信道（按最近活跃倒序）。名称在内存中解密。
func (s *Store) ListChannels() ([]Channel, error) {
	rows, err := s.db.Query(`SELECT id,channel_id,name_ct,role,key_id,created_at,last_active_at,unread
		FROM channels ORDER BY last_active_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var ch Channel
		var nameCT []byte
		if err := rows.Scan(&ch.PK, &ch.ID, &nameCT, &ch.Role, &ch.KeyID, &ch.CreatedAt, &ch.LastActiveAt, &ch.Unread); err != nil {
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
	_, err := s.db.Exec(`INSERT INTO members(channel_pk,member_id,pub_ed,pub_x,alias_ct,trust,status,first_seen,last_seen)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(channel_pk,member_id) DO UPDATE SET pub_ed=excluded.pub_ed, pub_x=excluded.pub_x,
			alias_ct=COALESCE(excluded.alias_ct, members.alias_ct), trust=excluded.trust,
			status=excluded.status, last_seen=excluded.last_seen`,
		channelPK, m.MemberID, m.PubEd, m.PubX, aliasCT, m.Trust, m.Status, m.FirstSeen, m.LastSeen)
	return err
}

// ListMembers 读取信道成员（按首次见到时间升序）。
func (s *Store) ListMembers(channelPK int64) ([]Member, error) {
	rows, err := s.db.Query(`SELECT member_id,pub_ed,pub_x,alias_ct,trust,status,first_seen,COALESCE(last_seen,0)
		FROM members WHERE channel_pk=? ORDER BY first_seen, member_id`, channelPK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		var aliasCT []byte
		if err := rows.Scan(&m.MemberID, &m.PubEd, &m.PubX, &aliasCT, &m.Trust, &m.Status, &m.FirstSeen, &m.LastSeen); err != nil {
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
