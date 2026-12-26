package store

import (
	"database/sql"
	"errors"
	"fmt"
)

// 本文件是安全子模块（密钥轮换 / 成员移除 / SAS 核对）所需的存储访问：
// 只增方法，不改既有表结构与核心读写路径。
// meta 表只允许写入非秘密值（如轮换 epoch、pending 标记、owner memberID）。

// GetMember 读取单个成员；不存在返回 ErrNotFound。
func (s *Store) GetMember(channelPK int64, memberID string) (*Member, error) {
	row := s.db.QueryRow(`SELECT member_id,pub_ed,pub_x,alias_ct,trust,status,first_seen,COALESCE(last_seen,0)
		FROM members WHERE channel_pk=? AND member_id=?`, channelPK, memberID)
	var m Member
	var aliasCT []byte
	if err := row.Scan(&m.MemberID, &m.PubEd, &m.PubX, &aliasCT, &m.Trust, &m.Status, &m.FirstSeen, &m.LastSeen); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(aliasCT) > 0 {
		rowKey := append([]byte(fmt.Sprintf("%d:", channelPK)), []byte(m.MemberID)...)
		if plain, err := s.open("members", rowKey, aliasCT); err == nil {
			m.Alias = string(plain)
		}
	}
	return &m, nil
}

// DeleteMember 删除成员行；不存在返回 ErrNotFound。
func (s *Store) DeleteMember(channelPK int64, memberID string) error {
	res, err := s.db.Exec(`DELETE FROM members WHERE channel_pk=? AND member_id=?`, channelPK, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetMemberTrust 更新成员信任状态（0=tofu，1=verified，2=conflict）。
func (s *Store) SetMemberTrust(channelPK int64, memberID string, trust int) error {
	res, err := s.db.Exec(`UPDATE members SET trust=? WHERE channel_pk=? AND member_id=?`, trust, channelPK, memberID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RetireChannelKey 标记某历史密钥已停止用于发送（仍保留解密能力）。
func (s *Store) RetireChannelKey(channelPK int64, keyID uint32, retiredAt int64) error {
	_, err := s.db.Exec(`UPDATE channel_keys SET retired_at=? WHERE channel_pk=? AND key_id=?`,
		retiredAt, channelPK, keyID)
	return err
}

// ChannelKeyIDs 返回本地保留的全部密钥版本（升序），用于断言历史 keyring 未被删除。
func (s *Store) ChannelKeyIDs(channelPK int64) ([]uint32, error) {
	rows, err := s.db.Query(`SELECT key_id FROM channel_keys WHERE channel_pk=? ORDER BY key_id`, channelPK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uint32
	for rows.Next() {
		var id uint32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// FirstChannelKeyID 返回信道最早入厓的密钥版本（用于稳定推导 join verifier）。
// 轮换只换消息加密钥，不改变中继上的原始 verifier_seed。
func (s *Store) FirstChannelKeyID(channelPK int64) (uint32, error) {
	var id uint32
	err := s.db.QueryRow(`SELECT key_id FROM channel_keys WHERE channel_pk=? ORDER BY created_at ASC, rowid ASC LIMIT 1`, channelPK).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// PutMeta 写入库级元数据（值用 StoreKey 加密，key 名为明文索引）。
// 允许写入轮换 epoch、pending 标记、owner memberID 等；禁止在 key 名中携带秘密。
func (s *Store) PutMeta(key string, value []byte) error {
	ct, err := s.seal("meta", []byte(key), value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO meta(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, ct)
	return err
}

// GetMeta 读取元数据；不存在返回 ErrNotFound。
func (s *Store) GetMeta(key string) ([]byte, error) {
	var v []byte
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.open("meta", []byte(key), v)
}

// DeleteMeta 删除元数据（幂等）。
func (s *Store) DeleteMeta(key string) error {
	_, err := s.db.Exec(`DELETE FROM meta WHERE key=?`, key)
	return err
}
