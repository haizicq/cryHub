package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// 个人文件来源（personal_files.source_kind）。
const (
	PersonalSourceUpload     = 0
	PersonalSourceAttachment = 1
)

// PersonalDir 是个人文件目录行（名称已解密为内存明文；ParentID 空串表示根）。
type PersonalDir struct {
	ID        string
	ParentID  string
	Name      string
	CreatedAt int64 // Unix 毫秒
	UpdatedAt int64 // Unix 毫秒
}

// PersonalFile 是个人文件行（文件名/MIME 已解密为内存明文；BlobPath 相对 filesDir）。
type PersonalFile struct {
	ID              string
	DirID           string // 空串表示根
	BlobPath        string
	Size            int64
	Chunks          uint32
	Name            string
	MIME            string
	BLAKE3          []byte
	State           int
	SourceKind      int
	SourceChannelID string
	SourcePeerID    string
	SourceMessageID string
	CreatedAt       int64 // Unix 毫秒
	UpdatedAt       int64 // Unix 毫秒
}

func newPersonalID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func nullableString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// CreatePersonalDir 新建目录行；ID 为空时自动生成 32hex 随机 ID。
func (s *Store) CreatePersonalDir(d PersonalDir) (PersonalDir, error) {
	if d.ID == "" {
		id, err := newPersonalID()
		if err != nil {
			return PersonalDir{}, err
		}
		d.ID = id
	}
	now := time.Now().UnixMilli()
	if d.CreatedAt == 0 {
		d.CreatedAt = now
	}
	if d.UpdatedAt == 0 {
		d.UpdatedAt = d.CreatedAt
	}
	nameCT, err := s.seal("personal_dirs", []byte(d.ID), []byte(d.Name))
	if err != nil {
		return PersonalDir{}, err
	}
	_, err = s.db.Exec(`INSERT INTO personal_dirs(dir_id,parent_id,name_ct,created_at,updated_at)
		VALUES(?,?,?,?,?)`, d.ID, nullableString(d.ParentID), nameCT, d.CreatedAt, d.UpdatedAt)
	if err != nil {
		return PersonalDir{}, err
	}
	return d, nil
}

