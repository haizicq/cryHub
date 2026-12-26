package service

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	randv2 "math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
)

// 聊天/文件目录配置与迁移（docs/09 增补）：
//   - storage.json 固定位置记录各数据空间的自定义 chatDir / filesDir 与已保留旧目录；
//     缺失时回退旧默认（默认空间=opts.Dir，附加空间=spacesRoot/<id>，filesDir=<chatDir>/files）。
//   - 迁移一律复制（旧目录原样保留、不删除/不改名）；聊天库用 VACUUM INTO 生成一致快照。
const (
	storageVersion        = 1
	storageRetainedReason = "migration"
)

// RetainedStorageDir 是被保留的旧目录记录（迁移后不删除）。
type RetainedStorageDir struct {
	Kind       string `json:"kind"`       // chat | files
	Path       string `json:"path"`       // 旧目录绝对路径
	MigratedAt int64  `json:"migratedAt"` // Unix 毫秒
	Reason     string `json:"reason"`     // migration
}

// VaultSetupDefaults 是首次设密时展示的默认目录（可修改）。
type VaultSetupDefaults struct {
	ChatDir  string `json:"chatDir"`
	FilesDir string `json:"filesDir"`
	Nickname string `json:"nickname"`
}

// VaultCreateOptions 是首次设密的附加配置（昵称与自定义目录；空=默认）。
type VaultCreateOptions struct {
	Nickname string `json:"nickname"`
	ChatDir  string `json:"chatDir"`
	FilesDir string `json:"filesDir"`
}

// StorageSettings 是当前空间的目录设置与保留目录。
type StorageSettings struct {
	SpaceID         string               `json:"spaceId"`
	SpaceName       string               `json:"spaceName"`
	ChatDir         string               `json:"chatDir"`
	FilesDir        string               `json:"filesDir"`
	DefaultChatDir  string               `json:"defaultChatDir"`
	DefaultFilesDir string               `json:"defaultFilesDir"`
	Retained        []RetainedStorageDir `json:"retained"`
}

// StorageMigrationRequest 是迁移请求；nil/空串表示不迁移该项。
type StorageMigrationRequest struct {
	ChatDir  *string `json:"chatDir,omitempty"`
	FilesDir *string `json:"filesDir,omitempty"`
}

// StorageMigrationResult 是迁移结果（旧目录保留）。
type StorageMigrationResult struct {
	ChatDir       string               `json:"chatDir"`
	FilesDir      string               `json:"filesDir"`
	ChatMigrated  bool                 `json:"chatMigrated"`
	FilesMigrated bool                 `json:"filesMigrated"`
	MigratedBlobs int                  `json:"migratedBlobs"`
	MigratedBytes int64                `json:"migratedBytes"`
	Retained      []RetainedStorageDir `json:"retained"`
	Warnings      []string             `json:"warnings"`
}

type storageEntry struct {
	ChatDir  string `json:"chatDir,omitempty"`
	FilesDir string `json:"filesDir,omitempty"`
}

type retainedStorageEntry struct {
	SpaceID    string `json:"spaceId"`
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	MigratedAt int64  `json:"migratedAt"`
	Reason     string `json:"reason"`
}

type storageConfigFile struct {
	Version      int                     `json:"version"`
	Spaces       map[string]storageEntry `json:"spaces"`
	RetainedDirs []retainedStorageEntry  `json:"retainedDirs"`
}

func (c *Core) currentSpaceID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.spaceID
}

func (c *Core) storageConfigPath() string {
	if strings.TrimSpace(c.opts.ConfigPath) != "" {
		return c.opts.ConfigPath
	}
	return filepath.Join(filepath.Dir(c.opts.Dir), "storage.json")
}

