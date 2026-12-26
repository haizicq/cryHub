// Package store 实现加密 SQLite 存储（字段级 AEAD）。
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"cryhub/shared/crypto"
)

// Channel 是本地信道记录（名称已脱敏为明文内存值）。
type Channel struct {
	PK           int64
	ID           string
	Name         string
	Role         int
	KeyID        uint32
	NetworkID    string
	CreatedAt    int64
	LastActiveAt int64
	Unread       int
	Muted        bool
}

// 阅后即焚状态（messages.burn_state）。
const (
	BurnStateNone     = 0
	BurnStateCounting = 1
	BurnStateBurned   = 2
)

// Message 是一条本地消息。
// PeerID 是单聊会话对端 memberID（16 hex）；群聊/历史消息为空串。
type Message struct {
	MsgID    []byte
	SenderID string
	PeerID   string
	KeyID    uint32
	Kind     uint32
	TS       int64
	// LocalTs 是本机收发时间（ms）：收到消息时为本地接收时间，自己发送时为本地发送时间；0 兼容旧数据回退 TS。
	LocalTs int64
	Body    []byte
	State   int
	// 阅后即焚元数据（旧数据默认 0=none）。
	TTLSec       int
	BurnState    int
	BurnAnchorTS int64
	BurnAt       int64
}

// BurnDue 是一条到期待销毁的阅后即焚消息定位信息。
type BurnDue struct {
	ChannelPK int64
	ChannelID string
	MsgID     []byte
	SenderID  string
	PeerID    string
}

// Outbox 是待发队列条目。
type Outbox struct {
	ID        int64
	ChannelPK int64
	Payload   []byte
	Kind      int
	DisplayTS int64
	Attempts  int
}

// Store 是加密库句柄。
type Store struct {
	db       *sql.DB
	storeKey []byte
	mu       sync.Mutex
	keys     map[string][]byte
}

