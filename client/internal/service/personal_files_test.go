package service

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
)

func wantErrContains(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("error = %v, want contains %q", err, substr)
	}
}

func newPersonalTestEnv(t *testing.T) (*testEnv, *PersonalFiles) {
	t.Helper()
	env := newTestEnv(t)
	env.createVault(t)
	return env, NewPersonalFiles(env.core)
}

func TestPersonalDirCRUDValidationCountsAndRecursiveDelete(t *testing.T) {
	env, p := newPersonalTestEnv(t)

	root, err := p.CreateDir("工作", nil)
	if err != nil {
		t.Fatalf("create root dir: %v", err)
	}
	if root.ParentID != nil || root.Name != "工作" || root.FileCount != 0 || root.DirCount != 0 || root.CreatedAt <= 0 {
		t.Fatalf("root dto = %+v", root)
	}
	if keys := strings.Join(dtoKeys(t, root), ","); keys != "createdAt,dirCount,fileCount,id,name,parentId,updatedAt" {
		t.Fatalf("PersonalDir keys = %s", keys)
	}
	// 同级重名（忽略大小写）拒绝。
	if _, err := p.CreateDir(" 工作 ", nil); err == nil {
		t.Fatal("duplicate root dir must fail")
	}
	docs, err := p.CreateDir("Docs", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateDir("docs", nil); err == nil || !strings.Contains(err.Error(), "同级目录名称已存在") {
		t.Fatalf("case-insensitive duplicate err = %v", err)
	}
	_ = docs

	// 非法名称。
	for _, bad := range []string{"", "   ", "a/b", "a\\b", ".", "..", strings.Repeat("名", 121)} {
		if _, err := p.CreateDir(bad, nil); err == nil {
			t.Fatalf("invalid dir name %q must fail", bad)
		}
	}
	rootID := root.ID
	level2, err := p.CreateDir("项目A", &rootID)
	if err != nil {
		t.Fatalf("create level2: %v", err)
	}
	if level2.ParentID == nil || *level2.ParentID != root.ID {
		t.Fatalf("level2 parent = %+v", level2)
	}
	level2ID := level2.ID
	level3, err := p.CreateDir("资料", &level2ID)
	if err != nil {
		t.Fatalf("create level3: %v", err)
	}
	sibling, err := p.CreateDir("Sibling", &rootID)
	if err != nil {
		t.Fatalf("create sibling: %v", err)
	}
	_ = sibling

	// 上传一个文件到 level2 以便校验计数与删除约束。
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "a.txt")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UploadFiles(&level2ID, []string{srcFile}); err != nil {
		t.Fatalf("upload: %v", err)
	}

	dirs, err := p.Dirs()
	if err != nil {
		t.Fatalf("dirs: %v", err)
	}
	byID := map[string]PersonalDir{}
	for _, d := range dirs {
		byID[d.ID] = d
	}
	if byID[root.ID].DirCount != 2 || byID[root.ID].FileCount != 0 {
		t.Fatalf("root counts = %+v", byID[root.ID])
	}
	if byID[level2.ID].DirCount != 1 || byID[level2.ID].FileCount != 1 {
		t.Fatalf("level2 counts = %+v", byID[level2.ID])
	}
	if byID[level3.ID].DirCount != 0 || byID[level3.ID].FileCount != 0 {
		t.Fatalf("level3 counts = %+v", byID[level3.ID])
	}

	// 重命名冲突/成功。
	if _, err := p.RenameDir(level2.ID, "sibling"); err == nil || !strings.Contains(err.Error(), "同级目录名称已存在") {
		t.Fatalf("rename duplicate err = %v", err)
	}
	renamed, err := p.RenameDir(level2.ID, "项目B")
	if err != nil || renamed.Name != "项目B" {
		t.Fatalf("rename dir = %+v err=%v", renamed, err)
	}

	// 不能移动到自身或后代；目标不存在拒绝。
	rootID2 := root.ID
	if _, err := p.MoveDir(root.ID, &rootID2); err == nil || !strings.Contains(err.Error(), "不能移动到自身或子目录") {
		t.Fatalf("move to self err = %v", err)
	}
	if _, err := p.MoveDir(root.ID, &level3.ID); err == nil || !strings.Contains(err.Error(), "不能移动到自身或子目录") {
		t.Fatalf("move to descendant err = %v", err)
	}
	missing := "00112233445566778899aabbccddeeff"
	if _, err := p.MoveDir(level2.ID, &missing); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("move to missing err = %v", err)
	}
	// 非法 ID。
	if _, err := p.RenameDir("bad-id", "x"); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("rename invalid id err = %v", err)
	}

	// 非空目录非递归删除拒绝。
	if err := p.DeleteDir(level2.ID, false); err == nil || !strings.Contains(err.Error(), "目录非空") {
		t.Fatalf("non-empty delete err = %v", err)
	}
	// 递归删除子树（含 blob）。
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		t.Fatal(err)
	}
	crypto.Zero(blobKey)
	files, err := st.ListPersonalFiles(level2.ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("files before delete = %+v err=%v", files, err)
	}
	blobFull := filepath.Join(filesDir, filepath.FromSlash(files[0].BlobPath))
	if _, err := os.Stat(blobFull); err != nil {
		t.Fatalf("blob missing before delete: %v", err)
	}
	if err := p.DeleteDir(level2.ID, true); err != nil {
		t.Fatalf("recursive delete: %v", err)
	}
	if _, err := os.Stat(blobFull); !os.IsNotExist(err) {
		t.Fatalf("blob should be removed: %v", err)
	}
	remaining, err := p.Dirs()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range remaining {
		if d.ID == level2.ID || d.ID == level3.ID {
			t.Fatalf("deleted subtree left dir: %+v", d)
		}
	}
	present := map[string]bool{}
	for _, d := range remaining {
		present[d.ID] = true
	}
	if !present[root.ID] || !present[sibling.ID] {
		t.Fatalf("root and sibling should remain: %+v", remaining)
	}
	_ = env
}

