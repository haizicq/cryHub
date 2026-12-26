package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"cryhub/client/internal/vault"
)

// 数据空间（1.6 增补）：每个空间是独立的 vault 目录（vault.head / store.db / settings.json / files）。
//   - 默认空间沿用历史 opts.Dir，保证升级后原有数据可直接解锁；
//   - 附加空间位于 <Dir 的父目录>/spaces/<id>/，互不共享任何数据与密码；
//   - space.json 只保存非敏感元数据（id、名称、密码提示词、创建时间），不含密钥/密文。
const (
	defaultSpaceID       = "default"
	defaultSpaceName     = "默认空间"
	spaceMetaFileName    = "space.json"
	activeSpaceFileName  = "active.json"
	maxSpaceNameRunes    = 40
	maxPasswordHintRunes = 120
)

// spaceMeta 是单个空间的非敏感元数据（space.json）。
type spaceMeta struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	PasswordHint string `json:"passwordHint,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
}

type activeSpaceMeta struct {
	Active string `json:"active"`
}

func validSpaceID(id string) bool {
	if id == "" || len(id) > 40 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			continue
		}
		return false
	}
	return true
}

func readSpaceMeta(dir string) (spaceMeta, bool) {
	b, err := os.ReadFile(filepath.Join(dir, spaceMetaFileName))
	if err != nil {
		return spaceMeta{}, false
	}
	var m spaceMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return spaceMeta{}, false
	}
	return m, true
}

func writeSpaceMeta(dir string, m spaceMeta) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, spaceMetaFileName+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, spaceMetaFileName))
}

// spaceDirForID 把空间 ID 映射为聊天/数据目录；只接受默认空间或合法已存在空间（防路径穿越）。
// 自定义目录由 storage.json 记录；缺失时回退旧默认（默认空间=opts.Dir，附加空间=spacesRoot/<id>）。
func (c *Core) spaceDirForID(id string) (string, bool) {
	if id != defaultSpaceID && !validSpaceID(id) {
		return "", false
	}
	sf := c.readStorageFile()
	dir, _ := c.resolveSpaceLocations(id, &sf)
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		return dir, true
	}
	legacy := c.legacySpaceDir(id)
	if fi, err := os.Stat(legacy); err == nil && fi.IsDir() {
		return legacy, true
	}
	if id == defaultSpaceID {
		return c.opts.Dir, true
	}
	return "", false
}

// loadSpaceMetaLocked 把当前空间的元数据读入内存（找不到时用默认名称）。
func (c *Core) loadSpaceMetaLocked() {
	if m, ok := readSpaceMeta(c.spaceDir); ok {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = defaultSpaceName
		}
		c.spaceName = name
		c.spaceHint = m.PasswordHint
		return
	}
	if c.spaceID == defaultSpaceID {
		c.spaceName = defaultSpaceName
	} else {
		c.spaceName = "空间"
	}
	c.spaceHint = ""
}

// saveSpaceMetaLocked 读改写当前空间的 space.json（调用方需持有 c.mu 且保险库处于锁定/未初始化）。
func (c *Core) saveSpaceMetaLocked(patch func(*spaceMeta)) error {
	m, ok := readSpaceMeta(c.spaceDir)
	if !ok {
		m = spaceMeta{ID: c.spaceID, Name: c.spaceName, CreatedAt: c.opts.Now().Unix()}
	}
	if m.ID == "" {
		m.ID = c.spaceID
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = c.opts.Now().Unix()
	}
	if strings.TrimSpace(m.Name) == "" {
		m.Name = c.spaceName
	}
	if strings.TrimSpace(m.Name) == "" {
		m.Name = defaultSpaceName
	}
	if m.PasswordHint == "" {
		m.PasswordHint = c.spaceHint
	}
	patch(&m)
	if err := writeSpaceMeta(c.spaceDir, m); err != nil {
		return err
	}
	c.spaceName = m.Name
	c.spaceHint = m.PasswordHint
	return nil
}

// applySpaceSettingsLocked 按当前空间的 settings.json 重载内存设置（语言在切换空间时另行延续）。
func (c *Core) applySpaceSettingsLocked() {
	c.autoLock = c.loadAutoLock()
	settings := c.readSettings()
	c.screenshot = settings.ScreenshotProtection
	c.notifications = settings.NotificationsEnabled == nil || *settings.NotificationsEnabled
	if settings.AutoReceiveMaxBytes > 0 {
		c.autoReceiveMaxBytes = settings.AutoReceiveMaxBytes
	} else {
		c.autoReceiveMaxBytes = defaultAutoReceiveMaxBytes
	}
	c.debugCiphertext = settings.DebugCiphertext
	c.networks = append([]NetworkProfile(nil), settings.Networks...)
	c.activeNetwork = settings.ActiveNetworkID
	c.language = normalizeUILanguage(settings.Language)
	c.nickname = strings.TrimSpace(settings.Nickname)
	c.channelNicknames = make(map[string]string, len(settings.ChannelNicknames))
	for id, name := range settings.ChannelNicknames {
		key := strings.ToUpper(strings.TrimSpace(id))
		val := strings.TrimSpace(name)
		if key != "" && val != "" {
			c.channelNicknames[key] = val
		}
	}
	SetErrorLanguage(c.language)
}

func (c *Core) activeSpacePath() string {
	return filepath.Join(c.spacesRoot, activeSpaceFileName)
}

func (c *Core) readActiveSpace() string {
	b, err := os.ReadFile(c.activeSpacePath())
	if err != nil {
		return ""
	}
	var m activeSpaceMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return ""
	}
	return m.Active
}

func (c *Core) persistActiveSpaceLocked(id string) {
	if err := os.MkdirAll(c.spacesRoot, 0o700); err != nil {
		return
	}
	b, err := json.Marshal(activeSpaceMeta{Active: id})
	if err != nil {
		return
	}
	tmp := c.activeSpacePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, c.activeSpacePath())
}

// activateSpaceLocked 切换到目标空间并重置与空间绑定的内存态（调用方需持有 c.mu 且保险库已锁定）。
func (c *Core) activateSpaceLocked(id, dir string) (VaultState, RelayState) {
	prevLang := c.language
	prevSpace := c.spaceID
	if prevSpace != id {
		c.preview.purgeSpace(prevSpace)
	}
	sf := c.readStorageFile()
	resolvedDir, filesDir := c.resolveSpaceLocations(id, &sf)
	if dir != "" {
		resolvedDir = dir
	}
	c.spaceID = id
	c.spaceDir = resolvedDir
	c.filesDir = filesDir
	c.settingsPath = filepath.Join(resolvedDir, "settings.json")
	dir = resolvedDir
	c.loadSpaceMetaLocked()
	c.applySpaceSettingsLocked()
	// 界面语言是应用级偏好：切换空间时沿用当前语言，并写入新空间的 settings.json。
	if prevLang != "" && c.language != prevLang {
		c.language = prevLang
		SetErrorLanguage(prevLang)
		_ = c.writeSettings(func(s *settingsFile) { s.Language = prevLang })
	}
	c.lastErr = nil
	if _, err := os.Stat(filepath.Join(dir, vault.FileName)); err == nil {
		c.state = StateLocked
	} else {
		c.state = StateUninitialized
	}
	nid, nname, nchannel, addr := c.networkRelayMetaLocked()
	c.relay = RelayState{State: "disconnected", Addr: addr, Since: c.opts.Now().UnixMilli(), NetworkID: nid, NetworkName: nname, ChannelID: nchannel}
	c.persistActiveSpaceLocked(id)
	return c.vaultStateLocked(), c.relay
}

func (c *Core) spaceInfoFromDir(id, dir string) SpaceInfo {
	name := defaultSpaceName
	var created int64
	if m, ok := readSpaceMeta(dir); ok {
		if strings.TrimSpace(m.Name) != "" {
			name = m.Name
		}
		created = m.CreatedAt
	}
	initialized := false
	if _, err := os.Stat(filepath.Join(dir, vault.FileName)); err == nil {
		initialized = true
	}
	return SpaceInfo{ID: id, Name: name, Initialized: initialized, Active: id == c.spaceID, CreatedAt: created}
}

func (c *Core) listSpacesLocked() []SpaceInfo {
	sf := c.readStorageFile()
	out := make([]SpaceInfo, 0, 2)
	defaultDir, _ := c.resolveSpaceLocations(defaultSpaceID, &sf)
	out = append(out, c.spaceInfoFromDir(defaultSpaceID, defaultDir))
	entries, err := os.ReadDir(c.spacesRoot)
	if err != nil {
		return out
	}
	extras := make([]SpaceInfo, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if !validSpaceID(id) || id == defaultSpaceID {
			continue
		}
		dir, _ := c.resolveSpaceLocations(id, &sf)
		legacyDir := filepath.Join(c.spacesRoot, id)
		_, hasMeta := readSpaceMeta(dir)
		if !hasMeta {
			_, hasMeta = readSpaceMeta(legacyDir)
		}
		if !hasMeta {
			continue
		}
		extras = append(extras, c.spaceInfoFromDir(id, dir))
	}
	sort.Slice(extras, func(i, j int) bool {
		if extras[i].CreatedAt != extras[j].CreatedAt {
			return extras[i].CreatedAt < extras[j].CreatedAt
		}
		return extras[i].Name < extras[j].Name
	})
	return append(out, extras...)
}

// ListSpaces 列出本地全部数据空间（默认空间在前，附加空间按创建时间升序）。
func (c *Core) ListSpaces() ([]SpaceInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listSpacesLocked(), nil
}

func (c *Core) nextSpaceNameLocked() string {
	return fmt.Sprintf("空间 %d", len(c.listSpacesLocked())+1)
}

// CreateSpace 新建一个独立的本地数据空间并切换过去（需先锁定当前空间）。
// 新空间尚未设置密码与提示词（state=uninitialized），随后由 Create 完成建库。
func (c *Core) CreateSpace(name string) (VaultState, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxSpaceNameRunes {
		return VaultState{}, NewAppError(CodeInternal, "空间名称过长（最多 40 个字符）")
	}
	c.mu.Lock()
	if c.state == StateUnlocked {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "请先锁定保险库再切换或新建空间")
	}
	if err := os.MkdirAll(c.spacesRoot, 0o700); err != nil {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "无法创建数据空间目录")
	}
	var id, dir string
	for attempt := 0; attempt < 8; attempt++ {
		buf := make([]byte, 8)
		if _, err := rand.Read(buf); err != nil {
			break
		}
		candidate := "sp-" + hex.EncodeToString(buf)
		candidateDir := filepath.Join(c.spacesRoot, candidate)
		if _, err := os.Stat(candidateDir); os.IsNotExist(err) {
			id, dir = candidate, candidateDir
			break
		}
	}
	if dir == "" {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "无法生成空间标识")
	}
	if name == "" {
		name = c.nextSpaceNameLocked()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "无法创建数据空间目录")
	}
	if err := writeSpaceMeta(dir, spaceMeta{ID: id, Name: name, CreatedAt: c.opts.Now().Unix()}); err != nil {
		_ = os.RemoveAll(dir)
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "无法写入数据空间元数据")
	}
	state, relay := c.activateSpaceLocked(id, dir)
	settings := c.storageSettingsLocked()
	c.mu.Unlock()
	c.emitVaultState(state)
	c.bus.Emit(EventRelayState, relay)
	c.bus.Emit(EventStorageChanged, settings)
	return state, nil
}

// SwitchSpace 切换到指定数据空间（需先锁定当前空间）。
func (c *Core) SwitchSpace(id string) (VaultState, error) {
	id = strings.TrimSpace(id)
	c.mu.Lock()
	if c.state == StateUnlocked {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "请先锁定保险库再切换或新建空间")
	}
	dir, ok := c.spaceDirForID(id)
	if !ok {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "空间不存在")
	}
	if id == c.spaceID {
		state := c.vaultStateLocked()
		c.mu.Unlock()
		return state, nil
	}
	state, relay := c.activateSpaceLocked(id, dir)
	settings := c.storageSettingsLocked()
	c.mu.Unlock()
	c.emitVaultState(state)
	c.bus.Emit(EventRelayState, relay)
	c.bus.Emit(EventStorageChanged, settings)
	return state, nil
}
