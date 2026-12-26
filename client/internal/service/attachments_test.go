package service

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/shared/crypto"
)

type inboundFixture struct {
	fileID [16]byte
	rec    store.FileRecord
}

func newTestFileID(t *testing.T) [16]byte {
	t.Helper()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return id
}

// insertInboundBlob 在测试环境中生成真实加密入站 blob 并写入 files 记录（模拟已完成接收）。
func insertInboundBlob(t *testing.T, env *testEnv, channelPK int64, senderID, peerID, name string, plain []byte, createdAt int64) inboundFixture {
	t.Helper()
	fileID := newTestFileID(t)
	chunks := uint32(0)
	if len(plain) > 0 {
		chunks = uint32((len(plain) + transfer.ChunkSize - 1) / transfer.ChunkSize)
	}
	sum := crypto.B3(plain)
	var b3 [32]byte
	copy(b3[:], sum)

	env.core.mu.Lock()
	blobKey := append([]byte(nil), env.core.vault.BlobKey...)
	filesDir := env.core.filesDir
	env.core.mu.Unlock()

	blob, err := transfer.CreateBlob(transfer.BlobOptions{
		Dir: filesDir, FileID: fileID, PlainSize: int64(len(plain)), BLAKE3: b3, BlobKey: blobKey,
	})
	if err != nil {
		t.Fatalf("create blob: %v", err)
	}
	for i := uint32(0); i < chunks; i++ {
		off := int(i) * transfer.ChunkSize
		end := off + transfer.ChunkSize
		if end > len(plain) {
			end = len(plain)
		}
		if err := blob.WriteChunk(i, plain[off:end]); err != nil {
			t.Fatalf("write chunk %d: %v", i, err)
		}
	}
	finalPath, err := blob.Finish()
	if err != nil {
		t.Fatalf("finish blob: %v", err)
	}
	bm := transfer.NewBitmap(chunks)
	for i := uint32(0); i < chunks; i++ {
		bm.Set(i)
	}
	rec := store.FileRecord{
		FileID: fileID, SenderID: senderID, PeerID: peerID, ChannelPK: channelPK,
		BlobPath: finalPath, Size: int64(len(plain)), Chunks: chunks, Bitmap: bm,
		State: store.FileStateDone, Dir: store.DirIn,
		Name: name, MIME: "application/octet-stream", BLAKE3: sum, CreatedAt: createdAt,
	}
	if err := env.core.st.UpsertFile(rec); err != nil {
		t.Fatalf("upsert inbound record: %v", err)
	}
	return inboundFixture{fileID: fileID, rec: rec}
}

func insertOutboundRecord(t *testing.T, env *testEnv, channelPK int64, name string, content []byte, createdAt int64) (string, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatalf("write source: %v", err)
	}
	fileID := newTestFileID(t)
	rec := store.FileRecord{
		FileID: fileID, SenderID: env.core.selfID, PeerID: "", ChannelPK: channelPK,
		BlobPath: src, Size: int64(len(content)), Chunks: 1, Bitmap: transfer.NewBitmap(1),
		State: store.FileStateDone, Dir: store.DirOut,
		Name: name, MIME: "application/octet-stream", BLAKE3: crypto.B3(content), CreatedAt: createdAt,
	}
	if err := env.core.st.UpsertFile(rec); err != nil {
		t.Fatalf("upsert outbound record: %v", err)
	}
	return hex.EncodeToString(fileID[:]), src
}

