// Package backup 实现 docs/04 §8 的加密备份 .crybak 导出与导入。
//
// 容器布局（与 docs/04 §8 的“分段 STREAM AEAD”一致，并补一个可直接读取的
// vault.head 区，否则导入时没有 MasterKey 无法解出 BackupKey）：
//
//	magic "CRYBAK01" (8)
//	version          (2, big endian)
//	chunkSize        (4, big endian, 当前 4 MiB)
//	totalChunks      (8, big endian)
//	fileNonce        (16)
//	createdAt        (8, Unix 秒)
//	vault.head       (232, 明文头，内含密码包裹的 MasterKey)
//	ciphertext       (totalChunks 段，每段 nonce=fileNonce||counter_be(8))
//	mac              (32, HMAC-SHA256 over ciphertext)
//
// 安全约束：
//   - BackupKey = HKDF(MasterKey, "cryhub/v1/backup")，MasterKey 只在内存出现；
//   - payload 内所有文件按目录原样打包（store.db 用 VACUUM INTO 生成一致快照），
//     已是密文的 blob 不二次加密；外层整体 STREAM AEAD 保护；
//   - 错误信息不含路径/文件名/密钥，日志不打印 payload。
package backup

import (
	"archive/tar"
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
)

const (
	// Magic 是 .crybak 文件魔数。
	Magic = "CRYBAK01"
	// FormatVersion 是当前容器版本。
	FormatVersion uint16 = 1
	// SegmentSize 是 STREAM AEAD 单段明文大小（4 MiB，docs/04 §8）。
	SegmentSize = 4 << 20
	// HeaderLen 是固定头长度（含 vault.head 之前的字段）。
	HeaderLen = 8 + 2 + 4 + 8 + 16 + 8
	// HeadLen 是 vault.head 长度。
	HeadLen = vault.HeaderSize
	// MACLen 是尾部 HMAC-SHA256 长度。
	MACLen = 32
	// Ext 是备份文件扩展名。
	Ext = ".crybak"
)

// 错误：对外只给“密码错误/文件损坏/不是备份”，不泄露内部细节。
var (
	ErrNotBackup     = errors.New("backup: not a crybak file")
	ErrUnsupported   = errors.New("backup: unsupported format version")
	ErrPassword      = errors.New("backup: wrong password or corrupted vault header")
	ErrCorrupt       = errors.New("backup: corrupted backup")
	ErrVaultHeadMiss = errors.New("backup: vault.head missing")
)

// Info 对应 docs/09 §3 的 BackupInfo（过桥 DTO，不含任何密钥）。
type Info struct {
	Path        string `json:"path"`
	SizeBytes   int64  `json:"sizeBytes"`
	CreatedAt   int64  `json:"createdAt"`
	TotalChunks int    `json:"totalChunks"`
}

type header struct {
	chunkSize   uint32
	totalChunks uint64
	fileNonce   [16]byte
	createdAt   int64
}

func deriveKeys(masterKey []byte) (enc, mac []byte, err error) {
	if len(masterKey) != 32 {
		return nil, nil, crypto.ErrInvalidKey
	}
	enc, err = crypto.HKDF(masterKey, nil, crypto.DomainBackup, 32)
	if err != nil {
		return nil, nil, err
	}
	mac, err = crypto.HKDF(masterKey, nil, crypto.DomainBackup+"/mac", 32)
	if err != nil {
		crypto.Zero(enc)
		return nil, nil, err
	}
	return enc, mac, nil
}

func segmentNonce(fileNonce []byte, index uint64) []byte {
	nonce := make([]byte, 24)
	copy(nonce, fileNonce)
	binary.BigEndian.PutUint64(nonce[16:], index)
	return nonce
}

func segmentAAD(index, total uint64) []byte {
	aad := make([]byte, 16)
	binary.BigEndian.PutUint64(aad[:8], index)
	binary.BigEndian.PutUint64(aad[8:], total)
	return aad
}

// Export 把 dir（vault 目录）打包为 destPath 的加密备份。
// masterKey 必须来自当前已解锁的 Vault；调用方负责在没有其他读者时调用。
func Export(dir, destPath string, masterKey []byte) (Info, error) {
	return ExportDirs(dir, dir, filepath.Join(dir, "files"), destPath, masterKey)
}

