package service

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"cryhub/client/internal/backup"
	"cryhub/client/internal/store"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
)

// App 实现 docs/09 §2 的 AppApi。
type App struct {
	core *Core
}

// NewApp 构造应用服务。
func NewApp(core *Core) *App { return &App{core: core} }

// Info 返回版本 / 契约版本 / 平台 / Wails 版本（不含任何本机路径）。
func (a *App) Info() (AppInfo, error) {
	a.core.Touch()
	return AppInfo{
		Version:         a.core.opts.Version,
		ContractVersion: ContractVersion,
		Platform:        runtime.GOOS,
		WailsVersion:    wailsVersion(),
	}, nil
}

// Bootstrap 首屏一次返回 vault + channels + relay（docs/09 §2）。
func (a *App) Bootstrap() (Bootstrap, error) {
	c := a.core
	c.Touch()
	selfFP := c.selfFingerprintValue()
	out := Bootstrap{
		Vault:    c.State(),
		Channels: []Channel{},
		Relay:    c.RelayStatus(),
	}
	c.mu.Lock()
	st := c.st
	unlocked := c.state == StateUnlocked
	out.Networks = append([]NetworkProfile(nil), c.networks...)
	if out.Networks == nil {
		out.Networks = []NetworkProfile{}
	}
	for i := range out.Networks {
		out.Networks[i] = sanitizeNetworkForCaller(out.Networks[i], selfFP)
	}
	if active, ok := c.activeNetworkProfileLocked(); ok && active.Private && active.OwnerFingerprint != selfFP {
		out.Relay.Addr = ""
	}
	out.ActiveNetworkID = c.activeNetwork
	out.Language = c.language
	if out.Language == "" {
		out.Language = LanguageZH
	}
	c.mu.Unlock()
	if !unlocked || st == nil {
		return out, nil
	}
	list, err := st.ListChannels()
	if err != nil {
		return out, WrapError(err)
	}
	for _, ch := range list {
		out.Channels = append(out.Channels, c.channelDTO(st, ch))
	}
	return out, nil
}

// Vault 实现 docs/09 §2 的 VaultApi。
type Vault struct {
	core *Core
}

// NewVault 构造保险库服务。
func NewVault(core *Core) *Vault { return &Vault{core: core} }

// Status 返回当前状态。
func (v *Vault) Status() (VaultState, error) {
	v.core.Touch()
	return v.core.State(), nil
}

// Create 首次建库并解锁；hint 为必填的密码提示词（1.6）。
func (v *Vault) Create(password, hint string) (VaultState, error) {
	return v.core.Create(password, hint)
}

// CreateWithOptions 首次建库并应用昵称/聊天目录/文件目录配置（docs/09 增补）。
func (v *Vault) CreateWithOptions(password, hint string, options VaultCreateOptions) (VaultState, error) {
	return v.core.CreateWithOptions(password, hint, options)
}

// SetupDefaults 返回首次设密界面展示的默认聊天/文件目录（无需解锁）。
func (v *Vault) SetupDefaults() (VaultSetupDefaults, error) {
	return v.core.SetupDefaults()
}

// StorageSettings 返回当前空间的目录设置与保留旧目录（需解锁）。
func (v *Vault) StorageSettings() (StorageSettings, error) {
	return v.core.StorageSettings()
}

// MigrateStorage 一键迁移当前空间的聊天/文件目录（复制到新目录，旧目录保留）。
func (v *Vault) MigrateStorage(req StorageMigrationRequest) (StorageMigrationResult, error) {
	return v.core.MigrateStorage(req)
}

// ListSpaces 列出本地数据空间（1.6）。
func (v *Vault) ListSpaces() ([]SpaceInfo, error) {
	return v.core.ListSpaces()
}

// CreateSpace 新建独立数据空间并切换过去（需先锁定当前空间）。
func (v *Vault) CreateSpace(name string) (VaultState, error) {
	return v.core.CreateSpace(name)
}