func TestAttachmentsMetadataEncryptionAndFiltering(t *testing.T) {
	// 使用支持文件帧的假会话，便于顺带验证 List 的 Transfer DTO 新字段。
	env := newTestEnvWith(t, func(o *Options) { o.Dialer = &fileDialer{} })
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("附件信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, err := env.core.st.GetChannel(ch.ID)
	if err != nil {
		t.Fatalf("get channel: %v", err)
	}
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })

	peer := "0011223344556677"
	groupOld := insertInboundBlob(t, env, chRow.PK, "aaaaaaaaaaaaaaaa", "", "photo.png", []byte("PNGDATA"), 100)
	groupNew := insertInboundBlob(t, env, chRow.PK, "bbbbbbbbbbbbbbbb", "", "notes.txt", []byte("hello"), 200)
	dm := insertInboundBlob(t, env, chRow.PK, peer, peer, "dm.md", []byte("# hi"), 150)
	outID, outSrc := insertOutboundRecord(t, env, chRow.PK, "report.pdf", []byte("%PDF-1.4"), 300)

	// 群聊附件：peerId=null 只返回 peer_id='' 的记录，按 createdAt 降序。
	group, err := tr.Attachments(ch.ID, nil)
	if err != nil {
		t.Fatalf("attachments group: %v", err)
	}
	if len(group) != 3 {
		t.Fatalf("group attachments = %d, want 3: %+v", len(group), group)
	}
	if group[0].ID != outID || group[1].ID != hex.EncodeToString(groupNew.fileID[:]) || group[2].ID != hex.EncodeToString(groupOld.fileID[:]) {
		t.Fatalf("group order wrong: %+v", group)
	}
	if group[0].Direction != "out" || group[0].SenderID != env.core.selfID || group[0].CreatedAt != 300000 || group[0].PeerID != nil {
		t.Fatalf("outbound attachment = %+v", group[0])
	}
	if group[0].Encryption != (EncryptionState{Transport: "e2ee", AtRest: "plaintext-source", Preview: "plaintext-source"}) {
		t.Fatalf("outbound encryption = %+v", group[0].Encryption)
	}
	if group[1].Direction != "in" || group[1].SenderID != "bbbbbbbbbbbbbbbb" || group[1].CreatedAt != 200000 || group[1].ChannelID != ch.ID {
		t.Fatalf("inbound attachment = %+v", group[1])
	}
	if group[1].Encryption != (EncryptionState{Transport: "e2ee", AtRest: "encrypted", Preview: "plaintext-temp"}) {
		t.Fatalf("inbound encryption = %+v", group[1].Encryption)
	}
	if group[1].PreviewKind != PreviewKindText || !group[1].Previewable || !group[1].Openable || group[1].State != "done" {
		t.Fatalf("inbound flags = %+v", group[1])
	}
	if group[2].PreviewKind != PreviewKindImage || group[2].File.Name != "photo.png" || group[2].File.Size != 7 {
		t.Fatalf("image attachment = %+v", group[2])
	}
	if keys := strings.Join(dtoKeys(t, group[1]), ","); keys != "channelId,createdAt,direction,encryption,file,id,messageId,openable,peerId,previewKind,previewable,senderId,state" {
		t.Fatalf("Attachment JSON keys = %s", keys)
	}

	// 单聊附件：按对端过滤（大小写/空白归一）。
	upper := "  " + strings.ToUpper(peer) + " "
	dmList, err := tr.Attachments(ch.ID, &upper)
	if err != nil || len(dmList) != 1 || dmList[0].ID != hex.EncodeToString(dm.fileID[:]) {
		t.Fatalf("dm attachments = %+v err=%v", dmList, err)
	}
	if dmList[0].PeerID == nil || *dmList[0].PeerID != peer || dmList[0].PreviewKind != PreviewKindMarkdown {
		t.Fatalf("dm attachment = %+v", dmList[0])
	}

	// 错误分支。
	badPeer := "xyz"
	if _, err := tr.Attachments(ch.ID, &badPeer); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "成员 ID 无效") {
		t.Fatalf("invalid peer err = %v", err)
	}
	if _, err := tr.Attachments("bad-channel", nil); err == nil || AsAppError(err).Code != CodeChannelInvalid {
		t.Fatalf("invalid channel err = %v", err)
	}

	// 空列表必须返回 [] 非 nil。
	emptyChannel, err := NewChannels(env.core).Create("空信道")
	if err != nil {
		t.Fatalf("create empty channel: %v", err)
	}
	empty, err := tr.Attachments(emptyChannel.ID, nil)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty attachments = %#v err=%v", empty, err)
	}

	// List 的 Transfer DTO 也必须带 createdAt / senderId（毫秒/成员 ID）。
	listed, err := tr.List(ch.ID)
	if err != nil || len(listed) != 4 {
		t.Fatalf("list = %+v err=%v", listed, err)
	}
	keys := strings.Join(dtoKeys(t, listed[0]), ",")
	if keys != "bytesDone,bytesTotal,channelId,chunksDone,chunksTotal,createdAt,direction,error,file,id,messageId,peerId,senderId,state" {
		t.Fatalf("Transfer JSON keys = %s", keys)
	}
	if _, err := os.Stat(outSrc); err != nil {
		t.Fatalf("outbound source missing: %v", err)
	}
	if _, err := tr.Attachments(ch.ID, nil); err != nil {
		t.Fatalf("attachments after list: %v", err)
	}

	// 锁定后拒绝读取。
	env.core.Lock()
	if _, err := tr.Attachments(ch.ID, nil); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked attachments err = %v", err)
	}
}

