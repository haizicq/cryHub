package service

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isDefaultNickname(s string) bool {
	prefix := "匿名用户"
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	rest := strings.TrimPrefix(s, prefix)
	if len(rest) != 4 {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func TestSetupDefaultsAndCreateWithOptionsDefaultLayout(t *testing.T) {
	env := newTestEnv(t)
	v := NewVault(env.core)
	def, err := v.SetupDefaults()
	if err != nil {
		t.Fatalf("setup defaults: %v", err)
	}
	if def.ChatDir != env.dir || def.FilesDir != filepath.Join(env.dir, "files") || !isDefaultNickname(def.Nickname) {
		t.Fatalf("defaults = %+v", def)
	}
	if keys := strings.Join(dtoKeys(t, def), ","); keys != "chatDir,filesDir,nickname" {
		t.Fatalf("VaultSetupDefaults keys = %s", keys)
	}
	if _, err := v.StorageSettings(); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("storage settings before create err = %v", err)
	}

	state, err := v.CreateWithOptions(strongPassword, "提示词", VaultCreateOptions{})
	if err != nil {
		t.Fatalf("create with defaults: %v", err)
	}
	if state.State != StateUnlocked || state.SpaceID != defaultSpaceID {
		t.Fatalf("state = %+v", state)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "vault.head")); err != nil {
		t.Fatalf("vault.head missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "store.db")); err != nil {
		t.Fatalf("store.db missing: %v", err)
	}
	settings, err := v.StorageSettings()
	if err != nil {
		t.Fatalf("storage settings: %v", err)
	}
	if settings.ChatDir != env.dir || settings.FilesDir != filepath.Join(env.dir, "files") ||
		settings.DefaultChatDir != env.dir || settings.DefaultFilesDir != filepath.Join(env.dir, "files") ||
		settings.SpaceID != defaultSpaceID || settings.SpaceName != defaultSpaceName || settings.Retained == nil || len(settings.Retained) != 0 {
		t.Fatalf("storage settings = %+v", settings)
	}
	if keys := strings.Join(dtoKeys(t, settings), ","); keys != "chatDir,defaultChatDir,defaultFilesDir,filesDir,retained,spaceId,spaceName" {
		t.Fatalf("StorageSettings keys = %s", keys)
	}
	profile, err := NewSystem(env.core).Profile()
	if err != nil || profile.Nickname != "" {
		t.Fatalf("profile = %+v err=%v", profile, err)
	}
}

func TestCreateWithOptionsCustomDirsNicknameAndRestart(t *testing.T) {
	env := newTestEnv(t)
	v := NewVault(env.core)
	root := t.TempDir()
	customChat := filepath.Join(root, "chat-data")
	customFiles := filepath.Join(root, "files-data")

	state, err := v.CreateWithOptions(strongPassword, "自定义提示", VaultCreateOptions{
		Nickname: "  小明  ",
		ChatDir:  customChat,
		FilesDir: customFiles,
	})
	if err != nil {
		t.Fatalf("create with options: %v", err)
	}
	if state.State != StateUnlocked || state.PasswordHint != "自定义提示" {
		t.Fatalf("state = %+v", state)
	}
	if _, err := os.Stat(filepath.Join(customChat, "vault.head")); err != nil {
		t.Fatalf("custom vault.head missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(customChat, "store.db")); err != nil {
		t.Fatalf("custom store.db missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.dir, "vault.head")); !os.IsNotExist(err) {
		t.Fatalf("default vault dir should stay untouched: %v", err)
	}
	if !dirExists(customFiles) {
		t.Fatalf("custom files dir not created")
	}
	rawSettings, err := os.ReadFile(filepath.Join(customChat, "settings.json"))
	if err != nil || !strings.Contains(string(rawSettings), `"nickname":"小明"`) {
		t.Fatalf("settings.json = %s err=%v", rawSettings, err)
	}
	profile, err := NewSystem(env.core).Profile()
	if err != nil || profile.Nickname != "小明" {
		t.Fatalf("profile = %+v err=%v", profile, err)
	}

	settings, err := v.StorageSettings()
	if err != nil {
		t.Fatalf("storage settings: %v", err)
	}
	if settings.ChatDir != customChat || settings.FilesDir != customFiles ||
		settings.DefaultChatDir != env.dir || settings.DefaultFilesDir != filepath.Join(env.dir, "files") {
		t.Fatalf("storage settings = %+v", settings)
	}
	def, err := v.SetupDefaults()
	if err != nil || def.ChatDir != customChat || def.FilesDir != customFiles || !isDefaultNickname(def.Nickname) {
		t.Fatalf("defaults after custom create = %+v err=%v", def, err)
	}
	// storage.json 映射。
	sf := env.core.readStorageFile()
	entry, ok := sf.Spaces[defaultSpaceID]
	if !ok || entry.ChatDir != customChat || entry.FilesDir != customFiles {
		t.Fatalf("storage.json entry = %+v ok=%v", entry, ok)
	}
	if b, err := os.ReadFile(env.core.storageConfigPath()); err != nil || !strings.Contains(string(b), `"chatDir"`) {
		t.Fatalf("storage.json content = %s err=%v", b, err)
	}

	// 重启后按 storage.json 解析自定义目录，仍可解锁。
	env.core.Lock()
	env.core.Close()
	core2 := New(Options{Dir: env.dir, DisableAutoDial: true})
	if err := core2.Init(); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	defer core2.Close()
	if got := core2.State(); got.State != StateLocked || got.SpaceID != defaultSpaceID || got.PasswordHint != "自定义提示" {
		t.Fatalf("restored state = %+v", got)
	}
	if _, err := core2.Unlock(strongPassword); err != nil {
		t.Fatalf("unlock restored vault: %v", err)
	}
	settings2, err := NewVault(core2).StorageSettings()
	if err != nil || settings2.ChatDir != customChat || settings2.FilesDir != customFiles {
		t.Fatalf("restored storage settings = %+v err=%v", settings2, err)
	}
	profile2, err := NewSystem(core2).Profile()
	if err != nil || profile2.Nickname != "小明" {
		t.Fatalf("restored profile = %+v err=%v", profile2, err)
	}
}

func TestCreateWithOptionsValidation(t *testing.T) {
	env := newTestEnv(t)
	v := NewVault(env.core)
	root := t.TempDir()

	if _, err := v.CreateWithOptions(strongPassword, "提示", VaultCreateOptions{ChatDir: "relative/dir"}); err == nil || !strings.Contains(err.Error(), "目录必须为绝对路径") {
		t.Fatalf("relative dir err = %v", err)
	}
	filePath := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := v.CreateWithOptions(strongPassword, "提示", VaultCreateOptions{ChatDir: filePath}); err == nil || !strings.Contains(err.Error(), "所选路径不是目录") {
		t.Fatalf("file dir err = %v", err)
	}
	same := filepath.Join(root, "same")
	if _, err := v.CreateWithOptions(strongPassword, "提示", VaultCreateOptions{ChatDir: same, FilesDir: same}); err == nil || !strings.Contains(err.Error(), "文件目录不能与聊天目录相同") {
		t.Fatalf("same dir err = %v", err)
	}
	if _, err := v.CreateWithOptions(strongPassword, "提示", VaultCreateOptions{Nickname: strings.Repeat("名", 33)}); err == nil || !strings.Contains(err.Error(), "昵称最多 32 个字符") {
		t.Fatalf("nickname err = %v", err)
	}
	occupied := filepath.Join(root, "occupied")
	if err := os.MkdirAll(occupied, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "vault.head"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if _, err := v.CreateWithOptions(strongPassword, "提示", VaultCreateOptions{ChatDir: occupied}); err == nil || !strings.Contains(err.Error(), "目标聊天目录已存在数据") {
		t.Fatalf("occupied dir err = %v", err)
	}
	if got := env.core.State().State; got != StateUninitialized {
		t.Fatalf("failed creates changed state: %q", got)
	}
	if _, err := v.CreateWithOptions(strongPassword, " ", VaultCreateOptions{}); err == nil || !strings.Contains(err.Error(), "密码提示词") {
		t.Fatalf("empty hint err = %v", err)
	}
	// 失败的校验不应留下可误用的 storage.json 映射。
	if _, ok := env.core.readStorageFile().Spaces[defaultSpaceID]; ok {
		t.Fatalf("failed create must not write storage mapping")
	}
}

func TestMigrateStorageCopiesChatAndFilesAndRetainsOldDirs(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	v := NewVault(env.core)
	ch, err := NewChannels(env.core).Create("迁移信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, _ := env.core.st.GetChannel(ch.ID)
	payload := []byte("migrate-me-payload")
	inbound := insertInboundBlob(t, env, chRow.PK, "peer000000000005", "", "data.txt", payload, 100)
	outID, outSrc := insertOutboundRecord(t, env, chRow.PK, "source.txt", []byte("source"), 101)

	oldChat := env.dir
	oldFiles := filepath.Join(env.dir, "files")
	oldBlobPath := inbound.rec.BlobPath
	root := t.TempDir()
	newChat := filepath.Join(root, "moved-chat")
	newFiles := filepath.Join(newChat, "files")
	req := StorageMigrationRequest{ChatDir: &newChat}

	res, err := v.MigrateStorage(req)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !res.ChatMigrated || !res.FilesMigrated || res.ChatDir != newChat || res.FilesDir != newFiles {
		t.Fatalf("migration result = %+v", res)
	}
	if res.MigratedBlobs != 1 || res.MigratedBytes == 0 || res.Retained == nil || res.Warnings == nil {
		t.Fatalf("migration counts = %+v", res)
	}
	if len(res.Retained) != 2 {
		t.Fatalf("retained = %+v", res.Retained)
	}
	seenKind := map[string]string{}
	for _, r := range res.Retained {
		seenKind[r.Kind] = r.Path
		if r.Reason != "migration" || r.MigratedAt <= 0 {
			t.Fatalf("retained entry = %+v", r)
		}
	}
	if seenKind["chat"] != oldChat || seenKind["files"] != oldFiles {
		t.Fatalf("retained paths = %+v", seenKind)
	}

	// 旧目录原样保留（不删除/不改名）。
	if _, err := os.Stat(filepath.Join(oldChat, "store.db")); err != nil {
		t.Fatalf("old store.db removed: %v", err)
	}
	if _, err := os.Stat(oldBlobPath); err != nil {
		t.Fatalf("old blob removed: %v", err)
	}
	// 新聊天目录含 vault 元数据与快照。
	for _, name := range []string{"vault.head", "space.json", "settings.json", "store.db"} {
		if _, err := os.Stat(filepath.Join(newChat, name)); err != nil {
			t.Fatalf("new chat missing %s: %v", name, err)
		}
	}
	// 新附件目录含复制后的 blob，DB 指向新路径，出站记录不改。
	env.core.mu.Lock()
	st := env.core.st
	filesDir := env.core.filesDir
	env.core.mu.Unlock()
	if filesDir != newFiles {
		t.Fatalf("core filesDir = %q, want %q", filesDir, newFiles)
	}
	rec, err := st.GetFile("peer000000000005", inbound.fileID[:])
	if err != nil {
		t.Fatalf("get migrated record: %v", err)
	}
	if !strings.HasPrefix(rec.BlobPath, newFiles+string(filepath.Separator)) {
		t.Fatalf("migrated blob path = %q", rec.BlobPath)
	}
	if _, err := os.Stat(rec.BlobPath); err != nil {
		t.Fatalf("migrated blob missing: %v", err)
	}
	outRecID, _ := hex.DecodeString(outID)
	outRec, err := st.GetFile(env.core.selfID, outRecID)
	if err != nil || outRec.BlobPath != outSrc {
		t.Fatalf("outbound record changed: %+v err=%v", outRec, err)
	}

	// 迁移后功能不中断：可预览、可读取设置、事件已发。
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	content, err := tr.PreviewContent(hex.EncodeToString(inbound.fileID[:]))
	if err != nil || content.Text == nil || *content.Text != string(payload) {
		t.Fatalf("preview after migrate = %+v err=%v", content, err)
	}
	if !env.hasEvent(EventStorageChanged) {
		t.Fatal("storage:changed event not emitted")
	}
	settings, err := v.StorageSettings()
	if err != nil || settings.ChatDir != newChat || settings.FilesDir != newFiles || len(settings.Retained) != 2 {
		t.Fatalf("settings after migrate = %+v err=%v", settings, err)
	}
	if keys := strings.Join(dtoKeys(t, res), ","); keys != "chatDir,chatMigrated,filesDir,filesMigrated,migratedBlobs,migratedBytes,retained,warnings" {
		t.Fatalf("StorageMigrationResult keys = %s", keys)
	}
	// storage.json 保留记录（旧目录）。
	raw, err := os.ReadFile(env.core.storageConfigPath())
	if err != nil {
		t.Fatalf("read storage.json: %v", err)
	}
	var sf storageConfigFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatalf("unmarshal storage.json: %v", err)
	}
	if len(sf.RetainedDirs) != 2 || sf.RetainedDirs[0].SpaceID != defaultSpaceID {
		t.Fatalf("storage.json retained = %+v", sf.RetainedDirs)
	}
	entry := sf.Spaces[defaultSpaceID]
	if entry.ChatDir != newChat || entry.FilesDir != "" {
		t.Fatalf("storage.json entry = %+v", entry)
	}

	// 重启后按新目录解析并可解锁/预览。
	env.core.Lock()
	env.core.Close()
	core2 := New(Options{Dir: env.dir, DisableAutoDial: true})
	if err := core2.Init(); err != nil {
		t.Fatalf("re-init: %v", err)
	}
	defer core2.Close()
	if got := core2.State(); got.State != StateLocked {
		t.Fatalf("restored state = %+v", got)
	}
	if _, err := core2.Unlock(strongPassword); err != nil {
		t.Fatalf("unlock after migrate: %v", err)
	}
	tr2 := NewTransfersWithWrapper(core2, func(err error) error { return WrapError(err) })
	content2, err := tr2.PreviewContent(hex.EncodeToString(inbound.fileID[:]))
	if err != nil || content2.Text == nil || *content2.Text != string(payload) {
		t.Fatalf("preview after restart = %+v err=%v", content2, err)
	}
	settings2, err := NewVault(core2).StorageSettings()
	if err != nil || settings2.ChatDir != newChat || settings2.FilesDir != newFiles {
		t.Fatalf("settings after restart = %+v err=%v", settings2, err)
	}
}

func TestMigrateStorageFilesOnlyAndValidation(t *testing.T) {
	env := newTestEnv(t)
	env.createVault(t)
	v := NewVault(env.core)
	ch, err := NewChannels(env.core).Create("仅文件迁移")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	chRow, _ := env.core.st.GetChannel(ch.ID)
	inbound := insertInboundBlob(t, env, chRow.PK, "peer000000000006", "", "file.txt", []byte("files-only"), 10)
	oldBlob := inbound.rec.BlobPath
	oldChat := env.dir

	// 校验：不存在的传输/目标错误。
	newFiles := filepath.Join(t.TempDir(), "new-files")
	res, err := v.MigrateStorage(StorageMigrationRequest{FilesDir: &newFiles})
	if err != nil {
		t.Fatalf("files-only migrate: %v", err)
	}
	if res.ChatMigrated || !res.FilesMigrated || res.ChatDir != oldChat || res.FilesDir != newFiles || res.MigratedBlobs != 1 {
		t.Fatalf("files-only result = %+v", res)
	}
	if len(res.Retained) != 1 || res.Retained[0].Kind != "files" || res.Retained[0].Path != filepath.Join(oldChat, "files") {
		t.Fatalf("files-only retained = %+v", res.Retained)
	}
	if _, err := os.Stat(oldBlob); err != nil {
		t.Fatalf("old blob removed: %v", err)
	}
	rec, err := env.core.st.GetFile("peer000000000006", inbound.fileID[:])
	if err != nil || !strings.HasPrefix(rec.BlobPath, newFiles+string(filepath.Separator)) {
		t.Fatalf("rewritten record = %+v err=%v", rec, err)
	}
	if _, err := os.Stat(rec.BlobPath); err != nil {
		t.Fatalf("copied blob missing: %v", err)
	}
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	content, err := tr.PreviewContent(hex.EncodeToString(inbound.fileID[:]))
	if err != nil || content.Text == nil || *content.Text != "files-only" {
		t.Fatalf("preview after files-only migrate = %+v err=%v", content, err)
	}

	// 非空目标附件目录被拒绝。
	nonEmpty := filepath.Join(t.TempDir(), "non-empty")
	if err := os.MkdirAll(nonEmpty, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "x"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := v.MigrateStorage(StorageMigrationRequest{FilesDir: &nonEmpty}); err == nil || !strings.Contains(err.Error(), "目标附件目录必须为空") {
		t.Fatalf("non-empty files dir err = %v", err)
	}
	// 目标聊天目录已有数据。
	dirtyChat := filepath.Join(t.TempDir(), "dirty-chat")
	if err := os.MkdirAll(dirtyChat, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirtyChat, "store.db"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := v.MigrateStorage(StorageMigrationRequest{ChatDir: &dirtyChat}); err == nil || !strings.Contains(err.Error(), "目标聊天目录已存在数据") {
		t.Fatalf("dirty chat dir err = %v", err)
	}
	// 源与目标相互包含被拒绝。
	nested := filepath.Join(env.dir, "nested-chat")
	if _, err := v.MigrateStorage(StorageMigrationRequest{ChatDir: &nested}); err == nil || !strings.Contains(err.Error(), "不能相互包含") {
		t.Fatalf("nested dir err = %v", err)
	}
	// 文件目录与聊天目录相同被拒绝。
	if _, err := v.MigrateStorage(StorageMigrationRequest{FilesDir: &oldChat}); err == nil || !strings.Contains(err.Error(), "文件目录不能与聊天目录相同") {
		t.Fatalf("same dir err = %v", err)
	}
	// 锁定状态拒绝迁移。
	env.core.Lock()
	if _, err := v.MigrateStorage(StorageMigrationRequest{ChatDir: &nested}); err == nil || !strings.Contains(err.Error(), "保险库已锁定") {
		t.Fatalf("locked migrate err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(nested)); !os.IsNotExist(err) {
		t.Fatalf("failed migration must not create target dir: %v", err)
	}
}

func TestMigrateStorageBlockedByActiveTransfer(t *testing.T) {
	dialer := &fileDialer{}
	env := newTestEnvWith(t, func(o *Options) { o.Dialer = dialer })
	env.createVault(t)
	ch, err := NewChannels(env.core).Create("传输中信道")
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	markTestPeerOnline(env, ch.ID)
	src := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(src, []byte("hello transfer"), 0o600); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	tr := NewTransfersWithWrapper(env.core, func(err error) error { return WrapError(err) })
	created, err := tr.Send(ch.ID, []string{src})
	if err != nil || len(created) != 1 {
		t.Fatalf("send = %+v err=%v", created, err)
	}
	v := NewVault(env.core)
	newChat := filepath.Join(t.TempDir(), "blocked-chat")
	if _, err := v.MigrateStorage(StorageMigrationRequest{ChatDir: &newChat}); err == nil || !strings.Contains(err.Error(), "请等待传输完成或取消后再迁移") {
		t.Fatalf("active transfer migrate err = %v", err)
	}
	if err := tr.Cancel(created[0].ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	res, err := v.MigrateStorage(StorageMigrationRequest{ChatDir: &newChat})
	if err != nil || !res.ChatMigrated {
		t.Fatalf("migrate after cancel = %+v err=%v", res, err)
	}
}

func TestSystemPickDirectory(t *testing.T) {
	bare := newTestEnv(t)
	if _, err := NewSystem(bare.core).PickDirectory(""); err == nil || AsAppError(err).Code != CodeInternal || !strings.Contains(err.Error(), "当前环境不支持目录选择对话框") {
		t.Fatalf("nil PickDirectory err = %v", err)
	}
	root := t.TempDir()
	validDir := filepath.Join(root, "picked")
	if err := os.MkdirAll(validDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	var chosen string
	var ok bool
	var initial string
	env := newTestEnvWith(t, func(o *Options) {
		o.PickDirectory = func(dir string) (string, bool) {
			initial = dir
			return chosen, ok
		}
	})
	sys := NewSystem(env.core)
	ok = false
	if got, err := sys.PickDirectory("  /start  "); err != nil || got != nil || initial != "/start" {
		t.Fatalf("cancel = %v err=%v initial=%q", got, err, initial)
	}
	ok = true
	chosen = "  " + validDir + "  "
	got, err := sys.PickDirectory("")
	if err != nil || got == nil || *got != validDir {
		t.Fatalf("pick = %v err=%v", got, err)
	}
	chosen = filePath
	if _, err := sys.PickDirectory(""); err == nil || !strings.Contains(err.Error(), "无法读取所选目录") {
		t.Fatalf("file pick err = %v", err)
	}
	chosen = filepath.Join(root, "missing")
	if _, err := sys.PickDirectory(""); err == nil || !strings.Contains(err.Error(), "无法读取所选目录") {
		t.Fatalf("missing pick err = %v", err)
	}
}