func TestPersonalUploadListRenameMoveDeleteAndEncryption(t *testing.T) {
	env, p := newPersonalTestEnv(t)
	rootDir, err := p.CreateDir("资料", nil)
	if err != nil {
		t.Fatal(err)
	}
	rootID := rootDir.ID

	srcDir := t.TempDir()
	txtPath := filepath.Join(srcDir, "笔记.txt")
	txtContent := []byte("hello 个人文件 secret-content")
	if err := os.WriteFile(txtPath, txtContent, 0o600); err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(srcDir, "raw.bin")
	bigContent := bytes.Repeat([]byte("A"), transfer.ChunkSize+123)
	if err := os.WriteFile(bigPath, bigContent, 0o600); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(srcDir, "图.png")
	pngContent := []byte("PNGDATA-not-real")
	if err := os.WriteFile(pngPath, pngContent, 0o600); err != nil {
		t.Fatal(err)
	}

	// 空列表/缺失/目录路径校验。
	if _, err := p.UploadFiles(nil, nil); err == nil || !strings.Contains(err.Error(), "未选择文件") {
		t.Fatalf("empty upload err = %v", err)
	}
	if _, err := p.UploadFiles(nil, []string{filepath.Join(srcDir, "missing.txt")}); err == nil || !strings.Contains(err.Error(), "文件不存在") {
		t.Fatalf("missing path err = %v", err)
	}
	if _, err := p.UploadFiles(nil, []string{srcDir}); err == nil || !strings.Contains(err.Error(), "文件不存在") {
		t.Fatalf("dir path err = %v", err)
	}
	missingDir := "00112233445566778899aabbccddeeff"
	if _, err := p.UploadFiles(&missingDir, []string{txtPath}); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("missing dir err = %v", err)
	}

	// 多文件上传到根，返回顺序与输入一致。
	uploaded, err := p.UploadFiles(nil, []string{txtPath, bigPath, pngPath})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if len(uploaded) != 3 {
		t.Fatalf("uploaded = %d", len(uploaded))
	}
	if uploaded[0].Name != "笔记.txt" || uploaded[1].Name != "raw.bin" || uploaded[2].Name != "图.png" {
		t.Fatalf("upload order = %+v", uploaded)
	}
	if uploaded[0].Size != int64(len(txtContent)) || uploaded[0].BLAKE3 != hex.EncodeToString(crypto.B3(txtContent)) {
		t.Fatalf("txt metadata = %+v", uploaded[0])
	}
	if uploaded[1].TotalChunks != 2 || uploaded[1].Size != int64(len(bigContent)) {
		t.Fatalf("big metadata = %+v", uploaded[1])
	}
	if uploaded[0].SourceKind != "upload" || uploaded[0].PreviewKind != PreviewKindText || !uploaded[0].Previewable {
		t.Fatalf("txt flags = %+v", uploaded[0])
	}
	if uploaded[1].PreviewKind != PreviewKindUnsupported || uploaded[1].Previewable {
		t.Fatalf("bin flags = %+v", uploaded[1])
	}
	if uploaded[0].DirID != nil || uploaded[0].Encryption != (PersonalEncryptionState{AtRest: "encrypted", Preview: "memory-only"}) {
		t.Fatalf("txt dir/enc = %+v", uploaded[0])
	}
	if uploaded[0].MIME == nil || !strings.HasPrefix(*uploaded[0].MIME, "text/plain") {
		t.Fatalf("txt mime = %+v", uploaded[0].MIME)
	}
	if keys := strings.Join(dtoKeys(t, uploaded[0]), ","); keys != "blake3,createdAt,dirId,encryption,id,mime,name,previewKind,previewable,size,sourceChannelId,sourceKind,sourceMessageId,sourcePeerId,totalChunks,updatedAt" {
		t.Fatalf("PersonalFile keys = %s", keys)
	}

	// blob 落盘位置、相对路径、无明文/无临时文件。
	_, st, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		t.Fatal(err)
	}
	crypto.Zero(blobKey)
	rec, err := st.GetPersonalFile(uploaded[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	wantRel := "personal/" + uploaded[0].ID[:2] + "/" + uploaded[0].ID + ".bin"
	if rec.BlobPath != wantRel {
		t.Fatalf("blob path = %q want %q", rec.BlobPath, wantRel)
	}
	blobBytes, err := os.ReadFile(filepath.Join(filesDir, filepath.FromSlash(wantRel)))
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	if bytes.Contains(blobBytes, txtContent) || bytes.Contains(blobBytes, []byte("secret-content")) {
		t.Fatal("plaintext leaked into personal blob")
	}
	_ = filepath.WalkDir(filesDir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		if strings.HasSuffix(path, ".part") {
			t.Fatalf("unexpected temporary part file: %s", path)
		}
		return nil
	})

	// ListFiles 仅返回当前目录；目录不存在报错。
	rootFiles, err := p.ListFiles(nil)
	if err != nil || len(rootFiles) != 3 {
		t.Fatalf("root files = %+v err=%v", rootFiles, err)
	}
	dirFiles, err := p.ListFiles(&rootID)
	if err != nil || len(dirFiles) != 0 || dirFiles == nil {
		t.Fatalf("dir files = %+v err=%v", dirFiles, err)
	}
	if _, err := p.ListFiles(&missingDir); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("missing dir list err = %v", err)
	}

	// 重命名 / 移动 / 删除。
	renamed, err := p.RenameFile(uploaded[0].ID, "改名.txt")
	if err != nil || renamed.Name != "改名.txt" {
		t.Fatalf("rename file = %+v err=%v", renamed, err)
	}
	moved, err := p.MoveFile(uploaded[0].ID, &rootID)
	if err != nil || moved.DirID == nil || *moved.DirID != rootID {
		t.Fatalf("move file = %+v err=%v", moved, err)
	}
	if _, err := p.RenameFile(uploaded[0].ID, "a/b"); err == nil {
		t.Fatal("rename invalid name must fail")
	}
	if _, err := p.MoveFile(uploaded[0].ID, &missingDir); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("move to missing dir err = %v", err)
	}
	if _, err := p.RenameFile(missingDir, "x"); err == nil || !strings.Contains(err.Error(), "个人文件不存在") {
		t.Fatalf("rename missing file err = %v", err)
	}
	if err := p.DeleteFile(uploaded[1].ID); err != nil {
		t.Fatalf("delete file: %v", err)
	}
	if _, err := st.GetPersonalFile(uploaded[1].ID); err != store.ErrNotFound {
		t.Fatalf("deleted record err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(filesDir, "personal", uploaded[1].ID[:2], uploaded[1].ID+".bin")); !os.IsNotExist(err) {
		t.Fatalf("deleted blob should be removed: %v", err)
	}
	if err := p.DeleteFile(uploaded[1].ID); err == nil || !strings.Contains(err.Error(), "个人文件不存在") {
		t.Fatalf("delete missing err = %v", err)
	}

	// 预览：文本 / 图片 / 不支持类型 / 超限。
	preview, err := p.PreviewFile(uploaded[0].ID)
	if err != nil {
		t.Fatalf("preview text: %v", err)
	}
	if preview.Kind != PreviewKindText || preview.Text == nil || *preview.Text != string(txtContent) ||
		preview.Truncated || preview.Encryption != (PersonalEncryptionState{AtRest: "encrypted", Preview: "memory-only"}) {
		t.Fatalf("text preview = %+v", preview)
	}
	imgPreview, err := p.PreviewFile(uploaded[2].ID)
	if err != nil {
		t.Fatalf("preview image: %v", err)
	}
	if imgPreview.Kind != PreviewKindImage || imgPreview.DataURL == nil || !strings.HasPrefix(*imgPreview.DataURL, "data:image/png;base64,") {
		t.Fatalf("image preview = %+v", imgPreview)
	}
	if _, err := p.PreviewFile(uploaded[1].ID); err == nil {
		// uploaded[1] 已被删除，这里预期“个人文件不存在”。
		t.Fatal("preview deleted file must fail")
	}
	unsupported, err := p.UploadFiles(nil, []string{bigPath})
	if err != nil {
		t.Fatalf("upload bin: %v", err)
	}
	if _, err := p.PreviewFile(unsupported[0].ID); err == nil || !strings.Contains(err.Error(), "该文件类型不支持内联预览") {
		t.Fatalf("unsupported preview err = %v", err)
	}
	// 超 20 MiB：直接写入记录（预览在读取 blob 前即拒绝）。
	hugeRec, err := st.PutPersonalFile(store.PersonalFile{
		Name: "huge.txt", BlobPath: "personal/00/not-needed.bin", Size: previewMaxBytes + 1,
		Chunks: 1, MIME: "text/plain", BLAKE3: bytes.Repeat([]byte{1}, 32), State: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.PreviewFile(hugeRec.ID); err == nil || !strings.Contains(err.Error(), "20 MiB") {
		t.Fatalf("oversize preview err = %v", err)
	}

	// 文本截断：>1MiB 读满 1MiB 并标记 truncated。
	longPath := filepath.Join(srcDir, "long.md")
	longContent := bytes.Repeat([]byte("a"), previewTextLimit+200)
	if err := os.WriteFile(longPath, longContent, 0o600); err != nil {
		t.Fatal(err)
	}
	longUpload, err := p.UploadFiles(nil, []string{longPath})
	if err != nil {
		t.Fatal(err)
	}
	longPreview, err := p.PreviewFile(longUpload[0].ID)
	if err != nil {
		t.Fatalf("preview long: %v", err)
	}
	if longPreview.Kind != PreviewKindMarkdown || !longPreview.Truncated || longPreview.Text == nil || len(*longPreview.Text) != previewTextLimit {
		t.Fatalf("truncated preview = kind=%s truncated=%v len=%d", longPreview.Kind, longPreview.Truncated, len(*longPreview.Text))
	}

	// 锁定状态统一 INTERNAL "保险库已锁定"。
	env.core.Lock()
	if _, err := p.Dirs(); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked dirs err = %v", err)
	}
	if _, err := p.ListFiles(nil); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked list err = %v", err)
	}
	if _, err := p.UploadFiles(nil, []string{txtPath}); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked upload err = %v", err)
	}
	if _, err := p.PreviewFile(uploaded[0].ID); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked preview err = %v", err)
	}
}