func TestPreviewContentKindsAndLimits(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("预览信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, _ := env.core.st.GetChannel(ch.ID)
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })

	idOf := func(f inboundFixture) string { return hex.EncodeToString(f.fileID[:]) }
	txt := insertInboundBlob(t, env, chRow.PK, "peer000000000001", "", "readme.txt", []byte("\uFEFFhello world"), 1)
	csv := insertInboundBlob(t, env, chRow.PK, "peer000000000001", "", "table.csv", []byte("a,b\n1,2\n"), 2)
	md := insertInboundBlob(t, env, chRow.PK, "peer000000000001", "", "doc.markdown", []byte("# 标题\n正文"), 3)
	img := insertInboundBlob(t, env, chRow.PK, "peer000000000001", "", "pic.png", []byte{0x89, 0x50, 0x4e, 0x47}, 4)
	zip := insertInboundBlob(t, env, chRow.PK, "peer000000000001", "", "archive.zip", []byte("PK\x03\x04"), 5)
	outID, _ := insertOutboundRecord(t, env, chRow.PK, "notes.txt", []byte("本地明文源"), 6)

	// 文本：BOM 去除，kind=text，UTF-8 原文，dataUrl 为 null。
	content, err := tr.PreviewContent(idOf(txt))
	if err != nil {
		t.Fatalf("preview txt: %v", err)
	}
	if content.Kind != PreviewKindText || content.Text == nil || *content.Text != "hello world" || content.DataURL != nil || content.Truncated || content.CacheExpiresAt != nil {
		t.Fatalf("txt preview = %+v", content)
	}
	if content.TransferID != idOf(txt) || content.FileName != "readme.txt" || content.Size != 14 || content.MIME == nil || *content.MIME != "application/octet-stream" {
		t.Fatalf("txt metadata = %+v", content)
	}
	if keys := strings.Join(dtoKeys(t, content), ","); keys != "cacheExpiresAt,dataUrl,encryption,fileName,kind,mime,size,text,transferId,truncated" {
		t.Fatalf("PreviewContent keys = %s", keys)
	}

	csvContent, err := tr.PreviewContent(idOf(csv))
	if err != nil || csvContent.Kind != PreviewKindCSV || csvContent.Text == nil || *csvContent.Text != "a,b\n1,2\n" {
		t.Fatalf("csv preview = %+v err=%v", csvContent, err)
	}
	mdContent, err := tr.PreviewContent(idOf(md))
	if err != nil || mdContent.Kind != PreviewKindMarkdown || mdContent.Text == nil || *mdContent.Text != "# 标题\n正文" {
		t.Fatalf("md preview = %+v err=%v", mdContent, err)
	}

	imgContent, err := tr.PreviewContent(idOf(img))
	if err != nil {
		t.Fatalf("preview image: %v", err)
	}
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47})
	if imgContent.Kind != PreviewKindImage || imgContent.DataURL == nil || *imgContent.DataURL != wantURL || imgContent.Text != nil {
		t.Fatalf("image preview = %+v", imgContent)
	}

	// 出站源文件也可预览（plaintext-source）。
	outContent, err := tr.PreviewContent(outID)
	if err != nil || outContent.Kind != PreviewKindText || outContent.Text == nil || *outContent.Text != "本地明文源" {
		t.Fatalf("outbound preview = %+v err=%v", outContent, err)
	}
	if outContent.Encryption != (EncryptionState{Transport: "e2ee", AtRest: "plaintext-source", Preview: "plaintext-source"}) {
		t.Fatalf("outbound preview encryption = %+v", outContent.Encryption)
	}

	// 不支持的扩展名 → INTERNAL。
	if _, err := tr.PreviewContent(idOf(zip)); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "不支持内联预览") {
		t.Fatalf("unsupported preview err = %v", err)
	}
	// 不存在的传输 → INTERNAL。
	if _, err := tr.PreviewContent(strings.Repeat("0", 32)); err == nil || !strings.Contains(err.Error(), "传输不存在") {
		t.Fatalf("missing transfer err = %v", err)
	}
	// 未完成状态 → INTERNAL。
	receivingID := newTestFileID(t)
	if err := env.core.st.UpsertFile(store.FileRecord{
		FileID: receivingID, SenderID: "peer000000000001", ChannelPK: chRow.PK,
		BlobPath: filepath.Join(env.core.filesDir, "00", hex.EncodeToString(receivingID[:])+".bin.part"),
		Size:     10, Chunks: 1, State: store.FileStateReceiving, Dir: store.DirIn,
		Name: "pending.txt", CreatedAt: 7,
	}); err != nil {
		t.Fatalf("upsert receiving: %v", err)
	}
	if _, err := tr.PreviewContent(hex.EncodeToString(receivingID[:])); err == nil || !strings.Contains(err.Error(), "传输未完成") {
		t.Fatalf("receiving preview err = %v", err)
	}
	// 超过 20 MiB → INTERNAL（不读取内容）。
	overID := newTestFileID(t)
	if err := env.core.st.UpsertFile(store.FileRecord{
		FileID: overID, SenderID: "peer000000000001", ChannelPK: chRow.PK,
		BlobPath: filepath.Join(env.core.filesDir, "00", "missing.bin"),
		Size:     previewMaxBytes + 1, Chunks: 1, State: store.FileStateDone, Dir: store.DirIn,
		Name: "big.txt", CreatedAt: 8,
	}); err != nil {
		t.Fatalf("upsert oversize: %v", err)
	}
	if _, err := tr.PreviewContent(hex.EncodeToString(overID[:])); err == nil || !strings.Contains(err.Error(), "20 MiB") {
		t.Fatalf("oversize preview err = %v", err)
	}

	// 文本截断：读取前 1 MiB，truncated=true。
	bigText := bytes.Repeat([]byte("a"), previewTextLimit+128)
	trunc := insertInboundBlob(t, env, chRow.PK, "peer000000000001", "", "long.txt", bigText, 9)
	truncContent, err := tr.PreviewContent(idOf(trunc))
	if err != nil {
		t.Fatalf("preview truncated: %v", err)
	}
	if !truncContent.Truncated || truncContent.Text == nil || len(*truncContent.Text) != previewTextLimit {
		t.Fatalf("truncated len=%d flag=%v err=%v", len(*truncContent.Text), truncContent.Truncated, err)
	}

	env.core.Lock()
	if _, err := tr.PreviewContent(idOf(txt)); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked preview err = %v", err)
	}
}

