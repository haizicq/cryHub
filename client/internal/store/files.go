package store

import (
	"database/sql"
	"errors"
	"time"
)

// files 表状态（docs/04-storage.md §4）。
const (
	FileStateReceiving = 0
	FileStateDone      = 1
	FileStateSending   = 2
	FileStateFailed    = 3
	FileStateCanceled  = 4
	FileStateQueued    = 5
)

// 文件方向。
const (
	DirIn  = 0
	DirOut = 1
)

// FileRecord 是 files 表的一行（文件名/MIME 已解密为内存明文）。
type FileRecord struct {
	FileID    [16]byte
	SenderID  string
	PeerID    string
	ChannelPK int64
	BlobPath  string
	Size      int64
	Chunks    uint32
	Bitmap    []byte
	State     int
	Dir       int
	MessageID []byte
	Name      string
	MIME      string
	BLAKE3    []byte
	CreatedAt int64
}

func fileRowKey(senderID string, fileID []byte) []byte {
	out := make([]byte, 0, len(senderID)+1+16)
	out = append(out, senderID...)
	out = append(out, ':')
	return append(out, fileID...)
}

// UpsertFile 写入或更新一条文件记录；name/mime 字段级加密，size/chunks/bitmap/state 为明文列。
func (s *Store) UpsertFile(f FileRecord) error {
	if f.SenderID == "" {
		return errors.New("store: file sender id required")
	}
	rowKey := fileRowKey(f.SenderID, f.FileID[:])
	nameCT, err := s.seal("files", rowKey, []byte(f.Name))
	if err != nil {
		return err
	}
	var mimeCT []byte
	if f.MIME != "" {
		mimeCT, err = s.seal("files", rowKey, []byte(f.MIME))
		if err != nil {
			return err
		}
	}
	if f.CreatedAt == 0 {
		f.CreatedAt = time.Now().Unix()
	}
	if f.Bitmap == nil {
		f.Bitmap = []byte{}
	}
	_, err = s.db.Exec(`INSERT INTO files(file_id,sender_id,peer_id,channel_pk,blob_path,size,chunks,bitmap,state,dir,message_id,name_ct,mime_ct,blake3,created_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(sender_id,file_id) DO UPDATE SET
  peer_id=excluded.peer_id, channel_pk=excluded.channel_pk, blob_path=excluded.blob_path, size=excluded.size, chunks=excluded.chunks,
  bitmap=excluded.bitmap, state=excluded.state, dir=excluded.dir, message_id=excluded.message_id,
  name_ct=excluded.name_ct, mime_ct=excluded.mime_ct, blake3=excluded.blake3`,
		f.FileID[:], f.SenderID, f.PeerID, f.ChannelPK, f.BlobPath, f.Size, f.Chunks, f.Bitmap, f.State, f.Dir,
		f.MessageID, nameCT, mimeCT, f.BLAKE3, f.CreatedAt)
	return err
}

// UpdateFileProgress 只更新位图与状态（接收逐块落盘后的持久化点，docs/04 §5）。
func (s *Store) UpdateFileProgress(senderID string, fileID []byte, bitmap []byte, state int) error {
	if bitmap == nil {
		bitmap = []byte{}
	}
	res, err := s.db.Exec(`UPDATE files SET bitmap=?, state=? WHERE sender_id=? AND file_id=?`,
		bitmap, state, senderID, fileID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetFile 按 (senderID, fileID) 读取一条文件记录。
func (s *Store) GetFile(senderID string, fileID []byte) (*FileRecord, error) {
	row := s.db.QueryRow(`SELECT file_id,sender_id,peer_id,channel_pk,blob_path,size,chunks,bitmap,state,dir,message_id,name_ct,mime_ct,blake3,created_at
FROM files WHERE sender_id=? AND file_id=?`, senderID, fileID)
	f, err := s.scanFile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return f, err
}

// ListFiles 读取信道的全部文件记录（新→旧）。
func (s *Store) ListFiles(channelPK int64) ([]FileRecord, error) {
	rows, err := s.db.Query(`SELECT file_id,sender_id,peer_id,channel_pk,blob_path,size,chunks,bitmap,state,dir,message_id,name_ct,mime_ct,blake3,created_at
FROM files WHERE channel_pk=? ORDER BY created_at DESC, id DESC`, channelPK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileRecord
	for rows.Next() {
		f, err := s.scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

// FindFileChannel 按 fileID 在所有信道中查找文件记录所属信道（用于重启/轮换后按 transferID 反查）。
func (s *Store) FindFileChannel(fileID []byte) (channelID string, senderID string, err error) {
	err = s.db.QueryRow(`SELECT c.channel_id, f.sender_id FROM files f JOIN channels c ON c.id=f.channel_pk WHERE f.file_id=? LIMIT 1`, fileID).Scan(&channelID, &senderID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return channelID, senderID, err
}

// DeleteFile 删除一条文件记录（退出信道 / 取消传输）。
func (s *Store) DeleteFile(senderID string, fileID []byte) error {
	_, err := s.db.Exec(`DELETE FROM files WHERE sender_id=? AND file_id=?`, senderID, fileID)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanFile(row rowScanner) (*FileRecord, error) {
	var f FileRecord
	var fileID []byte
	var nameCT, mimeCT, bitmap, sum, messageID []byte
	if err := row.Scan(&fileID, &f.SenderID, &f.PeerID, &f.ChannelPK, &f.BlobPath, &f.Size, &f.Chunks, &bitmap,
		&f.State, &f.Dir, &messageID, &nameCT, &mimeCT, &sum, &f.CreatedAt); err != nil {
		return nil, err
	}
	if len(fileID) != 16 {
		return nil, errors.New("store: bad file id length")
	}
	f.MessageID = messageID
	copy(f.FileID[:], fileID)
	f.Bitmap = bitmap
	f.BLAKE3 = sum
	rowKey := fileRowKey(f.SenderID, fileID)
	if len(nameCT) > 0 {
		name, err := s.open("files", rowKey, nameCT)
		if err != nil {
			return nil, err
		}
		f.Name = string(name)
	}
	if len(mimeCT) > 0 {
		mime, err := s.open("files", rowKey, mimeCT)
		if err != nil {
			return nil, err
		}
		f.MIME = string(mime)
	}
	return &f, nil
}