func (c *Core) readStorageFile() storageConfigFile {
	empty := storageConfigFile{Version: storageVersion, Spaces: map[string]storageEntry{}, RetainedDirs: []retainedStorageEntry{}}
	path := c.storageConfigPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var sf storageConfigFile
	if err := json.Unmarshal(b, &sf); err != nil {
		return empty
	}
	if sf.Version == 0 {
		sf.Version = storageVersion
	}
	if sf.Spaces == nil {
		sf.Spaces = map[string]storageEntry{}
	}
	if sf.RetainedDirs == nil {
		sf.RetainedDirs = []retainedStorageEntry{}
	}
	return sf
}

// writeStorageFile 原子写 storage.json（tmp + fsync + rename，0o600）。
func (c *Core) writeStorageFile(sf storageConfigFile) error {
	if sf.Version == 0 {
		sf.Version = storageVersion
	}
	if sf.Spaces == nil {
		sf.Spaces = map[string]storageEntry{}
	}
	if sf.RetainedDirs == nil {
		sf.RetainedDirs = []retainedStorageEntry{}
	}
	b, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	path := c.storageConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Core) legacySpaceDir(id string) string {
	if id == defaultSpaceID {
		return c.opts.Dir
	}
	return filepath.Join(c.spacesRoot, id)
}

func dirExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func hasVaultHead(dir string) bool {
	if !dirExists(dir) {
		return false
	}
	return fileExists(filepath.Join(dir, vault.FileName))
}

// resolveSpaceLocations 解析指定空间的有效 chatDir 与 filesDir：
//   - storage.json 有映射且映射目录存在 vault.head → 使用映射；
//   - 映射目录无 vault.head 但旧默认目录有 → 回退旧默认（避免数据消失）；
//   - 都没有时优先已存在的旧默认目录，否则使用映射（若存在）。
func (c *Core) resolveSpaceLocations(id string, sf *storageConfigFile) (chatDir, filesDir string) {
	legacyChat := c.legacySpaceDir(id)
	entry, hasEntry := sf.Spaces[id]
	mappedChat := ""
	if hasEntry && strings.TrimSpace(entry.ChatDir) != "" {
		mappedChat = filepath.Clean(entry.ChatDir)
	}
	chat := legacyChat
	switch {
	case mappedChat != "" && hasVaultHead(mappedChat):
		chat = mappedChat
	case hasVaultHead(legacyChat):
		chat = legacyChat
	case mappedChat != "" && !dirExists(legacyChat):
		chat = mappedChat
	}
	files := filepath.Join(chat, "files")
	if hasEntry && strings.TrimSpace(entry.FilesDir) != "" {
		files = filepath.Clean(entry.FilesDir)
	}
	return chat, files
}

// storageEntryFor 计算需写入 storage.json 的映射（默认布局写空，删除条目）。
func storageEntryFor(legacyChat, chatDir, filesDir string) (storageEntry, bool) {
	entry := storageEntry{}
	if filepath.Clean(chatDir) != filepath.Clean(legacyChat) {
		entry.ChatDir = chatDir
	}
	if filepath.Clean(filesDir) != filepath.Clean(filepath.Join(chatDir, "files")) {
		entry.FilesDir = filesDir
	}
	if entry.ChatDir == "" && entry.FilesDir == "" {
		return entry, false
	}
	return entry, true
}