func TestOpenLocalDecryptsToTempAndInvokesHook(t *testing.T) {
	previewRoot := t.TempDir()
	var opened []string
	var hookErr error
	env := newTestEnvWith(t, func(o *Options) {
		o.PreviewCacheRoot = previewRoot
		o.OpenLocalFile = func(path string) error {
			opened = append(opened, path)
			return hookErr
		}
	})
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("打开信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, _ := env.core.st.GetChannel(ch.ID)
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })

	payload := bytes.Repeat([]byte("decrypt-me-"), 40)
	inbound := insertInboundBlob(t, env, chRow.PK, "peer000000000002", "", "报告.docx", payload, 10)
	inID := hex.EncodeToString(inbound.fileID[:])

	result, err := tr.OpenLocal(inID)
	if err != nil {
		t.Fatalf("open local: %v", err)
	}
	if !result.Opened || result.ExpiresAt == nil || result.TempPath == "" || result.TransferID != inID {
		t.Fatalf("open result = %+v", result)
	}
	if result.Encryption != (EncryptionState{Transport: "e2ee", AtRest: "encrypted", Preview: "plaintext-temp"}) {
		t.Fatalf("open encryption = %+v", result.Encryption)
	}
	if !strings.HasPrefix(result.TempPath, filepath.Join(previewRoot, defaultSpaceID)+string(filepath.Separator)) {
		t.Fatalf("temp path not under preview cache root: %s", result.TempPath)
	}
	if filepath.Ext(result.TempPath) != ".docx" {
		t.Fatalf("temp path extension = %q", filepath.Ext(result.TempPath))
	}
	if len(opened) != 1 || opened[0] != result.TempPath {
		t.Fatalf("hook opened = %v, want %s", opened, result.TempPath)
	}
	got, err := os.ReadFile(result.TempPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("temp plaintext mismatch: len=%d err=%v", len(got), err)
	}
	if result.ExpiresAt != nil && *result.ExpiresAt <= env.core.opts.Now().UnixMilli() {
		t.Fatalf("expiresAt not in future: %d", *result.ExpiresAt)
	}
	if keys := strings.Join(dtoKeys(t, result), ","); keys != "encryption,expiresAt,opened,tempPath,transferId" {
		t.Fatalf("OpenLocalResult keys = %s", keys)
	}

	// 出站：直接打开源文件，不复制到临时目录。
	outID, outSrc := insertOutboundRecord(t, env, chRow.PK, "source.txt", []byte("out"), 11)
	outResult, err := tr.OpenLocal(outID)
	if err != nil {
		t.Fatalf("open outbound: %v", err)
	}
	if outResult.TempPath != outSrc || outResult.ExpiresAt != nil || outResult.Encryption.Preview != "plaintext-source" {
		t.Fatalf("outbound open = %+v", outResult)
	}

	// 本地软件调用失败 → INTERNAL 且清理临时文件。
	hookErr = os.ErrPermission
	failRes, err := tr.OpenLocal(inID)
	if err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "无法调用本地软件打开文件") {
		t.Fatalf("hook failure err = %v res=%+v", err, failRes)
	}
	after, _ := os.ReadDir(filepath.Join(previewRoot, defaultSpaceID))
	for _, entry := range after {
		if entry.Name() == filepath.Base(result.TempPath) {
			// 第一次成功的临时文件仍在，允许；但失败的那次必须被清理。
		}
	}
	// 失败的调用不应新增文件（成功那次已经在缓存里）。
	if len(after) != 1 {
		t.Fatalf("preview cache should contain only the first successful temp: %v", after)
	}
	hookErr = nil

	// 锁定清空预览缓存。
	env.core.Lock()
	if _, err := os.Stat(result.TempPath); !os.IsNotExist(err) {
		t.Fatalf("temp file should be purged on lock: %v", err)
	}
	if _, err := tr.OpenLocal(inID); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked open err = %v", err)
	}
}