// SwitchSpace 切换数据空间（需先锁定当前空间）。
func (v *Vault) SwitchSpace(id string) (VaultState, error) {
	return v.core.SwitchSpace(id)
}

// Unlock 解锁。
func (v *Vault) Unlock(password string) (VaultState, error) {
	return v.core.Unlock(password)
}

// Lock 立即锁定并清空内存明文密钥。
func (v *Vault) Lock() error {
	v.core.Lock()
	return nil
}

// ChangePassword 校验旧密码后重新包裹 MasterKey。
func (v *Vault) ChangePassword(oldPassword, newPassword string) error {
	v.core.Touch()
	return v.core.ChangePassword(oldPassword, newPassword)
}

// SetAutoLock 设置空闲锁定分钟数。
func (v *Vault) SetAutoLock(minutes int) (VaultState, error) {
	v.core.Touch()
	return v.core.SetAutoLock(minutes)
}

// ExportBackup 导出加密备份（.crybak）。需要已解锁（MasterKey 在内存中）。
// 返回的 path 只用于 UI 展示，服务层不记录日志。
func (v *Vault) ExportBackup(destPath string) (BackupInfo, error) {
	c := v.core
	c.Touch()
	if destPath == "" {
		return BackupInfo{}, NewAppError(CodeInternal, "备份路径为空")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.vault == nil {
		c.mu.Unlock()
		return BackupInfo{}, NewAppError(CodeInternal, "请先解锁保险库再导出备份")
	}
	master := append([]byte(nil), c.vault.Master...)
	dir := c.spaceDir
	filesDir := c.filesDir
	c.mu.Unlock()
	defer crypto.Zero(master)

	info, err := backup.ExportDirs(dir, dir, filesDir, destPath, master)
	if err != nil {
		return BackupInfo{}, backupError(err, "导出备份失败")
	}
	return BackupInfo{
		Path:        info.Path,
		SizeBytes:   info.SizeBytes,
		CreatedAt:   info.CreatedAt,
		TotalChunks: info.TotalChunks,
	}, nil
}

// ImportBackup 导入加密备份并原子替换当前 vault 目录。
// 要求保险库处于锁定状态（未解锁时没有内存明文密钥，替换才安全）；
// 成功后返回 locked 状态，由 UI 提示重启并重新解锁。
func (v *Vault) ImportBackup(srcPath, password string) (VaultState, error) {
	c := v.core
	c.Touch()
	if srcPath == "" {
		return VaultState{}, NewAppError(CodeInternal, "备份路径为空")
	}
	if password == "" {
		return VaultState{}, NewAppError(CodeInternal, "请输入备份密码")
	}
	c.mu.Lock()
	if c.state == StateUnlocked || c.state == StateUnlocking {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "请先锁定保险库再导入备份")
	}
	dir := c.spaceDir
	keepMeta, hasKeepMeta := readSpaceMeta(dir)
	c.mu.Unlock()

	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return VaultState{}, NewAppError(CodeInternal, "无法创建数据目录")
	}
	tmp, err := os.MkdirTemp(parent, ".cryhub-import-")
	if err != nil {
		return VaultState{}, NewAppError(CodeInternal, "无法创建临时目录")
	}
	defer os.RemoveAll(tmp)

	if _, err := backup.Import(srcPath, tmp, password); err != nil {
		return VaultState{}, backupError(err, "备份无效或密码错误")
	}
	if err := verifyImportedVault(tmp, password); err != nil {
		return VaultState{}, NewAppError(CodeInternal, "备份校验失败，未做任何修改")
	}

	backupDir := dir + ".old-" + time.Now().Format("20060102-150405")
	movedOld := false
	if _, statErr := os.Stat(dir); statErr == nil {
		if err := os.Rename(dir, backupDir); err != nil {
			return VaultState{}, NewAppError(CodeInternal, "无法替换现有保险库（请关闭占用程序）")
		}
		movedOld = true
	}
	if err := os.Rename(tmp, dir); err != nil {
		if movedOld {
			_ = os.Rename(backupDir, dir)
		}
		return VaultState{}, NewAppError(CodeInternal, "写入保险库失败，已回滚")
	}
	if movedOld {
		_ = os.RemoveAll(backupDir)
	}
	// 备份只包含密文数据；导入后保留当前空间的名称与提示词元数据。
	if hasKeepMeta {
		_ = writeSpaceMeta(dir, keepMeta)
	}

	c.mu.Lock()
	c.state = StateLocked
	c.lastErr = nil
	c.autoLock = c.loadAutoLock()
	settings := c.readSettings()
	c.screenshot = settings.ScreenshotProtection
	c.notifications = settings.NotificationsEnabled == nil || *settings.NotificationsEnabled
	c.debugCiphertext = settings.DebugCiphertext
	c.locker.setTimeout(time.Duration(c.autoLock) * time.Minute)
	spaceID := c.spaceID
	legacyChat := c.legacySpaceDir(spaceID)
	c.filesDir = filepath.Join(dir, "files")
	state := c.vaultStateLocked()
	c.mu.Unlock()
	// 备份恢复为默认布局（store.db 与 files/ 位于空间目录），同步 storage.json。
	sf := c.readStorageFile()
	if entry, ok := sf.Spaces[spaceID]; ok {
		entry.FilesDir = ""
		if filepath.Clean(dir) == filepath.Clean(legacyChat) {
			entry.ChatDir = ""
		}
		if entry.ChatDir == "" && entry.FilesDir == "" {
			delete(sf.Spaces, spaceID)
		} else {
			sf.Spaces[spaceID] = entry
		}
		_ = c.writeStorageFile(sf)
	}
	c.preview.purgeSpace(spaceID)
	c.emitVaultState(state)
	return state, nil
}