// ExportDirs 与 Export 相同，但允许聊天库目录（chatDir，含 store.db）与附件目录（filesDir）
// 位于 vault 目录之外（自定义存储目录）；归档内统一映射为 store.db 与 files/。
func ExportDirs(vaultDir, chatDir, filesDir, destPath string, masterKey []byte) (Info, error) {
	if strings.TrimSpace(chatDir) == "" {
		chatDir = vaultDir
	}
	if strings.TrimSpace(filesDir) == "" {
		filesDir = filepath.Join(chatDir, "files")
	}
	head, err := os.ReadFile(filepath.Join(vaultDir, vault.FileName))
	if err != nil || len(head) != HeadLen {
		return Info{}, ErrVaultHeadMiss
	}
	encKey, macKey, err := deriveKeys(masterKey)
	if err != nil {
		return Info{}, ErrCorrupt
	}
	defer crypto.Zero(encKey)
	defer crypto.Zero(macKey)

	stage, err := os.MkdirTemp(filepath.Dir(vaultDir), ".crybak-stage-")
	if err != nil {
		stage, err = os.MkdirTemp("", "cryhub-crybak-")
		if err != nil {
			return Info{}, fmt.Errorf("backup: staging dir: %w", err)
		}
	}
	defer os.RemoveAll(stage)

	if err := stageVaultDirs(vaultDir, chatDir, filesDir, stage, head); err != nil {
		return Info{}, err
	}
	payloadSize, err := tarPayloadSize(stage)
	if err != nil {
		return Info{}, err
	}
	if payloadSize == 0 {
		return Info{}, ErrCorrupt
	}
	totalChunks := uint64((payloadSize + SegmentSize - 1) / SegmentSize)

	var fileNonce [16]byte
	if _, err := rand.Read(fileNonce[:]); err != nil {
		return Info{}, err
	}
	createdAt := time.Now().Unix()
	hdr := header{chunkSize: SegmentSize, totalChunks: totalChunks, fileNonce: fileNonce, createdAt: createdAt}

	tmp := destPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return Info{}, fmt.Errorf("backup: create target: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			_ = os.Remove(tmp)
		}
	}()

	bw := bufio.NewWriterSize(f, 1<<20)
	if err := writeHeader(bw, hdr); err != nil {
		return Info{}, err
	}
	if _, err := bw.Write(head); err != nil {
		return Info{}, err
	}
	sw := newSegmentWriter(bw, encKey, macKey, fileNonce[:], SegmentSize, totalChunks)
	if err := writeTar(stage, sw); err != nil {
		return Info{}, err
	}
	if err := sw.Close(); err != nil {
		return Info{}, err
	}
	if err := bw.Flush(); err != nil {
		return Info{}, err
	}
	if err := f.Sync(); err != nil {
		return Info{}, err
	}
	if err := f.Close(); err != nil {
		return Info{}, err
	}
	if err := os.Rename(tmp, destPath); err != nil {
		return Info{}, fmt.Errorf("backup: rename target: %w", err)
	}
	ok = true
	st, err := os.Stat(destPath)
	if err != nil {
		return Info{}, err
	}
	return Info{Path: destPath, SizeBytes: st.Size(), CreatedAt: createdAt * 1000, TotalChunks: int(totalChunks)}, nil
}