func TestPersonalImportAttachmentInboundOutboundAndErrors(t *testing.T) {
	env, p := newPersonalTestEnv(t)
	ch, err := NewChannels(env.core).Create("附件信道")
	if err != nil {
		t.Fatal(err)
	}
	chRow, err := env.core.st.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	peer := "0011223344556677"

	// 入站附件（带关联消息 ID）。
	inbound := insertInboundBlob(t, env, chRow.PK, "aaaaaaaaaaaaaaaa", "", "报告.txt", []byte("入站附件正文"), 100)
	recWithMsg := inbound.rec
	recWithMsg.MessageID = bytes.Repeat([]byte{0x11}, 16)
	if err := env.core.st.UpsertFile(recWithMsg); err != nil {
		t.Fatal(err)
	}
	inboundTransferID := hex.EncodeToString(inbound.fileID[:])
	saved, err := p.ImportAttachment(inboundTransferID, nil)
	if err != nil {
		t.Fatalf("import inbound: %v", err)
	}
	if saved.ID == inboundTransferID || len(saved.ID) != 32 {
		t.Fatalf("imported id = %q", saved.ID)
	}
	if saved.Name != "报告.txt" || saved.Size != int64(len("入站附件正文")) ||
		saved.BLAKE3 != hex.EncodeToString(crypto.B3([]byte("入站附件正文"))) ||
		saved.SourceKind != "attachment" {
		t.Fatalf("inbound personal file = %+v", saved)
	}
	if saved.SourceChannelID == nil || *saved.SourceChannelID != ch.ID ||
		saved.SourceMessageID == nil || *saved.SourceMessageID != uuidString(recWithMsg.MessageID) ||
		saved.SourcePeerID != nil {
		t.Fatalf("inbound source fields = %+v", saved)
	}
	preview, err := p.PreviewFile(saved.ID)
	if err != nil || preview.Text == nil || *preview.Text != "入站附件正文" {
		t.Fatalf("preview imported inbound = %+v err=%v", preview, err)
	}
	// 原附件记录保留。
	if _, err := env.core.st.GetFile(inbound.rec.SenderID, inbound.fileID[:]); err != nil {
		t.Fatalf("original inbound record removed: %v", err)
	}

	// 单聊附件来源 peer。
	dmInbound := insertInboundBlob(t, env, chRow.PK, peer, peer, "dm.md", []byte("# dm"), 120)
	dmSaved, err := p.ImportAttachment(hex.EncodeToString(dmInbound.fileID[:]), nil)
	if err != nil {
		t.Fatalf("import dm attachment: %v", err)
	}
	if dmSaved.SourcePeerID == nil || *dmSaved.SourcePeerID != peer {
		t.Fatalf("dm source peer = %+v", dmSaved)
	}

	// 出站附件（源文件明文）。
	outID, outSrc := insertOutboundRecord(t, env, chRow.PK, "out.txt", []byte("出站源文件"), 200)
	outSaved, err := p.ImportAttachment(outID, nil)
	if err != nil {
		t.Fatalf("import outbound: %v", err)
	}
	if outSaved.ID == outID || outSaved.Name != "out.txt" || outSaved.Size != int64(len("出站源文件")) ||
		outSaved.SourceKind != "attachment" {
		t.Fatalf("outbound personal file = %+v", outSaved)
	}
	outPreview, err := p.PreviewFile(outSaved.ID)
	if err != nil || outPreview.Text == nil || *outPreview.Text != "出站源文件" {
		t.Fatalf("preview imported outbound = %+v err=%v", outPreview, err)
	}
	if _, err := os.Stat(outSrc); err != nil {
		t.Fatalf("outbound source should remain: %v", err)
	}

	// 错误分支：非法/不存在传输、目录不存在、未完成状态、源文件缺失。
	if _, err := p.ImportAttachment("not-a-transfer", nil); err == nil || !strings.Contains(err.Error(), "传输不存在") {
		t.Fatalf("bad transfer id err = %v", err)
	}
	if _, err := p.ImportAttachment("00112233445566778899aabbccddeeff", nil); err == nil || !strings.Contains(err.Error(), "传输不存在") {
		t.Fatalf("missing transfer err = %v", err)
	}
	missingDir := "00112233445566778899aabbccddeeff"
	if _, err := p.ImportAttachment(inboundTransferID, &missingDir); err == nil || !strings.Contains(err.Error(), "目录不存在") {
		t.Fatalf("missing dir import err = %v", err)
	}
	// 未完成态。
	unfinishedID := newTestFileID(t)
	unfinished := store.FileRecord{
		FileID: unfinishedID, SenderID: "bbbbbbbbbbbbbbbb", ChannelPK: chRow.PK,
		BlobPath: filepath.Join(env.core.filesDir, "00", "unfinished.bin"), Size: 3, Chunks: 1,
		Bitmap: []byte{}, State: store.FileStateReceiving, Dir: store.DirIn, Name: "u.txt",
		BLAKE3: crypto.B3([]byte("abc")), CreatedAt: 300,
	}
	if err := env.core.st.UpsertFile(unfinished); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ImportAttachment(hex.EncodeToString(unfinishedID[:]), nil); err == nil || !strings.Contains(err.Error(), "传输未完成") {
		t.Fatalf("unfinished import err = %v", err)
	}
	// 出站源文件缺失。
	if err := os.Remove(outSrc); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ImportAttachment(outID, nil); err == nil || !strings.Contains(err.Error(), "源文件不存在或已被移动") {
		t.Fatalf("missing source import err = %v", err)
	}

	// 无明文临时文件：files/personal 下的 blob 均不包含明文。
	_, _, blobKey, filesDir, err := p.unlocked()
	if err != nil {
		t.Fatal(err)
	}
	crypto.Zero(blobKey)
	_ = filepath.WalkDir(filepath.Join(filesDir, "personal"), func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		if !strings.HasSuffix(path, ".bin") {
			t.Fatalf("unexpected non-bin file in personal blob dir: %s", path)
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		for _, plain := range []string{"入站附件正文", "出站源文件", "# dm"} {
			if bytes.Contains(data, []byte(plain)) {
				t.Fatalf("plaintext %q leaked into %s", plain, path)
			}
		}
		return nil
	})
}