// verifyImportedVault 用密码解开导入的 vault.head、打开 store 并解密信道名，
// 确认备份可恢复；任何一步失败都不触碰当前目录。
func verifyImportedVault(dir, password string) error {
	v, err := vault.Open(dir, password)
	if err != nil {
		return err
	}
	defer v.Lock()
	st, err := store.Open(filepath.Join(dir, "store.db"), v.StoreKey)
	if err != nil {
		return err
	}
	defer st.Close()
	_, err = st.ListChannels()
	return err
}

// backupError 把内部错误映射成不泄露路径/文件名的 AppError。
func backupError(err error, fallback string) *AppError {
	switch {
	case errors.Is(err, backup.ErrPassword):
		return NewAppError(CodeInternal, "密码错误或备份已损坏")
	case errors.Is(err, backup.ErrNotBackup), errors.Is(err, backup.ErrUnsupported), errors.Is(err, backup.ErrCorrupt):
		return NewAppError(CodeInternal, "不是有效的 CryHub 备份文件")
	default:
		return NewAppError(CodeInternal, fallback)
	}
}

// Relay 实现 docs/09 §2 的 RelayApi。
type Relay struct {
	core *Core
}

// NewRelay 构造中继服务。
func NewRelay(core *Core) *Relay { return &Relay{core: core} }

// Status 返回中继连接状态。
func (r *Relay) Status() (RelayState, error) {
	r.core.Touch()
	st := r.core.RelayStatus()
	selfFP := r.core.selfFingerprintValue()
	r.core.mu.Lock()
	profile, ok := r.core.activeNetworkProfileLocked()
	r.core.mu.Unlock()
	if ok && profile.Private && profile.OwnerFingerprint != selfFP {
		// 非创建者看不到私密连接中继地址。
		st.Addr = ""
	}
	return st, nil
}

// Reconnect 主动重连。
func (r *Relay) Reconnect() error {
	return r.core.Reconnect()
}

// wailsVersion 从构建信息读取 Wails v3 版本，读不到时回退到 go.mod 中的已知版本。
func wailsVersion() string {
	const fallback = "v3.0.0"
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == "github.com/wailsapp/wails/v3" {
				if dep.Replace != nil {
					return dep.Replace.Version
				}
				return dep.Version
			}
		}
	}
	return fallback
}