func TestOpenLocalWithoutHookAndUnfinished(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("无钩子信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, _ := env.core.st.GetChannel(ch.ID)
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	inbound := insertInboundBlob(t, env, chRow.PK, "peer000000000003", "", "a.bin", []byte("x"), 1)
	if _, err := tr.OpenLocal(hex.EncodeToString(inbound.fileID[:])); err == nil || !strings.Contains(err.Error(), "当前环境不支持调用本地软件打开") {
		t.Fatalf("nil hook err = %v", err)
	}
	unfinished := newTestFileID(t)
	if err := env.core.st.UpsertFile(store.FileRecord{
		FileID: unfinished, SenderID: "peer000000000003", ChannelPK: chRow.PK,
		BlobPath: filepath.Join(env.core.filesDir, "00", "x.bin.part"), Size: 1, Chunks: 1,
		State: store.FileStateReceiving, Dir: store.DirIn, Name: "a.bin", CreatedAt: 2,
	}); err != nil {
		t.Fatalf("upsert unfinished: %v", err)
	}
	if _, err := tr.OpenLocal(hex.EncodeToString(unfinished[:])); err == nil || !strings.Contains(err.Error(), "传输未完成") {
		t.Fatalf("unfinished open err = %v", err)
	}
}

func TestCleanupPreviewCacheManualTTLAndNextDay(t *testing.T) {
	previewRoot := t.TempDir()
	env := newTestEnvWith(t, func(o *Options) {
		o.PreviewCacheRoot = previewRoot
		o.OpenLocalFile = func(string) error { return nil }
	})
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("缓存信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, _ := env.core.st.GetChannel(ch.ID)
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	f1 := insertInboundBlob(t, env, chRow.PK, "peer000000000004", "", "one.txt", []byte("one"), 1)
	f2 := insertInboundBlob(t, env, chRow.PK, "peer000000000004", "", "two.txt", []byte("two"), 2)

	r1, err := tr.OpenLocal(hex.EncodeToString(f1.fileID[:]))
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	r2, err := tr.OpenLocal(hex.EncodeToString(f2.fileID[:]))
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}

	// 默认阈值（TTL=30 分钟）：刚生成的文件不清理。
	clean, err := tr.CleanupPreviewCache(nil)
	if err != nil {
		t.Fatalf("cleanup default: %v", err)
	}
	if clean.RemovedFiles != 0 || clean.RemainingFiles != 2 || clean.RemainingBytes == 0 || clean.TTLMs != int64(defaultPreviewCacheTTL/time.Millisecond) || clean.CleanedAt == 0 {
		t.Fatalf("default cleanup = %+v", clean)
	}
	if keys := strings.Join(dtoKeys(t, clean), ","); keys != "cleanedAt,freedBytes,remainingBytes,remainingFiles,removedFiles,ttlMs" {
		t.Fatalf("PreviewCacheCleanup keys = %s", keys)
	}

	// 将其中一个文件改旧超过 TTL，默认清理只删旧文件。
	old := env.core.opts.Now().Add(-2 * defaultPreviewCacheTTL)
	if err := os.Chtimes(r1.TempPath, old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	clean, err = tr.CleanupPreviewCache(nil)
	if err != nil || clean.RemovedFiles != 1 || clean.RemainingFiles != 1 {
		t.Fatalf("ttl cleanup = %+v err=%v", clean, err)
	}
	if _, err := os.Stat(r1.TempPath); !os.IsNotExist(err) {
		t.Fatalf("expired temp should be removed: %v", err)
	}
	if _, err := os.Stat(r2.TempPath); err != nil {
		t.Fatalf("fresh temp should remain: %v", err)
	}

	// 手动清理全部（olderThanMs=0）。
	zero := int64(0)
	clean, err = tr.CleanupPreviewCache(&zero)
	if err != nil || clean.RemovedFiles != 1 || clean.RemainingFiles != 0 || clean.RemainingBytes != 0 || clean.FreedBytes <= 0 {
		t.Fatalf("manual cleanup = %+v err=%v", clean, err)
	}
	if _, err := os.Stat(r2.TempPath); !os.IsNotExist(err) {
		t.Fatalf("manual cleanup should remove all: %v", err)
	}

	// 次日自动清理前一日缓存：昨日文件删除，今日文件保留。
	dir := filepath.Join(previewRoot, defaultSpaceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	yesterday := filepath.Join(dir, "old-files.yesterday")
	today := filepath.Join(dir, "today.keep")
	if err := os.WriteFile(yesterday, []byte("old"), 0o600); err != nil {
		t.Fatalf("write old: %v", err)
	}
	if err := os.WriteFile(today, []byte("new"), 0o600); err != nil {
		t.Fatalf("write new: %v", err)
	}
	now := env.core.opts.Now()
	yTime := startOfLocalDay(now).Add(-time.Minute)
	if err := os.Chtimes(yesterday, yTime, yTime); err != nil {
		t.Fatalf("chtimes yesterday: %v", err)
	}
	removed, freed := env.core.preview.purgePreviousDay(defaultSpaceID, now)
	if removed != 1 || freed != 3 {
		t.Fatalf("purge previous day removed=%d freed=%d", removed, freed)
	}
	if _, err := os.Stat(yesterday); !os.IsNotExist(err) {
		t.Fatalf("yesterday cache should be removed: %v", err)
	}
	if _, err := os.Stat(today); err != nil {
		t.Fatalf("today cache should remain: %v", err)
	}

	// 锁定会清空当前空间全部预览缓存。
	env.core.Lock()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("preview space dir should be purged on lock: %v", err)
	}
}