// Import 解密 srcPath 到 destDir（必须是空目录或不存在）。成功返回 vault.head 的公开元数据。
// 密码错误返回 ErrPassword；容器损坏返回 ErrCorrupt。调用方负责校验与原子替换。
func Import(srcPath, destDir, password string) (vault.HeadInfo, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return vault.HeadInfo{}, ErrNotBackup
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < HeaderLen+HeadLen+MACLen {
		return vault.HeadInfo{}, ErrNotBackup
	}

	br := bufio.NewReaderSize(f, 1<<20)
	magic := make([]byte, 8)
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != Magic {
		return vault.HeadInfo{}, ErrNotBackup
	}
	hdr, err := readHeader(br)
	if err != nil {
		return vault.HeadInfo{}, err
	}
	if hdr.chunkSize == 0 || hdr.chunkSize > 64<<20 || hdr.totalChunks == 0 {
		return vault.HeadInfo{}, ErrCorrupt
	}
	head := make([]byte, HeadLen)
	if _, err := io.ReadFull(br, head); err != nil {
		return vault.HeadInfo{}, ErrCorrupt
	}
	info, err := vault.ParseHead(head)
	if err != nil {
		return vault.HeadInfo{}, ErrCorrupt
	}
	master, err := vault.UnwrapHead(head, password)
	if err != nil {
		if errors.Is(err, vault.ErrPassword) {
			return vault.HeadInfo{}, ErrPassword
		}
		return vault.HeadInfo{}, ErrCorrupt
	}
	defer crypto.Zero(master)
	encKey, macKey, err := deriveKeys(master)
	if err != nil {
		return vault.HeadInfo{}, ErrCorrupt
	}
	defer crypto.Zero(encKey)
	defer crypto.Zero(macKey)

	ctBytes := st.Size() - HeaderLen - HeadLen - MACLen
	plainSize := ctBytes - int64(hdr.totalChunks)*16
	if plainSize <= 0 {
		return vault.HeadInfo{}, ErrCorrupt
	}
	if uint64((plainSize+int64(hdr.chunkSize)-1)/int64(hdr.chunkSize)) != hdr.totalChunks {
		return vault.HeadInfo{}, ErrCorrupt
	}

	sr := &segmentReader{
		r: br, encKey: encKey, fileNonce: hdr.fileNonce[:], segSize: int64(hdr.chunkSize),
		total: hdr.totalChunks, plainSize: plainSize, mac: hmac.New(sha256.New, macKey),
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return vault.HeadInfo{}, fmt.Errorf("backup: create target dir: %w", err)
	}
	if err := extractTar(sr, destDir); err != nil {
		return vault.HeadInfo{}, err
	}
	if _, err := io.Copy(io.Discard, sr); err != nil {
		return vault.HeadInfo{}, ErrCorrupt
	}
	tail := make([]byte, MACLen)
	if _, err := io.ReadFull(br, tail); err != nil {
		return vault.HeadInfo{}, ErrCorrupt
	}
	if !hmac.Equal(tail, sr.mac.Sum(nil)) {
		return vault.HeadInfo{}, ErrCorrupt
	}
	if _, err := os.Stat(filepath.Join(destDir, vault.FileName)); err != nil {
		return vault.HeadInfo{}, ErrVaultHeadMiss
	}
	if _, err := os.Stat(filepath.Join(destDir, "store.db")); err != nil {
		return vault.HeadInfo{}, ErrCorrupt
	}
	return info, nil
}

func writeHeader(w io.Writer, hdr header) error {
	buf := make([]byte, HeaderLen)
	copy(buf[0:8], Magic)
	binary.BigEndian.PutUint16(buf[8:10], FormatVersion)
	binary.BigEndian.PutUint32(buf[10:14], hdr.chunkSize)
	binary.BigEndian.PutUint64(buf[14:22], hdr.totalChunks)
	copy(buf[22:38], hdr.fileNonce[:])
	binary.BigEndian.PutUint64(buf[38:46], uint64(hdr.createdAt))
	_, err := w.Write(buf)
	return err
}

func readHeader(r io.Reader) (header, error) {
	buf := make([]byte, 38) // version..createdAt
	if _, err := io.ReadFull(r, buf); err != nil {
		return header{}, ErrNotBackup
	}
	if binary.BigEndian.Uint16(buf[0:2]) != FormatVersion {
		return header{}, ErrUnsupported
	}
	var hdr header
	hdr.chunkSize = binary.BigEndian.Uint32(buf[2:6])
	hdr.totalChunks = binary.BigEndian.Uint64(buf[6:14])
	copy(hdr.fileNonce[:], buf[14:30])
	hdr.createdAt = int64(binary.BigEndian.Uint64(buf[30:38]))
	return hdr, nil
}

type segmentWriter struct {
	w       io.Writer
	encKey  []byte
	mac     hash.Hash
	nonce   []byte
	segSize int
	total   uint64
	index   uint64
	buf     []byte
	n       int
}

func newSegmentWriter(w io.Writer, encKey, macKey, fileNonce []byte, segSize int, total uint64) *segmentWriter {
	return &segmentWriter{
		w: w, encKey: encKey, mac: hmac.New(sha256.New, macKey),
		nonce: append([]byte(nil), fileNonce...), segSize: segSize, total: total,
		buf: make([]byte, segSize),
	}
}