func validateStorageDir(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if !filepath.IsAbs(p) {
		return "", NewAppError(CodeInternal, "目录必须为绝对路径")
	}
	clean := filepath.Clean(p)
	vol := filepath.VolumeName(clean)
	root := string(filepath.Separator)
	if vol != "" {
		root = vol + string(filepath.Separator)
	}
	if clean == root || clean == "." || clean == string(filepath.Separator) {
		return "", NewAppError(CodeInternal, "不能选择磁盘根目录")
	}
	if fi, err := os.Stat(clean); err == nil && !fi.IsDir() {
		return "", NewAppError(CodeInternal, "所选路径不是目录")
	}
	return clean, nil
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func dirsNested(a, b string) bool {
	return pathWithin(a, b) || pathWithin(b, a)
}

// defaultSetupNickname 生成首次设置界面的默认昵称：匿名用户 + 4 位随机数字（可手动修改）。
func defaultSetupNickname() string {
	return fmt.Sprintf("匿名用户%04d", randv2.IntN(10000))
}

// SetupDefaults 返回当前空间解析后的默认聊天/文件目录与默认昵称（无需解锁）。
func (c *Core) SetupDefaults() (VaultSetupDefaults, error) {
	c.Touch()
	c.mu.Lock()
	defer c.mu.Unlock()
	sf := c.readStorageFile()
	chat, files := c.resolveSpaceLocations(c.spaceID, &sf)
	return VaultSetupDefaults{ChatDir: chat, FilesDir: files, Nickname: defaultSetupNickname()}, nil
}

func (c *Core) retainedForSpaceLocked(spaceID string, sf *storageConfigFile) []RetainedStorageDir {
	out := make([]RetainedStorageDir, 0)
	for _, r := range sf.RetainedDirs {
		if r.SpaceID != spaceID {
			continue
		}
		out = append(out, RetainedStorageDir{Kind: r.Kind, Path: r.Path, MigratedAt: r.MigratedAt, Reason: r.Reason})
	}
	return out
}

func (c *Core) storageSettingsLocked() StorageSettings {
	sf := c.readStorageFile()
	spaceID := c.spaceID
	defaultChat := c.legacySpaceDir(spaceID)
	return StorageSettings{
		SpaceID:         spaceID,
		SpaceName:       c.spaceName,
		ChatDir:         c.spaceDir,
		FilesDir:        c.filesDir,
		DefaultChatDir:  defaultChat,
		DefaultFilesDir: filepath.Join(defaultChat, "files"),
		Retained:        c.retainedForSpaceLocked(spaceID, &sf),
	}
}

// StorageSettings 返回当前空间的目录设置与保留旧目录（需解锁）。
func (c *Core) StorageSettings() (StorageSettings, error) {
	c.Touch()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateUnlocked || c.st == nil {
		return StorageSettings{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	return c.storageSettingsLocked(), nil
}

func (c *Core) ensureWritableLocked() error {
	if c.migrating {
		return NewAppError(CodeInternal, "正在迁移数据，请稍候")
	}
	return nil
}

// CreateWithOptions 首次建库并应用昵称/聊天目录/文件目录配置。
// 目录为空走默认；失败清理本次新建内容并保持 uninitialized。
func (c *Core) CreateWithOptions(password, hint string, options VaultCreateOptions) (VaultState, error) {
	if err := CheckPassword(password); err != nil {
		return VaultState{}, err
	}
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return VaultState{}, NewAppError(CodeInternal, "请填写密码提示词（必填，遗忘密码时用于回忆）")
	}
	if utf8.RuneCountInString(hint) > maxPasswordHintRunes {
		return VaultState{}, NewAppError(CodeInternal, "密码提示词过长（最多 120 个字符）")
	}
	nickname := strings.TrimSpace(options.Nickname)
	if err := validateNickname(nickname); err != nil {
		return VaultState{}, err
	}
	reqChat, err := validateStorageDir(options.ChatDir)
	if err != nil {
		return VaultState{}, err
	}
	reqFiles, err := validateStorageDir(options.FilesDir)
	if err != nil {
		return VaultState{}, err
	}

	c.mu.Lock()
	if c.state == StateUnlocked {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "保险库已解锁")
	}
	if c.state != StateUninitialized {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "保险库已存在，请解锁")
	}
	if err := c.ensureWritableLocked(); err != nil {
		c.mu.Unlock()
		return VaultState{}, err
	}
	sf := c.readStorageFile()
	baseChat, baseFiles := c.resolveSpaceLocations(c.spaceID, &sf)
	if baseChat == "" {
		baseChat = c.legacySpaceDir(c.spaceID)
	}
	if baseFiles == "" {
		baseFiles = filepath.Join(baseChat, "files")
	}
	targetChat := baseChat
	if reqChat != "" {
		targetChat = reqChat
	}
	targetFiles := baseFiles
	if reqFiles != "" {
		targetFiles = reqFiles
	} else if reqChat != "" {
		targetFiles = filepath.Join(targetChat, "files")
	}
	if filepath.Clean(targetChat) == filepath.Clean(targetFiles) {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "文件目录不能与聊天目录相同")
	}
	if fileExists(filepath.Join(targetChat, vault.FileName)) || fileExists(filepath.Join(targetChat, "store.db")) {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "目标聊天目录已存在数据")
	}
	chatExisted := dirExists(targetChat)
	filesExisted := dirExists(targetFiles)
	if err := os.MkdirAll(targetChat, 0o700); err != nil {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "无法创建数据目录")
	}
	if err := os.MkdirAll(targetFiles, 0o700); err != nil {
		if !chatExisted {
			_ = os.RemoveAll(targetChat)
		}
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "无法创建数据目录")
	}

	var createdSt *store.Store
	var createdVault *vault.Vault
	cleanup := func() {
		if createdSt != nil {
			_ = createdSt.Close()
			createdSt = nil
		}
		if createdVault != nil {
			createdVault.Lock()
			createdVault = nil
		}
		if !chatExisted {
			_ = os.RemoveAll(targetChat)
		} else {
			for _, name := range []string{vault.FileName, "store.db", "store.db-wal", "store.db-shm", "space.json", "settings.json"} {
				_ = os.Remove(filepath.Join(targetChat, name))
			}
		}
		if !filesExisted {
			_ = os.RemoveAll(targetFiles)
		}
	}

	meta := spaceMeta{ID: c.spaceID, Name: c.spaceName, PasswordHint: hint, CreatedAt: c.opts.Now().Unix()}
	if strings.TrimSpace(meta.Name) == "" {
		meta.Name = defaultSpaceName
	}
	if err := writeSpaceMeta(targetChat, meta); err != nil {
		cleanup()
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "保存密码提示词失败")
	}
	v, err := vault.Create(targetChat, password)
	if err != nil {
		cleanup()
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "创建保险库失败")
	}
	createdVault = v
	st, err := store.Open(filepath.Join(targetChat, "store.db"), v.StoreKey)
	if err != nil {
		cleanup()
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "打开本地库失败")
	}
	createdSt = st

	oldSpaceDir, oldFilesDir, oldSettingsPath := c.spaceDir, c.filesDir, c.settingsPath
	c.spaceDir = targetChat
	c.filesDir = targetFiles
	c.settingsPath = filepath.Join(targetChat, "settings.json")
	if nickname != "" {
		if err := c.writeSettings(func(s *settingsFile) { s.Nickname = nickname }); err != nil {
			c.spaceDir, c.filesDir, c.settingsPath = oldSpaceDir, oldFilesDir, oldSettingsPath
			cleanup()
			c.mu.Unlock()
			return VaultState{}, NewAppError(CodeInternal, "保存设置失败")
		}
	}
	legacyChat := c.legacySpaceDir(c.spaceID)
	entry, custom := storageEntryFor(legacyChat, targetChat, targetFiles)
	if custom {
		sf2 := c.readStorageFile()
		sf2.Spaces[c.spaceID] = entry
		if err := c.writeStorageFile(sf2); err != nil {
			c.spaceDir, c.filesDir, c.settingsPath = oldSpaceDir, oldFilesDir, oldSettingsPath
			cleanup()
			c.mu.Unlock()
			return VaultState{}, NewAppError(CodeInternal, "保存目录配置失败")
		}
	}

	c.vault = v
	c.st = st
	c.state = StateUnlocked
	c.lastErr = nil
	c.spaceHint = hint
	c.selfID = hex.EncodeToString(crypto.MemberID(v.Identity.Ed25519Pub))
	c.nickname = nickname
	createdSt = nil
	createdVault = nil
	state := c.vaultStateLocked()
	settings := c.storageSettingsLocked()
	c.mu.Unlock()

	c.cleanupPreviewOnOpen()
	c.startWorkers()
	c.ensureChannelNetworks()
	_ = custom
	c.bus.Emit(EventStorageChanged, settings)
	c.emitVaultState(state)
	return state, nil
}