// Open 打开（或创建）库并应用 schema。
func Open(path string, storeKey []byte) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, p := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := &Store{db: db, storeKey: append([]byte(nil), storeKey...), keys: map[string][]byte{}}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS channels (
  id INTEGER PRIMARY KEY,
  channel_id TEXT NOT NULL UNIQUE,
  name_ct BLOB NOT NULL,
  role INTEGER NOT NULL DEFAULT 0,
  key_id INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  last_active_at INTEGER NOT NULL,
  muted INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0,
  unread INTEGER NOT NULL DEFAULT 0,
  network_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS channel_keys (
  channel_pk INTEGER NOT NULL,
  key_id INTEGER NOT NULL,
  key_ct BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  retired_at INTEGER,
  PRIMARY KEY (channel_pk, key_id)
);
CREATE TABLE IF NOT EXISTS members (
  channel_pk INTEGER NOT NULL,
  member_id TEXT NOT NULL,
  pub_ed BLOB NOT NULL,
  pub_x BLOB,
  alias_ct BLOB,
  trust INTEGER NOT NULL DEFAULT 0,
  status INTEGER NOT NULL DEFAULT 0,
  first_seen INTEGER NOT NULL,
  last_seen INTEGER,
  terminal_type TEXT NOT NULL DEFAULT 'desktop',
  PRIMARY KEY (channel_pk, member_id)
);
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY,
  channel_pk INTEGER NOT NULL,
  msg_id BLOB NOT NULL,
  sender_id TEXT NOT NULL,
  peer_id TEXT NOT NULL DEFAULT '',
  key_id INTEGER NOT NULL,
  kind INTEGER NOT NULL,
  ts INTEGER NOT NULL,
  local_ts INTEGER NOT NULL DEFAULT 0,
  body_ct BLOB NOT NULL,
  meta_ct BLOB,
  state INTEGER NOT NULL DEFAULT 0,
  ttl_sec INTEGER NOT NULL DEFAULT 0,
  burn_state INTEGER NOT NULL DEFAULT 0,
  burn_anchor_ts INTEGER NOT NULL DEFAULT 0,
  burn_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE (channel_pk, msg_id)
);
CREATE INDEX IF NOT EXISTS idx_messages_ts ON messages (channel_pk, ts DESC, id DESC);
CREATE TABLE IF NOT EXISTS dm_unread (
  channel_pk INTEGER NOT NULL,
  peer_id TEXT NOT NULL,
  unread INTEGER NOT NULL DEFAULT 0,
  last_read_ts INTEGER,
  PRIMARY KEY (channel_pk, peer_id)
);
CREATE TABLE IF NOT EXISTS outbox (
  id INTEGER PRIMARY KEY,
  channel_pk INTEGER NOT NULL,
  payload BLOB NOT NULL,
  kind INTEGER NOT NULL,
  display_ts INTEGER NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  next_try_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS files (
  id INTEGER PRIMARY KEY,
  file_id BLOB NOT NULL,
  sender_id TEXT NOT NULL,
  peer_id TEXT NOT NULL DEFAULT '',
  channel_pk INTEGER NOT NULL,
  blob_path TEXT NOT NULL,
  size INTEGER NOT NULL,
  chunks INTEGER NOT NULL,
  bitmap BLOB NOT NULL,
  state INTEGER NOT NULL,
  dir INTEGER NOT NULL,
  message_id BLOB,
  name_ct BLOB NOT NULL,
  mime_ct BLOB,
  blake3 BLOB,
  created_at INTEGER NOT NULL,
  UNIQUE (sender_id, file_id)
);
CREATE INDEX IF NOT EXISTS idx_files_channel ON files (channel_pk, created_at DESC);
CREATE TABLE IF NOT EXISTS settings (k TEXT PRIMARY KEY, v BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS personal_dirs (
  id INTEGER PRIMARY KEY,
  dir_id TEXT NOT NULL UNIQUE,
  parent_id TEXT,
  name_ct BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_personal_dirs_parent ON personal_dirs (parent_id, created_at DESC);
CREATE TABLE IF NOT EXISTS personal_files (
  id INTEGER PRIMARY KEY,
  file_id TEXT NOT NULL UNIQUE,
  dir_id TEXT,
  blob_path TEXT NOT NULL,
  size INTEGER NOT NULL,
  chunks INTEGER NOT NULL,
  name_ct BLOB NOT NULL,
  mime_ct BLOB,
  blake3 BLOB NOT NULL,
  state INTEGER NOT NULL DEFAULT 1,
  source_kind INTEGER NOT NULL DEFAULT 0,
  source_channel_id TEXT,
  source_peer_id TEXT,
  source_message_id TEXT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_personal_files_dir ON personal_files (dir_id, created_at DESC);
PRAGMA user_version=1;`)
	if err != nil {
		return err
	}
	// 兼容旧库：messages 可能缺少 peer_id 列（群聊/旧消息默认空串）。
	hasPeer, err := s.hasColumn("messages", "peer_id")
	if err != nil {
		return err
	}
	if !hasPeer {
		if _, err := s.db.Exec(`ALTER TABLE messages ADD COLUMN peer_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_conv ON messages (channel_pk, peer_id, ts DESC, id DESC)`); err != nil {
		return err
	}
	// 兼容旧库：messages 可能缺少 local_ts 列（本机收发时间；旧记录 0 时回退 ts）。
	hasLocalTS, err := s.hasColumn("messages", "local_ts")
	if err != nil {
		return err
	}
	if !hasLocalTS {
		if _, err := s.db.Exec(`ALTER TABLE messages ADD COLUMN local_ts INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_local_ts ON messages (channel_pk, peer_id, local_ts DESC, id DESC)`); err != nil {
		return err
	}
	// 兼容旧库：messages 增加阅后即焚元数据列（旧记录默认 none/0）。
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"ttl_sec", `ALTER TABLE messages ADD COLUMN ttl_sec INTEGER NOT NULL DEFAULT 0`},
		{"burn_state", `ALTER TABLE messages ADD COLUMN burn_state INTEGER NOT NULL DEFAULT 0`},
		{"burn_anchor_ts", `ALTER TABLE messages ADD COLUMN burn_anchor_ts INTEGER NOT NULL DEFAULT 0`},
		{"burn_at", `ALTER TABLE messages ADD COLUMN burn_at INTEGER NOT NULL DEFAULT 0`},
	} {
		has, herr := s.hasColumn("messages", col.name)
		if herr != nil {
			return herr
		}
		if !has {
			if _, aerr := s.db.Exec(col.ddl); aerr != nil {
				return aerr
			}
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_burn ON messages (burn_state, burn_at)`); err != nil {
		return err
	}
	// 兼容旧库：files 可能缺少 peer_id 列（群聊/旧文件默认空串）。
	hasFilePeer, err := s.hasColumn("files", "peer_id")
	if err != nil {
		return err
	}
	if !hasFilePeer {
		if _, err := s.db.Exec(`ALTER TABLE files ADD COLUMN peer_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// 兼容旧库：channels 可能缺少 network_id 列（信道绑定的网络 ID）。
	hasNetwork, err := s.hasColumn("channels", "network_id")
	if err != nil {
		return err
	}
	if !hasNetwork {
		if _, err := s.db.Exec(`ALTER TABLE channels ADD COLUMN network_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// 兼容旧库：members 可能缺少 terminal_type 列（历史成员默认 desktop）。
	hasTerminal, err := s.hasColumn("members", "terminal_type")
	if err != nil {
		return err
	}
	if !hasTerminal {
		if _, err := s.db.Exec(`ALTER TABLE members ADD COLUMN terminal_type TEXT NOT NULL DEFAULT 'desktop'`); err != nil {
			return err
		}
	}
	return s.db.QueryRow(`PRAGMA user_version`).Scan(new(int))
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue any
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Close 关闭库并清零 storeKey。
func (s *Store) Close() error {
	crypto.Zero(s.storeKey)
	return s.db.Close()
}

func (s *Store) tableKey(table string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k, ok := s.keys[table]; ok {
		return k
	}
	k, _ := crypto.HKDF(s.storeKey, nil, crypto.DomainTable+table, 32)
	s.keys[table] = k
	return k
}

func (s *Store) seal(table string, rowKey, plaintext []byte) ([]byte, error) {
	key := s.tableKey(table)
	aad := append([]byte(crypto.DomainStore+table+"\x00"), rowKey...)
	return crypto.Seal(key, plaintext, aad)
}

func (s *Store) open(table string, rowKey, box []byte) ([]byte, error) {
	key := s.tableKey(table)
	aad := append([]byte(crypto.DomainStore+table+"\x00"), rowKey...)
	return crypto.Open(key, box, aad)
}

// PutChannel 插入或更新信道，返回主键。
func (s *Store) PutChannel(ch Channel) (int64, error) {
	nameCT, err := s.seal("channels", []byte(ch.ID), []byte(ch.Name))
	if err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	if ch.CreatedAt == 0 {
		ch.CreatedAt = now
	}
	if ch.LastActiveAt == 0 {
		ch.LastActiveAt = now
	}
	_, err = s.db.Exec(`INSERT INTO channels(channel_id,name_ct,role,key_id,network_id,created_at,last_active_at,unread)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(channel_id) DO UPDATE SET name_ct=excluded.name_ct, key_id=excluded.key_id, network_id=excluded.network_id, last_active_at=excluded.last_active_at`,
		ch.ID, nameCT, ch.Role, ch.KeyID, ch.NetworkID, ch.CreatedAt, ch.LastActiveAt, ch.Unread)
	if err != nil {
		return 0, err
	}
	var pk int64
	if err := s.db.QueryRow(`SELECT id FROM channels WHERE channel_id=?`, ch.ID).Scan(&pk); err != nil {
		return 0, err
	}
	return pk, nil
}

// GetChannel 按 channelID 读取。
func (s *Store) GetChannel(channelID string) (*Channel, error) {
	row := s.db.QueryRow(`SELECT id,channel_id,name_ct,role,key_id,network_id,created_at,last_active_at,unread,muted FROM channels WHERE channel_id=?`, channelID)
	var ch Channel
	var nameCT []byte
	if err := row.Scan(&ch.PK, &ch.ID, &nameCT, &ch.Role, &ch.KeyID, &ch.NetworkID, &ch.CreatedAt, &ch.LastActiveAt, &ch.Unread, &ch.Muted); err != nil {
		return nil, err
	}
	name, err := s.open("channels", []byte(ch.ID), nameCT)
	if err != nil {
		return nil, err
	}
	ch.Name = string(name)
	return &ch, nil
}

// PutChannelKey 保存信道密钥（用 StoreKey 加密）。
func (s *Store) PutChannelKey(channelPK int64, keyID uint32, key []byte) error {
	rowKey := make([]byte, 12)
	binary.BigEndian.PutUint64(rowKey[:8], uint64(channelPK))
	binary.BigEndian.PutUint32(rowKey[8:], keyID)
	ct, err := s.seal("channel_keys", rowKey, key)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO channel_keys(channel_pk,key_id,key_ct,created_at) VALUES(?,?,?,?)
		ON CONFLICT(channel_pk,key_id) DO UPDATE SET key_ct=excluded.key_ct`, channelPK, keyID, ct, time.Now().Unix())
	return err
}

// GetChannelKey 读取信道密钥。
func (s *Store) GetChannelKey(channelPK int64, keyID uint32) ([]byte, error) {
	rowKey := make([]byte, 12)
	binary.BigEndian.PutUint64(rowKey[:8], uint64(channelPK))
	binary.BigEndian.PutUint32(rowKey[8:], keyID)
	var ct []byte
	if err := s.db.QueryRow(`SELECT key_ct FROM channel_keys WHERE channel_pk=? AND key_id=?`, channelPK, keyID).Scan(&ct); err != nil {
		return nil, err
	}
	return s.open("channel_keys", rowKey, ct)
}

// InsertMessage 写入一条消息；重复 (channel_pk,msg_id) 忽略。
func (s *Store) InsertMessage(channelPK int64, m Message) error {
	_, err := s.InsertMessageIfNew(channelPK, m)
	return err
}

// ListMessages 按时间倒序读取群聊（peer_id=”）最近 limit 条（调用方自行反转）。
func (s *Store) ListMessages(channelPK int64, limit int) ([]Message, error) {
	return s.listMessages(channelPK, "", limit)
}

// ListDMMessages 按时间倒序读取与 peerID 的单聊最近 limit 条（调用方自行反转）。
func (s *Store) ListDMMessages(channelPK int64, peerID string, limit int) ([]Message, error) {
	return s.listMessages(channelPK, peerID, limit)
}

// ListMessagesByState 按时间倒序读取指定状态的全部消息（不限群聊/单聊，用于发送失败列表）。
func (s *Store) ListMessagesByState(channelPK int64, state int) ([]Message, error) {
	rows, err := s.db.Query(`SELECT msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at FROM messages
		WHERE channel_pk=? AND state=? ORDER BY (CASE WHEN local_ts>0 THEN local_ts ELSE ts END) DESC, id DESC`, channelPK, state)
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

func (s *Store) listMessages(channelPK int64, peerID string, limit int) ([]Message, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.Query(`SELECT msg_id,sender_id,peer_id,key_id,kind,ts,local_ts,body_ct,state,ttl_sec,burn_state,burn_anchor_ts,burn_at FROM messages
		WHERE channel_pk=? AND peer_id=? ORDER BY (CASE WHEN local_ts>0 THEN local_ts ELSE ts END) DESC, id DESC LIMIT ?`, channelPK, peerID, limit)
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
			continue // 单条损坏不影响列表
		}
		m.Body = body
		out = append(out, m)
	}
	return out, rows.Err()
}

// AddOutbox 入队待发密文。
func (s *Store) AddOutbox(channelPK int64, payload []byte, kind int, displayTS int64) error {
	_, err := s.db.Exec(`INSERT INTO outbox(channel_pk,payload,kind,display_ts,next_try_at) VALUES(?,?,?,?,?)`,
		channelPK, payload, kind, displayTS, time.Now().UnixMilli())
	return err
}

// ListOutbox 读取全部待发条目。
func (s *Store) ListOutbox() ([]Outbox, error) {
	rows, err := s.db.Query(`SELECT id,channel_pk,payload,kind,display_ts,attempts FROM outbox ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outbox
	for rows.Next() {
		var o Outbox
		if err := rows.Scan(&o.ID, &o.ChannelPK, &o.Payload, &o.Kind, &o.DisplayTS, &o.Attempts); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// DeleteOutbox 删除已确认条目。
func (s *Store) DeleteOutbox(id int64) error {
	_, err := s.db.Exec(`DELETE FROM outbox WHERE id=?`, id)
	return err
}

// DeleteMessageByState 按状态删除单条消息（失败消息清理使用；不影响其他状态）。
func (s *Store) DeleteMessageByState(channelPK int64, msgID []byte, state int) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM messages WHERE channel_pk=? AND msg_id=? AND state=?`, channelPK, msgID, state)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// DeleteMessagesByState 删除某信道下指定状态的全部消息。
func (s *Store) DeleteMessagesByState(channelPK int64, state int) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM messages WHERE channel_pk=? AND state=?`, channelPK, state)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// CountMessages 返回消息数量（测试/统计）。
func (s *Store) CountMessages(channelPK int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE channel_pk=?`, channelPK).Scan(&n)
	return n, err
}

// ErrNotFound 是通用未找到错误。
var ErrNotFound = errors.New("store: not found")

var _ = sha256.Size
