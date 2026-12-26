package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VacuumInto 使用 SQLite VACUUM INTO 生成在线一致快照（docs/04 §7：禁止直拷 WAL 模式主库）。
// dest 必须不存在；父目录由调用方保证存在。
func (s *Store) VacuumInto(dest string) error {
	if strings.TrimSpace(dest) == "" {
		return errors.New("store: vacuum destination required")
	}
	if _, err := os.Stat(dest); err == nil {
		return errors.New("store: vacuum destination already exists")
	}
	quoted := strings.ReplaceAll(dest, "'", "''")
	if _, err := s.db.Exec(`VACUUM INTO '` + quoted + `'`); err != nil {
		return fmt.Errorf("store: vacuum into: %w", err)
	}
	return nil
}

// IntegrityCheck 执行 PRAGMA quick_check，返回 nil 表示库结构完整。
func (s *Store) IntegrityCheck() error {
	var result string
	if err := s.db.QueryRow(`PRAGMA quick_check`).Scan(&result); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(result), "ok") {
		return fmt.Errorf("store: integrity check failed: %s", result)
	}
	return nil
}

// RewriteInboundBlobPrefix 在单事务中把 dir=in 且 blob_path 位于 oldRoot 下的记录
// 改写到 newRoot 下的相同相对路径；出站记录（dir=DirOut）指向用户原始文件，一律不改。
// 返回改写的行数；失败事务回滚。
func (s *Store) RewriteInboundBlobPrefix(oldRoot, newRoot string) (int, error) {
	oldRoot = filepath.Clean(oldRoot)
	newRoot = filepath.Clean(newRoot)
	if oldRoot == "" || newRoot == "" || oldRoot == "." || newRoot == "." {
		return 0, errors.New("store: invalid blob roots")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(`SELECT id, blob_path FROM files WHERE dir=?`, DirIn)
	if err != nil {
		return 0, err
	}
	type pending struct {
		id   int64
		path string
	}
	var updates []pending
	for rows.Next() {
		var id int64
		var blobPath string
		if err := rows.Scan(&id, &blobPath); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if strings.TrimSpace(blobPath) == "" {
			continue
		}
		cleanPath := filepath.Clean(blobPath)
		rel, relErr := filepath.Rel(oldRoot, cleanPath)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		updates = append(updates, pending{id: id, path: filepath.Join(newRoot, rel)})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	changed := 0
	for _, item := range updates {
		res, err := tx.Exec(`UPDATE files SET blob_path=? WHERE id=?`, item.path, item.id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return changed, nil
}