// ---------- 迁移 ----------

type migrationQuiesce struct {
	ob       *outboxWorker
	sessions map[string]Session
	cancels  map[string]chan struct{}
}

func (c *Core) quiesceForMigrationLocked() *migrationQuiesce {
	q := &migrationQuiesce{ob: c.outbox, sessions: c.sessions, cancels: c.rosterCancels}
	c.outbox = nil
	c.sessions = map[string]Session{}
	c.rosterCancels = map[string]chan struct{}{}
	c.joined = map[string]bool{}
	c.rosterSynced = map[string]bool{}
	c.presence = map[string]map[string]string{}
	return q
}

func (c *Core) finishQuiesce(q *migrationQuiesce) {
	c.locker.stop()
	if q == nil {
		return
	}
	if q.ob != nil {
		q.ob.stop()
	}
	for _, cancel := range q.cancels {
		if cancel != nil {
			close(cancel)
		}
	}
	for _, s := range q.sessions {
		if s != nil {
			_ = s.Close()
		}
	}
	c.closeAllTransfers()
}

// ensureNoActiveTransfers 检查所有已创建传输管理器中是否存在未完成传输。
func (c *Core) ensureNoActiveTransfers() error {
	c.transferMu.Lock()
	managers := make([]*transfer.Manager, 0, len(c.transfers))
	for _, entry := range c.transfers {
		if entry != nil && entry.mgr != nil {
			managers = append(managers, entry.mgr)
		}
	}
	c.transferMu.Unlock()
	blocking := map[string]bool{
		transfer.StateQueued:       true,
		transfer.StateOffering:     true,
		transfer.StateTransferring: true,
		transfer.StatePaused:       true,
		transfer.StateVerifying:    true,
	}
	for _, m := range managers {
		list, err := m.List()
		if err != nil {
			continue
		}
		for _, item := range list {
			if blocking[item.State] {
				return NewAppError(CodeInternal, "请等待传输完成或取消后再迁移")
			}
		}
	}
	return nil
}