// GetPersonalDir 读取单个目录；不存在返回 ErrNotFound。
func (s *Store) GetPersonalDir(dirID string) (*PersonalDir, error) {
	row := s.db.QueryRow(`SELECT dir_id,parent_id,name_ct,created_at,updated_at FROM personal_dirs WHERE dir_id=?`, dirID)
	d, err := s.scanPersonalDir(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

// ListPersonalDirs 按 createdAt ASC, id ASC 返回全部目录。
func (s *Store) ListPersonalDirs() ([]PersonalDir, error) {
	rows, err := s.db.Query(`SELECT dir_id,parent_id,name_ct,created_at,updated_at FROM personal_dirs ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PersonalDir, 0)
	for rows.Next() {
		d, err := s.scanPersonalDir(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *Store) scanPersonalDir(row rowScanner) (*PersonalDir, error) {
	var d PersonalDir
	var parent sql.NullString
	var nameCT []byte
	if err := row.Scan(&d.ID, &parent, &nameCT, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return nil, err
	}
	if parent.Valid {
		d.ParentID = parent.String
	}
	name, err := s.open("personal_dirs", []byte(d.ID), nameCT)
	if err != nil {
		return nil, err
	}
	d.Name = string(name)
	return &d, nil
}

// UpdatePersonalDir 重命名目录或移动目录（parentID 空串=根）。
func (s *Store) UpdatePersonalDir(dirID, parentID, name string) (*PersonalDir, error) {
	nameCT, err := s.seal("personal_dirs", []byte(dirID), []byte(name))
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	res, err := s.db.Exec(`UPDATE personal_dirs SET parent_id=?, name_ct=?, updated_at=? WHERE dir_id=?`,
		nullableString(parentID), nameCT, now, dirID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetPersonalDir(dirID)
}

// DeletePersonalDir 删除单个目录行。
func (s *Store) DeletePersonalDir(dirID string) error {
	res, err := s.db.Exec(`DELETE FROM personal_dirs WHERE dir_id=?`, dirID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePersonalDirTree 在单事务中删除目录 ID 集合及这些目录下的全部文件行。
func (s *Store) DeletePersonalDirTree(dirIDs []string) error {
	if len(dirIDs) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range dirIDs {
		if _, err := tx.Exec(`DELETE FROM personal_files WHERE dir_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM personal_dirs WHERE dir_id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PutPersonalFile 写入一条个人文件记录；ID 为空时自动生成 32hex 随机 ID。
func (s *Store) PutPersonalFile(f PersonalFile) (PersonalFile, error) {
	if f.ID == "" {
		id, err := newPersonalID()
		if err != nil {
			return PersonalFile{}, err
		}
		f.ID = id
	}
	now := time.Now().UnixMilli()
	if f.CreatedAt == 0 {
		f.CreatedAt = now
	}
	if f.UpdatedAt == 0 {
		f.UpdatedAt = f.CreatedAt
	}
	if f.State == 0 {
		f.State = 1
	}
	if f.BLAKE3 == nil {
		f.BLAKE3 = []byte{}
	}
	nameCT, err := s.seal("personal_files", []byte(f.ID), []byte(f.Name))
	if err != nil {
		return PersonalFile{}, err
	}
	var mimeCT []byte
	if f.MIME != "" {
		mimeCT, err = s.seal("personal_files", []byte(f.ID), []byte(f.MIME))
		if err != nil {
			return PersonalFile{}, err
		}
	}
	_, err = s.db.Exec(`INSERT INTO personal_files(file_id,dir_id,blob_path,size,chunks,name_ct,mime_ct,blake3,state,
		source_kind,source_channel_id,source_peer_id,source_message_id,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		f.ID, nullableString(f.DirID), f.BlobPath, f.Size, f.Chunks, nameCT, mimeCT, f.BLAKE3, f.State,
		f.SourceKind, nullableString(f.SourceChannelID), nullableString(f.SourcePeerID), nullableString(f.SourceMessageID),
		f.CreatedAt, f.UpdatedAt)
	if err != nil {
		return PersonalFile{}, err
	}
	return f, nil
}

// GetPersonalFile 读取单个个人文件；不存在返回 ErrNotFound。
func (s *Store) GetPersonalFile(fileID string) (*PersonalFile, error) {
	row := s.db.QueryRow(`SELECT file_id,dir_id,blob_path,size,chunks,name_ct,mime_ct,blake3,state,
		source_kind,source_channel_id,source_peer_id,source_message_id,created_at,updated_at
		FROM personal_files WHERE file_id=?`, fileID)
	f, err := s.scanPersonalFile(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return f, err
}

// ListPersonalFiles 列出指定目录下的直接文件（dirID 空串表示根），createdAt DESC, id DESC。
func (s *Store) ListPersonalFiles(dirID string) ([]PersonalFile, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if dirID == "" {
		rows, err = s.db.Query(`SELECT file_id,dir_id,blob_path,size,chunks,name_ct,mime_ct,blake3,state,
			source_kind,source_channel_id,source_peer_id,source_message_id,created_at,updated_at
			FROM personal_files WHERE dir_id IS NULL ORDER BY created_at DESC, id DESC`)
	} else {
		rows, err = s.db.Query(`SELECT file_id,dir_id,blob_path,size,chunks,name_ct,mime_ct,blake3,state,
			source_kind,source_channel_id,source_peer_id,source_message_id,created_at,updated_at
			FROM personal_files WHERE dir_id=? ORDER BY created_at DESC, id DESC`, dirID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PersonalFile, 0)
	for rows.Next() {
		f, err := s.scanPersonalFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

// ListAllPersonalFiles 返回全部个人文件（用于目录计数与递归删除收集 blob）。
func (s *Store) ListAllPersonalFiles() ([]PersonalFile, error) {
	rows, err := s.db.Query(`SELECT file_id,dir_id,blob_path,size,chunks,name_ct,mime_ct,blake3,state,
		source_kind,source_channel_id,source_peer_id,source_message_id,created_at,updated_at
		FROM personal_files ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PersonalFile, 0)
	for rows.Next() {
		f, err := s.scanPersonalFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	return out, rows.Err()
}

func (s *Store) scanPersonalFile(row rowScanner) (*PersonalFile, error) {
	var f PersonalFile
	var dirID, srcChannel, srcPeer, srcMessage sql.NullString
	var nameCT, mimeCT []byte
	if err := row.Scan(&f.ID, &dirID, &f.BlobPath, &f.Size, &f.Chunks, &nameCT, &mimeCT, &f.BLAKE3, &f.State,
		&f.SourceKind, &srcChannel, &srcPeer, &srcMessage, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, err
	}
	if dirID.Valid {
		f.DirID = dirID.String
	}
	if srcChannel.Valid {
		f.SourceChannelID = srcChannel.String
	}
	if srcPeer.Valid {
		f.SourcePeerID = srcPeer.String
	}
	if srcMessage.Valid {
		f.SourceMessageID = srcMessage.String
	}
	name, err := s.open("personal_files", []byte(f.ID), nameCT)
	if err != nil {
		return nil, err
	}
	f.Name = string(name)
	if len(mimeCT) > 0 {
		mime, err := s.open("personal_files", []byte(f.ID), mimeCT)
		if err != nil {
			return nil, err
		}
		f.MIME = string(mime)
	}
	return &f, nil
}

// UpdatePersonalFileName 重命名个人文件。
func (s *Store) UpdatePersonalFileName(fileID, name string) (*PersonalFile, error) {
	nameCT, err := s.seal("personal_files", []byte(fileID), []byte(name))
	if err != nil {
		return nil, err
	}
	res, err := s.db.Exec(`UPDATE personal_files SET name_ct=?, updated_at=? WHERE file_id=?`,
		nameCT, time.Now().UnixMilli(), fileID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetPersonalFile(fileID)
}

// MovePersonalFile 把个人文件移动到指定目录（dirID 空串=根）。
func (s *Store) MovePersonalFile(fileID, dirID string) (*PersonalFile, error) {
	res, err := s.db.Exec(`UPDATE personal_files SET dir_id=?, updated_at=? WHERE file_id=?`,
		nullableString(dirID), time.Now().UnixMilli(), fileID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetPersonalFile(fileID)
}

// DeletePersonalFile 删除一条个人文件行。
func (s *Store) DeletePersonalFile(fileID string) error {
	res, err := s.db.Exec(`DELETE FROM personal_files WHERE file_id=?`, fileID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