func (s *segmentWriter) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n := copy(s.buf[s.n:], p)
		s.n += n
		written += n
		p = p[n:]
		if s.n == s.segSize {
			if err := s.flush(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

func (s *segmentWriter) flush() error {
	if s.n == 0 {
		return nil
	}
	if s.index >= s.total {
		return ErrCorrupt
	}
	ct, err := crypto.SealWithNonce(s.encKey, segmentNonce(s.nonce, s.index), s.buf[:s.n], segmentAAD(s.index, s.total))
	if err != nil {
		return ErrCorrupt
	}
	if _, err := s.w.Write(ct); err != nil {
		return err
	}
	_, _ = s.mac.Write(ct)
	s.index++
	s.n = 0
	return nil
}

func (s *segmentWriter) Close() error {
	if err := s.flush(); err != nil {
		return err
	}
	if s.index != s.total {
		return ErrCorrupt
	}
	_, err := s.w.Write(s.mac.Sum(nil))
	return err
}

type segmentReader struct {
	r         io.Reader
	encKey    []byte
	fileNonce []byte
	segSize   int64
	total     uint64
	index     uint64
	plainSize int64
	plainRead int64
	buf       []byte
	off       int
	mac       hash.Hash
}

func (s *segmentReader) Read(p []byte) (int, error) {
	if s.off >= len(s.buf) {
		if s.plainRead >= s.plainSize {
			return 0, io.EOF
		}
		if s.index >= s.total {
			return 0, ErrCorrupt
		}
		remaining := s.plainSize - int64(s.index)*s.segSize
		ptLen := s.segSize
		if remaining < ptLen {
			ptLen = remaining
		}
		if ptLen <= 0 {
			return 0, ErrCorrupt
		}
		ct := make([]byte, int(ptLen)+16)
		if _, err := io.ReadFull(s.r, ct); err != nil {
			return 0, ErrCorrupt
		}
		_, _ = s.mac.Write(ct)
		pt, err := crypto.OpenWithNonce(s.encKey, segmentNonce(s.fileNonce, s.index), ct, segmentAAD(s.index, s.total))
		if err != nil {
			return 0, ErrCorrupt
		}
		s.buf = pt
		s.off = 0
		s.index++
	}
	n := copy(p, s.buf[s.off:])
	s.off += n
	s.plainRead += int64(n)
	return n, nil
}

func stageVaultDirs(vaultDir, chatDir, filesDir, stage string, head []byte) error {
	if err := os.WriteFile(filepath.Join(stage, vault.FileName), head, 0o600); err != nil {
		return err
	}
	if data, err := os.ReadFile(filepath.Join(vaultDir, "settings.json")); err == nil {
		if err := os.WriteFile(filepath.Join(stage, "settings.json"), data, 0o600); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(chatDir, "store.db")); err == nil {
		if err := snapshotDB(filepath.Join(chatDir, "store.db"), filepath.Join(stage, "store.db")); err != nil {
			return err
		}
	}
	if st, err := os.Stat(filesDir); err == nil && st.IsDir() {
		if err := copyTree(filesDir, filepath.Join(stage, "files")); err != nil {
			return err
		}
	}
	return nil
}

// snapshotDB 用 VACUUM INTO 生成一致快照（docs/04 §7 禁止直接复制 WAL 模式主库）。
func snapshotDB(src, dst string) error {
	dsn := "file:" + filepath.ToSlash(src) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("backup: open store snapshot: %w", err)
	}
	defer db.Close()
	quoted := strings.ReplaceAll(dst, "'", "''")
	if _, err := db.Exec(`VACUUM INTO '` + quoted + `'`); err != nil {
		return fmt.Errorf("backup: vacuum into snapshot: %w", err)
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() || strings.HasSuffix(p, ".part") {
			return nil
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func tarPayloadSize(root string) (int64, error) {
	var size int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		size += 512 + roundBlock(info.Size())
		return nil
	})
	if err != nil {
		return 0, err
	}
	return size + 1024, nil // 两个结尾零块
}

func roundBlock(n int64) int64 { return (n + 511) / 512 * 512 }

func writeTar(root string, w io.Writer) error {
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = path.Clean(filepath.ToSlash(rel))
		hdr.Mode = 0o600
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

func extractTar(r io.Reader, destDir string) error {
	tr := tar.NewReader(r)
	root := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return ErrCorrupt
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." || name == "" || path.IsAbs(name) || strings.HasPrefix(name, "../") {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if rel, err := filepath.Rel(root, target); err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return ErrCorrupt
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return ErrCorrupt
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return ErrCorrupt
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return ErrCorrupt
			}
			if err := out.Close(); err != nil {
				return ErrCorrupt
			}
		default:
			// 符号链接/设备文件一律忽略，避免解包时写出目标目录。
		}
	}
}