func upsertRetained(sf *storageConfigFile, spaceID, kind, path string, at int64) {
	for i := range sf.RetainedDirs {
		if sf.RetainedDirs[i].SpaceID == spaceID && sf.RetainedDirs[i].Kind == kind && filepath.Clean(sf.RetainedDirs[i].Path) == filepath.Clean(path) {
			sf.RetainedDirs[i].MigratedAt = at
			sf.RetainedDirs[i].Reason = storageRetainedReason
			return
		}
	}
	sf.RetainedDirs = append(sf.RetainedDirs, retainedStorageEntry{
		SpaceID: spaceID, Kind: kind, Path: path, MigratedAt: at, Reason: storageRetainedReason,
	})
}

func copyRegularFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return 0, err
	}
	if !fi.Mode().IsRegular() {
		return 0, errors.New("not a regular file")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		_ = out.Close()
		return n, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return n, err
	}
	if err := out.Close(); err != nil {
		return n, err
	}
	return n, nil
}

// copyBlobTree 递归复制普通文件（拒绝符号链接/穿越）；返回复制的目标路径列表用于回滚。
func copyBlobTree(oldDir, newDir string) (copied []string, count int, total int64, err error) {
	if !dirExists(oldDir) {
		return nil, 0, 0, nil
	}
	err = filepath.WalkDir(oldDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(oldDir, p)
		if rerr != nil {
			return rerr
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return errors.New("invalid relative path")
		}
		target := filepath.Join(newDir, rel)
		if !pathWithin(newDir, target) {
			return errors.New("path traversal")
		}
		n, cerr := copyRegularFile(p, target)
		if cerr != nil {
			return cerr
		}
		copied = append(copied, target)
		count++
		total += n
		return nil
	})
	if err != nil {
		return copied, count, total, err
	}
	return copied, count, total, nil
}

