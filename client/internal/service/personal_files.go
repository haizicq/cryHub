package service

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"lukechampine.com/blake3"

	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
)

// 个人文件（需求 1）：多级加密目录 + 加密 blob 存储 + 本地路径上传 + 聊天附件转存 + 内存预览。
// 目录名/文件名/MIME 走 store 字段级 AEAD；blob 复用 vault.BlobKey 与 transfer.CreateBlob 布局
// （<filesDir>/personal/<2hex>/<32hex>.bin），DB 只存相对路径，迁移整个 filesDir 时自动跟随。

// PersonalFiles 是 Wails 绑定服务（服务名 PersonalFiles）。
type PersonalFiles struct {
	core *Core
}

// NewPersonalFiles 构造个人文件服务。
func NewPersonalFiles(core *Core) *PersonalFiles { return &PersonalFiles{core: core} }

// PersonalDir 对应 TS PersonalDir。
type PersonalDir struct {
	ID        string  `json:"id"`
	ParentID  *string `json:"parentId"`
	Name      string  `json:"name"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
	FileCount int     `json:"fileCount"`
	DirCount  int     `json:"dirCount"`
}

// PersonalEncryptionState 说明个人文件静态加密与预览方式（不含密钥）。
type PersonalEncryptionState struct {
	AtRest  string `json:"atRest"`
	Preview string `json:"preview"`
}

// PersonalFile 对应 TS PersonalFile。
type PersonalFile struct {
	ID              string                  `json:"id"`
	DirID           *string                 `json:"dirId"`
	Name            string                  `json:"name"`
	Size            int64                   `json:"size"`
	MIME            *string                 `json:"mime"`
	BLAKE3          string                  `json:"blake3"`
	TotalChunks     int                     `json:"totalChunks"`
	CreatedAt       int64                   `json:"createdAt"`
	UpdatedAt       int64                   `json:"updatedAt"`
	SourceKind      string                  `json:"sourceKind"`
	SourceChannelID *string                 `json:"sourceChannelId"`
	SourcePeerID    *string                 `json:"sourcePeerId"`
	SourceMessageID *string                 `json:"sourceMessageId"`
	PreviewKind     string                  `json:"previewKind"`
	Previewable     bool                    `json:"previewable"`
	Encryption      PersonalEncryptionState `json:"encryption"`
}

// PersonalPreview 对应 TS PersonalPreview（仅内存读取，不落临时文件）。
type PersonalPreview struct {
	FileID     string                  `json:"fileId"`
	Kind       string                  `json:"kind"`
	FileName   string                  `json:"fileName"`
	MIME       *string                 `json:"mime"`
	Size       int64                   `json:"size"`
	Text       *string                 `json:"text"`
	DataURL    *string                 `json:"dataUrl"`
	Truncated  bool                    `json:"truncated"`
	Encryption PersonalEncryptionState `json:"encryption"`
}

func personalEncryptionState() PersonalEncryptionState {
	return PersonalEncryptionState{AtRest: "encrypted", Preview: "memory-only"}
}

func (p *PersonalFiles) unlocked() (*Core, *store.Store, []byte, string, error) {
	c := p.core
	c.Touch()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		return nil, nil, nil, "", NewAppError(CodeInternal, "保险库已锁定")
	}
	blobKey := append([]byte(nil), c.vault.BlobKey...)
	filesDir := c.filesDir
	if filesDir == "" {
		filesDir = filepath.Join(c.spaceDir, "files")
	}
	return c, c.st, blobKey, filesDir, nil
}

func normalizePersonalID(raw string) (string, bool) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	b, err := hex.DecodeString(clean)
	if err != nil || len(b) != 16 {
		return "", false
	}
	return hex.EncodeToString(b), true
}

func validatePersonalName(raw string) (string, *AppError) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", NewAppError(CodeInternal, "名称不能为空")
	}
	if utf8.RuneCountInString(name) > 120 {
		return "", NewAppError(CodeInternal, "名称最多 120 个字符")
	}
	if name == "." || name == ".." {
		return "", NewAppError(CodeInternal, "名称包含非法字符")
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", NewAppError(CodeInternal, "名称包含非法字符")
		}
	}
	return name, nil
}

func strPtrOrNil(v string) *string {
	if v == "" {
		return nil
	}
	s := v
	return &s
}

func personalDirDTO(d store.PersonalDir, fileCount, dirCount int) PersonalDir {
	return PersonalDir{
		ID:        d.ID,
		ParentID:  strPtrOrNil(d.ParentID),
		Name:      d.Name,
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
		FileCount: fileCount,
		DirCount:  dirCount,
	}
}

func personalFileDTO(f store.PersonalFile) PersonalFile {
	kind := classifyPreviewKind(f.Name)
	var mimePtr *string
	if f.MIME != "" {
		m := f.MIME
		mimePtr = &m
	}
	sourceKind := "upload"
	if f.SourceKind == store.PersonalSourceAttachment {
		sourceKind = "attachment"
	}
	return PersonalFile{
		ID:              f.ID,
		DirID:           strPtrOrNil(f.DirID),
		Name:            f.Name,
		Size:            f.Size,
		MIME:            mimePtr,
		BLAKE3:          hex.EncodeToString(f.BLAKE3),
		TotalChunks:     int(f.Chunks),
		CreatedAt:       f.CreatedAt,
		UpdatedAt:       f.UpdatedAt,
		SourceKind:      sourceKind,
		SourceChannelID: strPtrOrNil(f.SourceChannelID),
		SourcePeerID:    strPtrOrNil(f.SourcePeerID),
		SourceMessageID: strPtrOrNil(f.SourceMessageID),
		PreviewKind:     kind,
		Previewable:     kind != PreviewKindUnsupported && f.Size <= previewMaxBytes,
		Encryption:      personalEncryptionState(),
	}
}

// dirCountMetrics 返回每个 dirID 的直接文件数与直接子目录数；根目录用 "" 键。
func dirCountMetrics(dirs []store.PersonalDir, files []store.PersonalFile) (map[string]int, map[string]int) {
	fileCounts := make(map[string]int)
	dirCounts := make(map[string]int)
	for _, d := range dirs {
		dirCounts[d.ParentID]++
	}
	for _, f := range files {
		fileCounts[f.DirID]++
	}
	return fileCounts, dirCounts
}

func (p *PersonalFiles) dirDTOByID(st *store.Store, dirID string) (PersonalDir, error) {
	d, err := st.GetPersonalDir(dirID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
		}
		return PersonalDir{}, NewAppError(CodeInternal, "读取目录失败")
	}
	dirs, err := st.ListPersonalDirs()
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "读取目录失败")
	}
	files, err := st.ListAllPersonalFiles()
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "读取文件失败")
	}
	fc, dc := dirCountMetrics(dirs, files)
	return personalDirDTO(*d, fc[d.ID], dc[d.ID]), nil
}

// Dirs 返回全部目录（扁平），按 createdAt ASC, id ASC；含直接文件数与直接子目录数。
func (p *PersonalFiles) Dirs() ([]PersonalDir, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return nil, err
	}
	defer crypto.Zero(blobKey)
	dirs, err := st.ListPersonalDirs()
	if err != nil {
		return nil, NewAppError(CodeInternal, "读取目录失败")
	}
	files, err := st.ListAllPersonalFiles()
	if err != nil {
		return nil, NewAppError(CodeInternal, "读取文件失败")
	}
	fc, dc := dirCountMetrics(dirs, files)
	out := make([]PersonalDir, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, personalDirDTO(d, fc[d.ID], dc[d.ID]))
	}
	return out, nil
}

// CreateDir 在 parentID（nil=根）下新建目录，同级重名（忽略大小写）拒绝。
func (p *PersonalFiles) CreateDir(name string, parentID *string) (PersonalDir, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return PersonalDir{}, err
	}
	defer crypto.Zero(blobKey)
	cleanName, verr := validatePersonalName(name)
	if verr != nil {
		return PersonalDir{}, verr
	}
	var parent string
	if parentID != nil && strings.TrimSpace(*parentID) != "" {
		norm, ok := normalizePersonalID(*parentID)
		if !ok {
			return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
		}
		if _, gerr := st.GetPersonalDir(norm); gerr != nil {
			return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
		}
		parent = norm
	}
	dirs, err := st.ListPersonalDirs()
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "读取目录失败")
	}
	for _, d := range dirs {
		if d.ParentID == parent && strings.EqualFold(d.Name, cleanName) {
			return PersonalDir{}, NewAppError(CodeInternal, "同级目录名称已存在")
		}
	}
	created, err := st.CreatePersonalDir(store.PersonalDir{ParentID: parent, Name: cleanName})
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "保存目录失败")
	}
	return personalDirDTO(created, 0, 0), nil
}

// RenameDir 重命名目录，同级重名（忽略大小写）拒绝。
func (p *PersonalFiles) RenameDir(dirID, name string) (PersonalDir, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return PersonalDir{}, err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(dirID)
	if !ok {
		return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
	}
	cur, err := st.GetPersonalDir(id)
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
	}
	cleanName, verr := validatePersonalName(name)
	if verr != nil {
		return PersonalDir{}, verr
	}
	dirs, err := st.ListPersonalDirs()
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "读取目录失败")
	}
	for _, d := range dirs {
		if d.ID != id && d.ParentID == cur.ParentID && strings.EqualFold(d.Name, cleanName) {
			return PersonalDir{}, NewAppError(CodeInternal, "同级目录名称已存在")
		}
	}
	if _, err := st.UpdatePersonalDir(id, cur.ParentID, cleanName); err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "保存目录失败")
	}
	return p.dirDTOByID(st, id)
}

// MoveDir 移动目录到 parentID（nil=根）；禁止移动到自身或后代，目标同级重名拒绝。
func (p *PersonalFiles) MoveDir(dirID string, parentID *string) (PersonalDir, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return PersonalDir{}, err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(dirID)
	if !ok {
		return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
	}
	cur, err := st.GetPersonalDir(id)
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
	}
	var target string
	if parentID != nil && strings.TrimSpace(*parentID) != "" {
		norm, ok := normalizePersonalID(*parentID)
		if !ok {
			return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
		}
		if _, gerr := st.GetPersonalDir(norm); gerr != nil {
			return PersonalDir{}, NewAppError(CodeInternal, "目录不存在")
		}
		target = norm
	}
	if target == id {
		return PersonalDir{}, NewAppError(CodeInternal, "不能移动到自身或子目录")
	}
	dirs, err := st.ListPersonalDirs()
	if err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "读取目录失败")
	}
	parents := make(map[string]string, len(dirs))
	for _, d := range dirs {
		parents[d.ID] = d.ParentID
		if d.ID != id && d.ParentID == target && strings.EqualFold(d.Name, cur.Name) {
			return PersonalDir{}, NewAppError(CodeInternal, "同级目录名称已存在")
		}
	}
	for walk := target; walk != ""; {
		if walk == id {
			return PersonalDir{}, NewAppError(CodeInternal, "不能移动到自身或子目录")
		}
		next, exists := parents[walk]
		if !exists {
			break
		}
		walk = next
	}
	if _, err := st.UpdatePersonalDir(id, target, cur.Name); err != nil {
		return PersonalDir{}, NewAppError(CodeInternal, "保存目录失败")
	}
	return p.dirDTOByID(st, id)
}

// DeleteDir 删除目录；非空目录在 recursive=false 时拒绝，recursive=true 删除子树与 blob。
func (p *PersonalFiles) DeleteDir(dirID string, recursive bool) error {
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		return err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(dirID)
	if !ok {
		return NewAppError(CodeInternal, "目录不存在")
	}
	dirs, err := st.ListPersonalDirs()
	if err != nil {
		return NewAppError(CodeInternal, "读取目录失败")
	}
	allFiles, err := st.ListAllPersonalFiles()
	if err != nil {
		return NewAppError(CodeInternal, "读取文件失败")
	}
	found := false
	children := make(map[string][]string)
	for _, d := range dirs {
		if d.ID == id {
			found = true
		}
		if d.ParentID != "" {
			children[d.ParentID] = append(children[d.ParentID], d.ID)
		}
	}
	if !found {
		return NewAppError(CodeInternal, "目录不存在")
	}
	if !recursive {
		if len(children[id]) > 0 {
			return NewAppError(CodeInternal, "目录非空")
		}
		for _, f := range allFiles {
			if f.DirID == id {
				return NewAppError(CodeInternal, "目录非空")
			}
		}
	}
	// 收集子树目录 ID。
	ids := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(ids); i++ {
		for _, child := range children[ids[i]] {
			if !seen[child] {
				seen[child] = true
				ids = append(ids, child)
			}
		}
	}
	var blobs []string
	for _, f := range allFiles {
		if f.DirID != "" && seen[f.DirID] {
			blobs = append(blobs, f.BlobPath)
		}
	}
	if err := st.DeletePersonalDirTree(ids); err != nil {
		return NewAppError(CodeInternal, "删除目录失败")
	}
	for _, rel := range blobs {
		_ = os.Remove(filepath.Join(filesDir, filepath.FromSlash(rel)))
	}
	return nil
}

// ListFiles 列出目录的直接文件（nil=根）；目录不存在报错；空返回非 nil []。
func (p *PersonalFiles) ListFiles(dirID *string) ([]PersonalFile, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return nil, err
	}
	defer crypto.Zero(blobKey)
	dirKey := ""
	if dirID != nil && strings.TrimSpace(*dirID) != "" {
		norm, ok := normalizePersonalID(*dirID)
		if !ok {
			return nil, NewAppError(CodeInternal, "目录不存在")
		}
		if _, gerr := st.GetPersonalDir(norm); gerr != nil {
			return nil, NewAppError(CodeInternal, "目录不存在")
		}
		dirKey = norm
	} else if dirID != nil {
		// 显式空串也视为根。
		dirID = nil
	}
	recs, err := st.ListPersonalFiles(dirKey)
	if err != nil {
		return nil, NewAppError(CodeInternal, "读取文件失败")
	}
	out := make([]PersonalFile, 0, len(recs))
	for _, rec := range recs {
		out = append(out, personalFileDTO(rec))
	}
	return out, nil
}

// resolveDirTarget 校验可选目录参数：nil/空=根，否则必须是已存在目录。
func resolveDirTarget(st *store.Store, dirID *string) (string, error) {
	if dirID == nil || strings.TrimSpace(*dirID) == "" {
		return "", nil
	}
	norm, ok := normalizePersonalID(*dirID)
	if !ok {
		return "", NewAppError(CodeInternal, "目录不存在")
	}
	if _, err := st.GetPersonalDir(norm); err != nil {
		return "", NewAppError(CodeInternal, "目录不存在")
	}
	return norm, nil
}

// UploadFiles 加密保存本地文件到指定目录（nil=根）；不落明文临时文件。
func (p *PersonalFiles) UploadFiles(dirID *string, paths []string) ([]PersonalFile, error) {
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		return nil, err
	}
	defer crypto.Zero(blobKey)
	targetDir, derr := resolveDirTarget(st, dirID)
	if derr != nil {
		return nil, derr
	}
	if len(paths) == 0 {
		return nil, NewAppError(CodeInternal, "未选择文件")
	}
	// 先校验全部路径均为普通文件，避免部分写入后才发现非法输入。
	type srcInfo struct {
		path string
		name string
	}
	srcs := make([]srcInfo, 0, len(paths))
	for _, path := range paths {
		info, serr := os.Stat(path)
		if serr != nil || !info.Mode().IsRegular() {
			return nil, NewAppError(CodeInternal, "文件不存在")
		}
		srcs = append(srcs, srcInfo{path: path, name: filepath.Base(path)})
	}
	out := make([]PersonalFile, 0, len(srcs))
	for _, src := range srcs {
		rec, uerr := uploadOnePersonalFile(st, filesDir, blobKey, targetDir, src.path, src.name)
		if uerr != nil {
			return nil, uerr
		}
		out = append(out, personalFileDTO(rec))
	}
	return out, nil
}

func personalBlobRelPath(hexID string) string {
	return "personal/" + hexID[:2] + "/" + hexID + ".bin"
}

func removePersonalBlob(filesDir string, fileID [16]byte) {
	part, final := transfer.BlobPaths(filepath.Join(filesDir, "personal"), fileID)
	_ = os.Remove(part)
	_ = os.Remove(final)
}

func uploadOnePersonalFile(st *store.Store, filesDir string, blobKey []byte, dirID, path, name string) (store.PersonalFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return store.PersonalFile{}, NewAppError(CodeInternal, "文件不存在")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return store.PersonalFile{}, NewAppError(CodeInternal, "文件不存在")
	}
	if _, verr := validatePersonalName(name); verr != nil {
		return store.PersonalFile{}, verr
	}
	h := blake3.New(32, nil)
	size, err := io.Copy(h, f)
	if err != nil {
		return store.PersonalFile{}, NewAppError(CodeInternal, "读取文件失败")
	}
	sum := h.Sum(nil)
	var b3 [32]byte
	copy(b3[:], sum)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return store.PersonalFile{}, NewAppError(CodeInternal, "读取文件失败")
	}
	var fid [16]byte
	if _, err := rand.Read(fid[:]); err != nil {
		return store.PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	chunks := uint32(0)
	if size > 0 {
		chunks = uint32((size + int64(transfer.ChunkSize) - 1) / int64(transfer.ChunkSize))
	}
	blob, err := transfer.CreateBlob(transfer.BlobOptions{
		Dir:       filepath.Join(filesDir, "personal"),
		FileID:    fid,
		PlainSize: size,
		BLAKE3:    b3,
		BlobKey:   blobKey,
	})
	if err != nil {
		return store.PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	for i := uint32(0); i < chunks; i++ {
		n := chunkPlainLen(size, i)
		buf := make([]byte, n)
		if _, rerr := io.ReadFull(f, buf); rerr != nil {
			_ = blob.Discard()
			removePersonalBlob(filesDir, fid)
			crypto.Zero(buf)
			return store.PersonalFile{}, NewAppError(CodeInternal, "读取文件失败")
		}
		werr := blob.WriteChunk(i, buf)
		crypto.Zero(buf)
		if werr != nil {
			_ = blob.Discard()
			removePersonalBlob(filesDir, fid)
			return store.PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
		}
	}
	if _, ferr := blob.Finish(); ferr != nil {
		removePersonalBlob(filesDir, fid)
		return store.PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	hexID := hex.EncodeToString(fid[:])
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	now := time.Now().UnixMilli()
	rec, perr := st.PutPersonalFile(store.PersonalFile{
		ID:         hexID,
		DirID:      dirID,
		BlobPath:   personalBlobRelPath(hexID),
		Size:       size,
		Chunks:     chunks,
		Name:       name,
		MIME:       mimeType,
		BLAKE3:     sum,
		State:      1,
		SourceKind: store.PersonalSourceUpload,
		CreatedAt:  now,
		UpdatedAt:  now,
	})
	if perr != nil {
		removePersonalBlob(filesDir, fid)
		return store.PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	rec.BLAKE3 = sum
	return rec, nil
}

// ImportAttachment 把已完成的聊天附件（入站密文或出站源文件）复制为新的加密个人文件。
func (p *PersonalFiles) ImportAttachment(transferID string, dirID *string) (PersonalFile, error) {
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		return PersonalFile{}, err
	}
	defer crypto.Zero(blobKey)
	targetDir, derr := resolveDirTarget(st, dirID)
	if derr != nil {
		return PersonalFile{}, derr
	}
	clean := strings.ToLower(strings.TrimSpace(transferID))
	clean = strings.ReplaceAll(clean, "-", "")
	raw, hexErr := hex.DecodeString(clean)
	if hexErr != nil || len(raw) != 16 {
		return PersonalFile{}, NewAppError(CodeInternal, "传输不存在")
	}
	channelID, senderID, ferr := st.FindFileChannel(raw)
	if ferr != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "传输不存在")
	}
	rec, gerr := st.GetFile(senderID, raw)
	if gerr != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "传输不存在")
	}
	if rec.State != store.FileStateDone {
		return PersonalFile{}, NewAppError(CodeInternal, "传输未完成，无法转存")
	}
	var fid [16]byte
	if _, err := rand.Read(fid[:]); err != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	var b3 [32]byte
	copy(b3[:], rec.BLAKE3)
	blob, err := transfer.CreateBlob(transfer.BlobOptions{
		Dir:       filepath.Join(filesDir, "personal"),
		FileID:    fid,
		PlainSize: rec.Size,
		BLAKE3:    b3,
		BlobKey:   blobKey,
	})
	if err != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	fail := func(msg string) (PersonalFile, error) {
		_ = blob.Discard()
		removePersonalBlob(filesDir, fid)
		return PersonalFile{}, NewAppError(CodeInternal, msg)
	}
	if rec.Dir == store.DirOut {
		src, oerr := os.Open(rec.BlobPath)
		if oerr != nil {
			return fail("源文件不存在或已被移动")
		}
		for i := uint32(0); i < rec.Chunks; i++ {
			n := chunkPlainLen(rec.Size, i)
			if n <= 0 {
				break
			}
			buf := make([]byte, n)
			if _, rerr := io.ReadFull(src, buf); rerr != nil {
				_ = src.Close()
				crypto.Zero(buf)
				return fail("源文件不存在或已被移动")
			}
			werr := blob.WriteChunk(i, buf)
			crypto.Zero(buf)
			if werr != nil {
				_ = src.Close()
				return fail("保存文件失败")
			}
		}
		_ = src.Close()
	} else {
		srcBlob, oerr := transfer.OpenBlob(resolveInboundBlobPath(*rec), blobKey)
		if oerr != nil {
			return fail("文件不存在或已被移动")
		}
		for i := uint32(0); i < rec.Chunks; i++ {
			n := chunkPlainLen(rec.Size, i)
			if n <= 0 {
				break
			}
			buf := make([]byte, n)
			got, rerr := srcBlob.ReadChunkPlain(i, buf)
			if rerr != nil || got != n {
				_ = srcBlob.Close()
				crypto.Zero(buf)
				return fail("解密文件失败")
			}
			werr := blob.WriteChunk(i, buf[:got])
			crypto.Zero(buf)
			if werr != nil {
				_ = srcBlob.Close()
				return fail("保存文件失败")
			}
		}
		_ = srcBlob.Close()
	}
	if _, ferr := blob.Finish(); ferr != nil {
		removePersonalBlob(filesDir, fid)
		return PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	hexID := hex.EncodeToString(fid[:])
	sourceMessage := ""
	if len(rec.MessageID) == 16 {
		sourceMessage = uuidString(rec.MessageID)
	}
	now := time.Now().UnixMilli()
	saved, perr := st.PutPersonalFile(store.PersonalFile{
		ID:              hexID,
		DirID:           targetDir,
		BlobPath:        personalBlobRelPath(hexID),
		Size:            rec.Size,
		Chunks:          rec.Chunks,
		Name:            rec.Name,
		MIME:            rec.MIME,
		BLAKE3:          rec.BLAKE3,
		State:           1,
		SourceKind:      store.PersonalSourceAttachment,
		SourceChannelID: channelID,
		SourcePeerID:    rec.PeerID,
		SourceMessageID: sourceMessage,
		CreatedAt:       now,
		UpdatedAt:       now,
	})
	if perr != nil {
		removePersonalBlob(filesDir, fid)
		return PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	return personalFileDTO(saved), nil
}

// RenameFile 重命名个人文件。
func (p *PersonalFiles) RenameFile(fileID, name string) (PersonalFile, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return PersonalFile{}, err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(fileID)
	if !ok {
		return PersonalFile{}, NewAppError(CodeInternal, "个人文件不存在")
	}
	if _, gerr := st.GetPersonalFile(id); gerr != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "个人文件不存在")
	}
	cleanName, verr := validatePersonalName(name)
	if verr != nil {
		return PersonalFile{}, verr
	}
	updated, uerr := st.UpdatePersonalFileName(id, cleanName)
	if uerr != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	return personalFileDTO(*updated), nil
}

// MoveFile 把个人文件移动到指定目录（nil=根）。
func (p *PersonalFiles) MoveFile(fileID string, dirID *string) (PersonalFile, error) {
	_, st, blobKey, _, err := p.unlocked()
	if err != nil {
		return PersonalFile{}, err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(fileID)
	if !ok {
		return PersonalFile{}, NewAppError(CodeInternal, "个人文件不存在")
	}
	if _, gerr := st.GetPersonalFile(id); gerr != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "个人文件不存在")
	}
	target, derr := resolveDirTarget(st, dirID)
	if derr != nil {
		return PersonalFile{}, derr
	}
	updated, merr := st.MovePersonalFile(id, target)
	if merr != nil {
		return PersonalFile{}, NewAppError(CodeInternal, "保存文件失败")
	}
	return personalFileDTO(*updated), nil
}

// DeleteFile 删除个人文件记录与对应加密 blob。
func (p *PersonalFiles) DeleteFile(fileID string) error {
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		return err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(fileID)
	if !ok {
		return NewAppError(CodeInternal, "个人文件不存在")
	}
	rec, gerr := st.GetPersonalFile(id)
	if gerr != nil {
		return NewAppError(CodeInternal, "个人文件不存在")
	}
	if derr := st.DeletePersonalFile(id); derr != nil {
		return NewAppError(CodeInternal, "删除文件失败")
	}
	_ = os.Remove(filepath.Join(filesDir, filepath.FromSlash(rec.BlobPath)))
	if raw, herr := hex.DecodeString(id); herr == nil && len(raw) == 16 {
		var fid [16]byte
		copy(fid[:], raw)
		part, _ := transfer.BlobPaths(filepath.Join(filesDir, "personal"), fid)
		_ = os.Remove(part)
	}
	return nil
}

// PreviewFile 在内存中解密并生成预览（图片 dataURL / 文本类最多 1 MiB），不落临时文件。
func (p *PersonalFiles) PreviewFile(fileID string) (PersonalPreview, error) {
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		return PersonalPreview{}, err
	}
	defer crypto.Zero(blobKey)
	id, ok := normalizePersonalID(fileID)
	if !ok {
		return PersonalPreview{}, NewAppError(CodeInternal, "个人文件不存在")
	}
	rec, gerr := st.GetPersonalFile(id)
	if gerr != nil {
		return PersonalPreview{}, NewAppError(CodeInternal, "个人文件不存在")
	}
	kind := classifyPreviewKind(rec.Name)
	if kind == PreviewKindUnsupported {
		return PersonalPreview{}, NewAppError(CodeInternal, "该文件类型不支持内联预览，请使用本地软件打开")
	}
	if rec.Size > previewMaxBytes {
		return PersonalPreview{}, NewAppError(CodeInternal, "文件超过 20 MiB，仅支持另存为或本地打开")
	}
	var mimePtr *string
	if rec.MIME != "" {
		m := rec.MIME
		mimePtr = &m
	}
	out := PersonalPreview{
		FileID:     rec.ID,
		Kind:       kind,
		FileName:   rec.Name,
		MIME:       mimePtr,
		Size:       rec.Size,
		Encryption: personalEncryptionState(),
	}
	if kind == PreviewKindImage {
		data, rerr := readPersonalPrefix(filesDir, *rec, blobKey, 0)
		if rerr != nil {
			return PersonalPreview{}, rerr
		}
		dataURL := "data:" + imageMIMEFor(rec.Name, rec.MIME) + ";base64," + base64.StdEncoding.EncodeToString(data)
		out.DataURL = &dataURL
		return out, nil
	}
	data, rerr := readPersonalPrefix(filesDir, *rec, blobKey, previewTextLimit)
	if rerr != nil {
		return PersonalPreview{}, rerr
	}
	truncated := rec.Size > previewTextLimit
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if truncated && strings.HasSuffix(text, "\uFFFD") {
		text = strings.TrimSuffix(text, "\uFFFD")
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	out.Text = &text
	out.Truncated = truncated
	return out, nil
}

func readPersonalPrefix(filesDir string, rec store.PersonalFile, blobKey []byte, limit int64) ([]byte, error) {
	blob, err := transfer.OpenBlob(filepath.Join(filesDir, filepath.FromSlash(rec.BlobPath)), blobKey)
	if err != nil {
		return nil, NewAppError(CodeInternal, "文件不存在或已被移动")
	}
	defer blob.Close()
	var buf bytes.Buffer
	for i := uint32(0); i < rec.Chunks; i++ {
		n := chunkPlainLen(rec.Size, i)
		if n <= 0 {
			break
		}
		chunk := make([]byte, n)
		got, rerr := blob.ReadChunkPlain(i, chunk)
		if rerr != nil {
			crypto.Zero(chunk)
			return nil, NewAppError(CodeInternal, "读取文件失败")
		}
		if got < n {
			chunk = chunk[:got]
		}
		if limit > 0 && int64(buf.Len()+len(chunk)) > limit {
			need := int(limit) - buf.Len()
			if need > 0 {
				buf.Write(chunk[:need])
			}
			crypto.Zero(chunk)
			break
		}
		buf.Write(chunk)
		crypto.Zero(chunk)
		if limit > 0 && int64(buf.Len()) >= limit {
			break
		}
	}
	return buf.Bytes(), nil
}