func TestPersonalFilesSurviveMigrateStorage(t *testing.T) {
	env, p := newPersonalTestEnv(t)
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "migrate.txt")
	content := []byte("迁移后仍可预览")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := p.UploadFiles(nil, []string{src})
	if err != nil || len(files) != 1 {
		t.Fatalf("upload = %+v err=%v", files, err)
	}
	id := files[0].ID
	oldFilesDir := filepath.Join(env.dir, "files")
	oldBlob := filepath.Join(oldFilesDir, "personal", id[:2], id+".bin")

	root := t.TempDir()
	newChat := filepath.Join(root, "moved-chat")
	newFiles := filepath.Join(newChat, "files")
	if _, err := NewVault(env.core).MigrateStorage(StorageMigrationRequest{ChatDir: &newChat}); err != nil {
		t.Fatalf("migrate storage: %v", err)
	}
	if _, err := os.Stat(oldBlob); err != nil {
		t.Fatalf("old blob should be retained: %v", err)
	}
	newBlob := filepath.Join(newFiles, "personal", id[:2], id+".bin")
	if _, err := os.Stat(newBlob); err != nil {
		t.Fatalf("migrated blob missing: %v", err)
	}
	listed, err := p.ListFiles(nil)
	if err != nil || len(listed) != 1 || listed[0].ID != id || listed[0].Name != "migrate.txt" {
		t.Fatalf("list after migrate = %+v err=%v", listed, err)
	}
	preview, err := p.PreviewFile(id)
	if err != nil || preview.Text == nil || *preview.Text != string(content) {
		t.Fatalf("preview after migrate = %+v err=%v", preview, err)
	}
	rec, err := env.core.st.GetPersonalFile(id)
	if err != nil || rec.BlobPath != "personal/"+id[:2]+"/"+id+".bin" {
		t.Fatalf("blob path should stay relative after migrate: %+v err=%v", rec, err)
	}
}