func collectMissingInboundWarnings(st *store.Store) []string {
	channels, err := st.ListChannels()
	if err != nil {
		return []string{"无法校验附件是否完整"}
	}
	missing := 0
	for _, ch := range channels {
		recs, lerr := st.ListFiles(ch.PK)
		if lerr != nil {
			continue
		}
		for _, rec := range recs {
			if rec.Dir != store.DirIn || rec.State != store.FileStateDone {
				continue
			}
			path := resolveInboundBlobPath(rec)
			info, serr := os.Stat(path)
			if serr != nil || !info.Mode().IsRegular() || (rec.Size > 0 && info.Size() == 0) {
				missing++
			}
		}
	}
	if missing > 0 {
		return []string{"部分附件文件缺失，可能无法预览或打开"}
	}
	return []string{}
}

func cleanupCopiedFiles(paths []string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

func cleanupKnownDirFiles(dir string, names []string) {
	for _, name := range names {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

// MigrateStorage 一键迁移当前空间的聊天/文件目录：复制到新目录并保留旧目录（不删除）。
func (c *Core) MigrateStorage(req StorageMigrationRequest) (StorageMigrationResult, error) {
	c.Touch()
	c.migrateMu.Lock()
	defer c.migrateMu.Unlock()

	if err := c.ensureNoActiveTransfers(); err != nil {
		return StorageMigrationResult{}, err
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return StorageMigrationResult{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if c.migrating {
		c.mu.Unlock()
		return StorageMigrationResult{}, NewAppError(CodeInternal, "正在迁移数据，请稍候")
	}
	oldChat := filepath.Clean(c.spaceDir)
	oldFiles := filepath.Clean(c.filesDir)
	if strings.TrimSpace(c.filesDir) == "" {
		oldFiles = filepath.Join(oldChat, "files")
	}
	oldSpaceName := c.spaceName
	oldSpaceHint := c.spaceHint
	spaceID := c.spaceID
	st := c.st
	v := c.vault
	storeKey := append([]byte(nil), v.StoreKey...)
	legacyChat := c.legacySpaceDir(spaceID)
	c.mu.Unlock()
	defer crypto.Zero(storeKey)

	reqChat := ""
	if req.ChatDir != nil {
		reqChat = strings.TrimSpace(*req.ChatDir)
	}
	reqFiles := ""
	if req.FilesDir != nil {
		reqFiles = strings.TrimSpace(*req.FilesDir)
	}
	newChat := oldChat
	if reqChat != "" {
		clean, err := validateStorageDir(reqChat)
		if err != nil {
			return StorageMigrationResult{}, err
		}
		newChat = clean
	}
	newFiles := oldFiles
	if reqFiles != "" {
		clean, err := validateStorageDir(reqFiles)
		if err != nil {
			return StorageMigrationResult{}, err
		}
		newFiles = clean
	} else if newChat != oldChat && filepath.Clean(oldFiles) == filepath.Clean(filepath.Join(oldChat, "files")) {
		newFiles = filepath.Join(newChat, "files")
	}
	chatChanged := filepath.Clean(newChat) != oldChat
	filesChanged := filepath.Clean(newFiles) != oldFiles
	if !chatChanged && !filesChanged {
		c.mu.Lock()
		settings := c.storageSettingsLocked()
		c.mu.Unlock()
		return StorageMigrationResult{
			ChatDir: settings.ChatDir, FilesDir: settings.FilesDir,
			Retained: settings.Retained, Warnings: []string{},
		}, nil
	}
	if filepath.Clean(newChat) == filepath.Clean(newFiles) {
		return StorageMigrationResult{}, NewAppError(CodeInternal, "文件目录不能与聊天目录相同")
	}
	if chatChanged && dirsNested(oldChat, newChat) {
		return StorageMigrationResult{}, NewAppError(CodeInternal, "源目录与目标目录不能相互包含")
	}
	if filesChanged && dirsNested(oldFiles, newFiles) {
		return StorageMigrationResult{}, NewAppError(CodeInternal, "源目录与目标目录不能相互包含")
	}
	if chatChanged {
		if fileExists(filepath.Join(newChat, vault.FileName)) || fileExists(filepath.Join(newChat, "store.db")) {
			return StorageMigrationResult{}, NewAppError(CodeInternal, "目标聊天目录已存在数据")
		}
	}
	if filesChanged && dirExists(newFiles) {
		if entries, err := os.ReadDir(newFiles); err == nil && len(entries) > 0 {
			return StorageMigrationResult{}, NewAppError(CodeInternal, "目标附件目录必须为空")
		}
	}

	now := c.opts.Now()
	nowMs := now.UnixMilli()

	// 静默化：停 outbox/locker、关闭会话与传输管理器，期间拒绝写操作。
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return StorageMigrationResult{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	c.migrating = true
	q := c.quiesceForMigrationLocked()
	c.mu.Unlock()
	c.finishQuiesce(q)

	chatDirExisted := dirExists(newChat)
	filesDirExisted := dirExists(newFiles)
	var (
		copiedFiles  []string
		metaCreated  []string
		newSt        *store.Store
		swapped      bool
		oldStToClose *store.Store
	)
	rollback := func() {
		if newSt != nil {
			_ = newSt.Close()
			newSt = nil
		}
		if !swapped {
			if filesChanged {
				if !filesDirExisted {
					_ = os.RemoveAll(newFiles)
				} else {
					cleanupCopiedFiles(copiedFiles)
				}
			}
			if chatChanged {
				if !chatDirExisted {
					_ = os.RemoveAll(newChat)
				} else {
					cleanupCopiedFiles(metaCreated)
					for _, name := range []string{"store.db", "store.db-wal", "store.db-shm"} {
						_ = os.Remove(filepath.Join(newChat, name))
					}
				}
			}
		}
		c.mu.Lock()
		c.migrating = false
		relay := c.resetRelayDisconnectedLocked()
		c.mu.Unlock()
		c.startWorkers()
		c.bus.Emit(EventRelayState, relay)
	}

	warnings := make([]string, 0)
	var migratedBlobs int
	var migratedBytes int64

	// 步骤 1：复制附件目录（旧目录原样保留）。
	if filesChanged {
		if err := os.MkdirAll(newFiles, 0o700); err != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "无法创建目标附件目录")
		}
		copied, count, total, cerr := copyBlobTree(oldFiles, newFiles)
		copiedFiles = copied
		migratedBlobs = count
		migratedBytes = total
		if cerr != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "复制附件目录失败")
		}
	}

	// 步骤 2：聊天目录迁移（复制 vault 元数据 + VACUUM INTO 快照）或仅改写当前库附件路径。
	if chatChanged {
		if err := os.MkdirAll(newChat, 0o700); err != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "无法创建目标聊天目录")
		}
		for _, name := range []string{vault.FileName, spaceMetaFileName, "settings.json"} {
			src := filepath.Join(oldChat, name)
			if !fileExists(src) {
				continue
			}
			dst := filepath.Join(newChat, name)
			if _, cerr := copyRegularFile(src, dst); cerr != nil {
				rollback()
				return StorageMigrationResult{}, NewAppError(CodeInternal, "复制聊天数据失败")
			}
			metaCreated = append(metaCreated, dst)
		}
		if headBytes, rerr := os.ReadFile(filepath.Join(newChat, vault.FileName)); rerr != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "复制聊天数据失败")
		} else if _, perr := vault.ParseHead(headBytes); perr != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "新聊天库校验失败")
		}
		newDB := filepath.Join(newChat, "store.db")
		if err := st.VacuumInto(newDB); err != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "生成聊天库快照失败")
		}
		_ = os.Chmod(newDB, 0o600)
		ns, oerr := store.Open(newDB, storeKey)
		if oerr != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "打开新聊天库失败")
		}
		newSt = ns
		if filesChanged {
			if _, rerr := newSt.RewriteInboundBlobPrefix(oldFiles, newFiles); rerr != nil {
				rollback()
				return StorageMigrationResult{}, NewAppError(CodeInternal, "更新附件路径失败")
			}
		}
		if ierr := newSt.IntegrityCheck(); ierr != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "新聊天库校验失败")
		}
		warnings = append(warnings, collectMissingInboundWarnings(newSt)...)
	} else if filesChanged {
		if _, rerr := st.RewriteInboundBlobPrefix(oldFiles, newFiles); rerr != nil {
			rollback()
			return StorageMigrationResult{}, NewAppError(CodeInternal, "更新附件路径失败")
		}
		warnings = append(warnings, collectMissingInboundWarnings(st)...)
	}

	// 步骤 3：写 storage.json（旧目录记入 retainedDirs；旧目录不删除/不改名）。
	sf2 := c.readStorageFile()
	entry, custom := storageEntryFor(legacyChat, newChat, newFiles)
	if custom {
		sf2.Spaces[spaceID] = entry
	} else {
		delete(sf2.Spaces, spaceID)
	}
	if chatChanged {
		upsertRetained(&sf2, spaceID, "chat", oldChat, nowMs)
	}
	if filesChanged {
		upsertRetained(&sf2, spaceID, "files", oldFiles, nowMs)
	}
	if err := c.writeStorageFile(sf2); err != nil {
		if !chatChanged && filesChanged {
			_, _ = st.RewriteInboundBlobPrefix(newFiles, oldFiles)
		}
		rollback()
		return StorageMigrationResult{}, NewAppError(CodeInternal, "保存目录配置失败")
	}

	// 步骤 4：热切换。
	c.mu.Lock()
	oldSt := c.st
	c.spaceDir = newChat
	c.filesDir = newFiles
	c.settingsPath = filepath.Join(newChat, "settings.json")
	if newSt != nil {
		c.st = newSt
		newSt = nil
		oldStToClose = oldSt
	}
	swapped = true
	v.Dir = newChat
	c.migrating = false
	relay := c.resetRelayDisconnectedLocked()
	c.loadSpaceMetaLocked()
	if _, ok := readSpaceMeta(newChat); !ok {
		c.spaceName = oldSpaceName
		c.spaceHint = oldSpaceHint
	}
	c.applySpaceSettingsLocked()
	settings := c.storageSettingsLocked()
	vaultState := c.vaultStateLocked()
	c.mu.Unlock()

	if oldStToClose != nil {
		_ = oldStToClose.Close()
	}
	c.closeAllTransfers()
	c.preview.purgeSpace(spaceID)
	c.startWorkers()
	c.bus.Emit(EventRelayState, relay)
	c.bus.Emit(EventStorageChanged, settings)
	c.emitVaultState(vaultState)

	if warnings == nil {
		warnings = []string{}
	}
	return StorageMigrationResult{
		ChatDir:       settings.ChatDir,
		FilesDir:      settings.FilesDir,
		ChatMigrated:  chatChanged,
		FilesMigrated: filesChanged,
		MigratedBlobs: migratedBlobs,
		MigratedBytes: migratedBytes,
		Retained:      settings.Retained,
		Warnings:      warnings,
	}, nil
}

func (c *Core) resetRelayDisconnectedLocked() RelayState {
	id, name, channelID, addr := c.networkRelayMetaLocked()
	c.relay = RelayState{State: "disconnected", Addr: addr, Since: c.opts.Now().UnixMilli(), NetworkID: id, NetworkName: name, ChannelID: channelID}
	return c.relay
}

// 确保 time 包被使用（避免未来删减时编译失败）。
var _ = time.Second
