package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/client/internal/transfer"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

const (
	defaultAutoLockMinutes = 10
	defaultOutboxInterval  = 500 * time.Millisecond
	defaultOutboxMinRetry  = 30 * time.Second
	defaultDialTimeout     = 8 * time.Second
	defaultMaxAttempts     = 8
	defaultRosterInterval  = 5 * time.Second
	vaultVersion           = 1
)

// Options 是服务层启动参数。测试可注入假 Dialer / 缩短的计时器。
type Options struct {
	// Dir 是 vault 目录（vault.head / store.db / settings.json）。
	Dir string
	// Version 是应用版本，由 AppInfo 返回。
	Version string
	// RelayAddr 是中继地址（gRPC）。
	RelayAddr string
	// Insecure / TLSCAFile / ServerName 是 TLS 参数。
	Insecure   bool
	TLSCAFile  string
	ServerName string
	// AutoLockMinutes 是空闲自动锁定默认值（1/5/10/30）。
	AutoLockMinutes int
	// Bus 是事件总线；nil 时内部创建。
	Bus *Bus
	// Dialer 建立中继会话；nil 时使用真实 relayclient。
	Dialer Dialer
	// Now 可注入时钟（测试）。
	Now func() time.Time
	// OutboxInterval 是 outbox 轮询间隔。
	OutboxInterval time.Duration
	// OutboxMinRetry 是待发送消息两次重复发送的最小间隔（默认 30s，避免频繁请求）。
	OutboxMinRetry time.Duration
	// MaxOutboxAttempts 是单条消息最大重发次数。
	MaxOutboxAttempts int
	// DialTimeout 是单次建连超时。
	DialTimeout time.Duration
	// RosterInterval 是在线成员轮询间隔（服务端不存储，轮询只为刷新好友状态）。
	RosterInterval time.Duration
	// DisableAutoDial 关闭 Create/ImportInvite 的自动建连（单测用于确定性）。
	DisableAutoDial bool
	// Logger 是脱敏后的日志入口（可为 nil，此时用 slog.Default）。
	Logger *slog.Logger

	// ---- 宿主能力（System 服务用；nil 表示当前环境不支持） ----
	// ClipboardRead/ClipboardWrite 读写系统剪贴板。
	ClipboardRead  func() (string, bool)
	ClipboardWrite func(text string) bool
	// NativeNotify 发原生系统通知；返回 false 表示平台不支持/无权限。
	NativeNotify func(title, body string) bool
	// ShouldNotify 返回当前是否适合打断用户（如窗口未聚焦）。nil 视为 false。
	ShouldNotify func() bool
	// SetAttention 更新系统任务栏/原生注意态（前端按 attention 公式计算；nil 表示不支持）。
	SetAttention func(active bool, unread int)
	// SetContentProtection 开启/关闭截屏防护；返回 false 表示平台不支持。
	SetContentProtection func(enabled bool) bool
	// ContentProtectionSupported 由宿主在启动时探测（Windows/macOS true，Linux false）。
	ContentProtectionSupported bool
	// ClipboardNormalTTL / ClipboardSensitiveTTL 是剪贴板自动清除时长（默认 30s/60s）。
	ClipboardNormalTTL    time.Duration
	ClipboardSensitiveTTL time.Duration

	// PickFiles 打开原生多选文件对话框，返回本地文件路径（取消返回空切片）。nil 表示当前环境不支持。
	PickFiles func() ([]PickedFile, error)
	// PickSaveFile 打开原生保存对话框；ok=false 表示用户取消。nil 表示当前环境不支持。
	PickSaveFile func(defaultName string) (string, bool)
	// PickDirectory 打开原生目录选择对话框；ok=false 表示用户取消。nil 表示当前环境不支持。
	PickDirectory func(initialDir string) (string, bool)
	// OpenLocalFile 调用系统默认软件打开指定本地文件；nil 表示当前环境不支持。
	OpenLocalFile func(path string) error
	// PreviewCacheRoot 是预览/本地打开明文临时缓存根目录；空=os.TempDir()/CryHub/preview。
	PreviewCacheRoot string
	// PreviewCacheTTL 是临时明文缓存过期时长；0=30 分钟。
	PreviewCacheTTL time.Duration
	// ConfigPath 是 storage.json 路径；空=filepath.Dir(opts.Dir)/storage.json。
	ConfigPath string
	// QuitApp 由宿主注入：更新安装包启动后退出当前客户端（nil 时仅启动安装程序）。
	QuitApp func()
}

func (o Options) withDefaults() Options {
	if o.Dir == "" {
		if base, err := os.UserConfigDir(); err == nil {
			o.Dir = filepath.Join(base, "CryHub", "vault")
		} else {
			o.Dir = filepath.Join(".", ".cryhub")
		}
	}
	if o.Version == "" {
		o.Version = "0.1.0"
	}
	if o.AutoLockMinutes == 0 {
		o.AutoLockMinutes = defaultAutoLockMinutes
	}
	if o.Bus == nil {
		o.Bus = NewBus()
	}
	if o.Dialer == nil {
		o.Dialer = RelayDialer{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.OutboxInterval <= 0 {
		o.OutboxInterval = defaultOutboxInterval
	}
	if o.OutboxMinRetry <= 0 {
		o.OutboxMinRetry = defaultOutboxMinRetry
	}
	if o.MaxOutboxAttempts <= 0 {
		o.MaxOutboxAttempts = defaultMaxAttempts
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = defaultDialTimeout
	}
	if o.RosterInterval <= 0 {
		o.RosterInterval = defaultRosterInterval
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.ClipboardNormalTTL <= 0 {
		o.ClipboardNormalTTL = 30 * time.Second
	}
	if o.ClipboardSensitiveTTL <= 0 {
		o.ClipboardSensitiveTTL = 60 * time.Second
	}
	if o.PreviewCacheTTL <= 0 {
		o.PreviewCacheTTL = defaultPreviewCacheTTL
	}
	if o.PreviewCacheRoot == "" {
		o.PreviewCacheRoot = filepath.Join(os.TempDir(), "CryHub", "preview")
	}
	if o.ConfigPath == "" {
		o.ConfigPath = filepath.Join(filepath.Dir(o.Dir), "storage.json")
	}
	return o
}

// Core 是服务层的共享内核：持有 vault / store / 会话 / 事件 / 计时器。
// 所有写操作串行化（docs/09 §2：Go 侧串行化写）。
type Core struct {
	opts Options
	bus  *Bus

	mu          sync.Mutex
	attentionMu sync.Mutex
	dialMu      sync.Mutex
	rsaMu       sync.Mutex
	state       string
	vault       *vault.Vault
	st          *store.Store
	lastErr     *AppError
	autoLock    int
	// softLocked 表示空闲自动锁屏（仅隐藏界面，不中断连接与消息接收）。
	softLocked bool
	// screenshot 是截屏防护开关（持久化到 settings.json）。
	screenshot bool
	// notifications 是系统通知总开关（持久化到 settings.json，默认 true）。
	notifications bool
	// autoReceiveMaxBytes 是自动接收图片/文件的单文件大小上限（字节；默认 PC 10 MiB）。
	autoReceiveMaxBytes int64
	// attentionActive / attentionUnread 是任务栏注意态去重状态（仅内存，不持久化）。
	attentionActive bool
	attentionUnread int
	// debugCiphertext 是密文调试开关（持久化到 settings.json，默认 false）。
	debugCiphertext bool
	selfID          string // 16 hex
	relay           RelayState
	presence        map[string]map[string]string // channelID → memberID(hex) → status
	sessions        map[string]Session
	rosterCancels   map[string]chan struct{} // channelID → 轮询停止信号
	// joined/rosterSynced 是本会话期内的 SAS 收敛状态（断线/重连/锁定/Leave 时清空）。
	joined        map[string]bool
	rosterSynced  map[string]bool
	networks      []NetworkProfile // settings.json 中的网络配置（非敏感）
	activeNetwork string           // 当前活动网络 ID
	language      string           // zh-CN / en（安装器写入，设置页可改）
	// 个人昵称配置（settings.json 持久化，按数据空间隔离）。
	nickname         string
	channelNicknames map[string]string
	sec              *security.Registry // SAS 核对状态（仅内存，锁定即清空）

	locker       *autoLocker
	outbox       *outboxWorker
	burn         *burnWorker
	settingsPath string
	closed       bool

	// 数据空间（1.6）：默认空间沿用 opts.Dir，附加空间位于 spacesRoot/<id>/。
	spaceID    string
	spaceDir   string
	filesDir   string
	spaceName  string
	spaceHint  string
	spacesRoot string

	// 预览临时缓存（系统临时目录，按空间隔离）与数据目录迁移状态。
	preview   *previewCache
	migrating bool
	migrateMu sync.Mutex

	transferMu sync.Mutex
	transfers  map[string]*transferEntry
	// fileHandlers 保存各信道文件管理器注册的入站文件帧回调；会话建立/重建时重新绑定。
	fileHandlers map[string]func(transfer.Inbound)

	// settingsMu 串行化 settings.json 的读改写，避免自动锁定与网络配置互相覆盖。
	settingsMu sync.Mutex
	// redialing 记录正在退避重连的信道，避免重2进入。
	redialing map[string]bool
	// receipts 保存本会话内群聊消息的接收回执：channelID → messageID → 已入队接收的成员 ID。
	receipts map[string]map[string][]string
}

// New 创建 Core（不触碰磁盘，需再调用 Init）。
func New(opts Options) *Core {
	opts = opts.withDefaults()
	c := &Core{
		opts:          opts,
		bus:           opts.Bus,
		state:         StateUninitialized,
		autoLock:      opts.AutoLockMinutes,
		presence:      map[string]map[string]string{},
		sessions:      map[string]Session{},
		rosterCancels: map[string]chan struct{}{},
		joined:        map[string]bool{},
		rosterSynced:  map[string]bool{},
		transfers:     map[string]*transferEntry{},
		fileHandlers:  map[string]func(transfer.Inbound){},
		sec:           security.NewRegistry(opts.Now),
		relay: RelayState{
			State: "disconnected",
			Addr:  opts.RelayAddr,
			Since: opts.Now().UnixMilli(),
		},
		settingsPath: filepath.Join(opts.Dir, "settings.json"),
		redialing:    map[string]bool{},
		receipts:     map[string]map[string][]string{},
		spaceID:      defaultSpaceID,
		spaceDir:     opts.Dir,
		filesDir:     filepath.Join(opts.Dir, "files"),
		spaceName:    defaultSpaceName,
		spacesRoot:   filepath.Join(filepath.Dir(opts.Dir), "spaces"),
	}
	c.preview = newPreviewCache(opts.PreviewCacheRoot, opts.PreviewCacheTTL, c.currentSpaceID, opts.Now)
	c.locker = newAutoLocker(func() { c.softLockInternal() })
	return c
}

// Bus 返回事件总线（供宿主挂 sink）。
func (c *Core) Bus() *Bus { return c.bus }

// Dir 返回 vault 目录。
func (c *Core) Dir() string { return c.opts.Dir }

// Init 准备目录、读取设置并判定初始状态。
func (c *Core) Init() error {
	if err := os.MkdirAll(c.opts.Dir, 0o700); err != nil {
		return errorf("无法创建数据目录：%v", err)
	}
	c.spacesRoot = filepath.Join(filepath.Dir(c.opts.Dir), "spaces")
	c.spaceID = defaultSpaceID
	c.spaceDir = c.opts.Dir
	c.filesDir = filepath.Join(c.opts.Dir, "files")
	// 恢复上次活动的数据空间（1.6）；文件损坏或目录缺失时回退到默认空间。
	if active := c.readActiveSpace(); active != "" && active != defaultSpaceID {
		if dir, ok := c.spaceDirForID(active); ok {
			c.spaceID = active
			c.spaceDir = dir
		}
	}
	// 应用 storage.json 中的自定义聊天/文件目录（缺失回退旧默认）。
	sf := c.readStorageFile()
	c.spaceDir, c.filesDir = c.resolveSpaceLocations(c.spaceID, &sf)
	if err := os.MkdirAll(c.spaceDir, 0o700); err != nil {
		return errorf("无法创建数据目录：%v", err)
	}
	_ = os.MkdirAll(c.filesDir, 0o700)
	c.settingsPath = filepath.Join(c.spaceDir, "settings.json")
	c.loadSpaceMetaLocked()
	c.applySpaceSettingsLocked()
	c.lastErr = nil
	id, name, channelID, addr := c.networkRelayMetaLocked()
	c.relay = RelayState{State: "disconnected", Addr: addr, Since: c.opts.Now().UnixMilli(), NetworkID: id, NetworkName: name, ChannelID: channelID}
	if _, err := os.Stat(filepath.Join(c.spaceDir, vault.FileName)); err == nil {
		c.state = StateLocked
	} else {
		c.state = StateUninitialized
	}
	// 启动时清理过期/前一日预览缓存（幂等）。
	c.cleanupPreviewOnOpen()
	return nil
}

// Close 释放资源（应用退出）。
func (c *Core) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()
	c.lockInternal()
}

// State 返回当前 VaultState（不含秘密）。
func (c *Core) State() VaultState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vaultStateLocked()
}

func (c *Core) vaultStateLocked() VaultState {
	return VaultState{
		State:           c.state,
		AutoLockMinutes: c.autoLock,
		VaultVersion:    vaultVersion,
		LastError:       c.lastErr,
		SpaceID:         c.spaceID,
		SpaceName:       c.spaceName,
		PasswordHint:    c.spaceHint,
		SoftLocked:      c.softLocked,
	}
}

// Touch 重置空闲计时（由各服务方法入口调用）。
func (c *Core) Touch() { c.locker.touch() }

// Create 建库并解锁（docs/00 §6 A1：≥10 字符 + 强度校验）。
// hint 是必填的密码提示词（1.6）：明文保存于当前空间的 space.json，遗忘密码时可在锁屏查看。
func (c *Core) Create(password, hint string) (VaultState, error) {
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
	c.mu.Lock()
	if c.state == StateUnlocked {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "保险库已解锁")
	}
	if c.state != StateUninitialized {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "保险库已存在，请解锁")
	}
	if err := c.saveSpaceMetaLocked(func(m *spaceMeta) { m.PasswordHint = hint }); err != nil {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "保存密码提示词失败")
	}
	dir := c.spaceDir
	v, err := vault.Create(dir, password)
	if err != nil {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "创建保险库失败")
	}
	st, err := store.Open(filepath.Join(dir, "store.db"), v.StoreKey)
	if err != nil {
		v.Lock()
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "打开本地库失败")
	}
	c.vault = v
	c.st = st
	c.state = StateUnlocked
	c.lastErr = nil
	c.selfID = hex.EncodeToString(crypto.MemberID(v.Identity.Ed25519Pub))
	state := c.vaultStateLocked()
	c.mu.Unlock()

	c.cleanupPreviewOnOpen()
	c.startWorkers()
	c.ensureChannelNetworks()
	c.connectAllChannels()
	c.emitVaultState(state)
	return state, nil
}

// Unlock 解锁已有 vault。
// 空闲自动锁屏（softLocked）仅需校验密码即可回到界面，保留中继连接与会话。
func (c *Core) Unlock(password string) (VaultState, error) {
	c.mu.Lock()
	if c.state == StateUnlocked && !c.softLocked {
		state := c.vaultStateLocked()
		c.mu.Unlock()
		return state, nil
	}
	if c.state == StateUnlocked && c.softLocked {
		dir := c.spaceDir
		c.mu.Unlock()
		if verifyVaultPassword(dir, password) != nil {
			c.mu.Lock()
			c.lastErr = NewAppError(CodeInternal, "密码错误或保险库已损坏")
			state := c.vaultStateLocked()
			c.mu.Unlock()
			c.emitVaultState(state)
			return VaultState{}, c.lastErr
		}
		c.mu.Lock()
		c.softLocked = false
		c.lastErr = nil
		minutes := c.autoLock
		state := c.vaultStateLocked()
		c.mu.Unlock()
		c.locker.start(time.Duration(minutes) * time.Minute)
		c.emitVaultState(state)
		return state, nil
	}
	if c.state == StateUninitialized {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "尚未初始化保险库")
	}
	dir := c.spaceDir
	c.mu.Unlock()

	v, err := vault.Open(dir, password)
	if err != nil {
		c.mu.Lock()
		c.lastErr = NewAppError(CodeInternal, "密码错误或保险库已损坏")
		state := c.vaultStateLocked()
		c.mu.Unlock()
		c.emitVaultState(state)
		return VaultState{}, c.lastErr
	}
	st, err := store.Open(filepath.Join(dir, "store.db"), v.StoreKey)
	if err != nil {
		v.Lock()
		return VaultState{}, NewAppError(CodeInternal, "打开本地库失败")
	}

	c.mu.Lock()
	c.vault = v
	c.st = st
	c.state = StateUnlocked
	c.lastErr = nil
	c.selfID = hex.EncodeToString(crypto.MemberID(v.Identity.Ed25519Pub))
	state := c.vaultStateLocked()
	c.mu.Unlock()

	c.cleanupPreviewOnOpen()
	c.startWorkers()
	c.sweepExpiredBurns()
	c.ensureChannelNetworks()
	c.connectAllChannels()
	c.emitVaultState(state)
	return state, nil
}

// Lock 手动锁定。
func (c *Core) Lock() {
	c.lockInternal()
}

// softLockInternal 空闲自动锁屏：只隐藏界面并停止空闲计时，保持中继连接与消息接收。
func (c *Core) softLockInternal() {
	c.mu.Lock()
	if c.state != StateUnlocked || c.softLocked {
		c.mu.Unlock()
		return
	}
	c.softLocked = true
	c.locker.stop()
	state := c.vaultStateLocked()
	c.mu.Unlock()
	c.emitVaultState(state)
}

func (c *Core) lockInternal() {
	// 锁定/退出/切换空间时清除任务栏注意态（hook 在锁外调用）。
	c.SetAttention(false, 0)
	c.mu.Lock()
	if c.state != StateUnlocked {
		c.mu.Unlock()
		return
	}
	c.state = StateLocked
	c.softLocked = false
	c.locker.stop()
	ob := c.outbox
	c.outbox = nil
	bw := c.burn
	c.burn = nil
	sessions := c.sessions
	c.sessions = map[string]Session{}
	c.joined = map[string]bool{}
	c.rosterSynced = map[string]bool{}
	c.redialing = map[string]bool{}
	c.receipts = map[string]map[string][]string{}
	rosterCancels := c.rosterCancels
	c.rosterCancels = map[string]chan struct{}{}
	st := c.st
	c.st = nil
	v := c.vault
	c.vault = nil
	spaceID := c.spaceID
	c.selfID = ""
	c.presence = map[string]map[string]string{}
	if c.sec != nil {
		c.sec.Clear()
	}
	netID, netName, netChannel, addr := c.networkRelayMetaLocked()
	c.relay = RelayState{State: "disconnected", Addr: addr, Since: c.opts.Now().UnixMilli(), NetworkID: netID, NetworkName: netName, ChannelID: netChannel}
	state := c.vaultStateLocked()
	relay := c.relay
	c.mu.Unlock()

	if ob != nil {
		ob.stop()
	}
	if bw != nil {
		bw.stop()
	}
	for _, cancel := range rosterCancels {
		if cancel != nil {
			close(cancel)
		}
	}
	for _, s := range sessions {
		_ = s.Close()
	}
	if st != nil {
		_ = st.Close()
	}
	if v != nil {
		v.Lock()
	}
	c.closeAllTransfers()
	// 锁定/退出时清空预览明文缓存并停止跨天清理协程。
	c.preview.stop()
	c.preview.purgeSpace(spaceID)
	c.emitVaultState(state)
	c.bus.Emit(EventRelayState, relay)
}

// ChangePassword 用旧密码验证后重新包裹 MasterKey（不重加密数据）。
func (c *Core) ChangePassword(oldPassword, newPassword string) error {
	if err := CheckPassword(newPassword); err != nil {
		return err
	}
	if oldPassword == newPassword {
		return NewAppError(CodeInternal, "新密码不能与原密码相同")
	}
	c.mu.Lock()
	dir := c.spaceDir
	v := c.vault
	c.mu.Unlock()
	if verifyVaultPassword(dir, oldPassword) != nil {
		return NewAppError(CodeInternal, "原密码错误")
	}

	if v != nil {
		if err := v.ChangePassword(newPassword); err != nil {
			return WrapError(err)
		}
		return nil
	}
	// 锁定状态改密：打开临时 Vault 验证后重新包裹，再清零。
	tmp, err := vault.Open(dir, oldPassword)
	if err != nil {
		return NewAppError(CodeInternal, "原密码错误")
	}
	defer tmp.Lock()
	if err := tmp.ChangePassword(newPassword); err != nil {
		return WrapError(err)
	}
	return nil
}

func verifyVaultPassword(dir, password string) error {
	v, err := vault.Open(dir, password)
	if err != nil {
		return err
	}
	v.Lock()
	return nil
}

// SetAutoLock 设置空闲锁定分钟数（只允许 1/5/10/30）。
func (c *Core) SetAutoLock(minutes int) (VaultState, error) {
	allowed := false
	for _, m := range AllowAutoLockMinutes {
		if m == minutes {
			allowed = true
			break
		}
	}
	if !allowed {
		return VaultState{}, NewAppError(CodeInternal, "自动锁定只支持 1/5/10/30 分钟")
	}
	c.mu.Lock()
	c.autoLock = minutes
	state := c.vaultStateLocked()
	c.mu.Unlock()
	_ = c.saveAutoLock(minutes)
	c.locker.setTimeout(time.Duration(minutes) * time.Minute)
	c.emitVaultState(state)
	return state, nil
}

func (c *Core) startWorkers() {
	c.mu.Lock()
	minutes := c.autoLock
	c.mu.Unlock()
	c.locker.start(time.Duration(minutes) * time.Minute)

	c.mu.Lock()
	if c.outbox == nil {
		c.outbox = newOutboxWorker(c)
	}
	ob := c.outbox
	c.mu.Unlock()
	ob.start()
	c.mu.Lock()
	if c.burn == nil {
		c.burn = newBurnWorker(c)
	}
	bw := c.burn
	c.mu.Unlock()
	bw.start()
	c.preview.start()
}

func (c *Core) emitVaultState(state VaultState) {
	c.bus.Emit(EventVaultState, state)
}

type settingsFile struct {
	AutoLockMinutes      int               `json:"autoLockMinutes"`
	ScreenshotProtection bool              `json:"screenshotProtection"`
	DebugCiphertext      bool              `json:"debugCiphertext,omitempty"`
	NotificationsEnabled *bool             `json:"notificationsEnabled,omitempty"`
	AutoReceiveMaxBytes  int64             `json:"autoReceiveMaxBytes,omitempty"`
	Networks             []NetworkProfile  `json:"networks,omitempty"`
	ActiveNetworkID      string            `json:"activeNetworkId,omitempty"`
	Language             string            `json:"language,omitempty"`
	Nickname             string            `json:"nickname,omitempty"`
	ChannelNicknames     map[string]string `json:"channelNicknames,omitempty"`
}

// defaultAutoReceiveMaxBytes 是 PC 端自动接收图片/文件的默认上限（10 MiB）。
const defaultAutoReceiveMaxBytes int64 = 10 << 20

// AutoReceiveMaxBytes 返回当前 PC 端自动接收图片/文件大小上限（字节）。
func (c *Core) AutoReceiveMaxBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.autoReceiveMaxBytes <= 0 {
		return defaultAutoReceiveMaxBytes
	}
	return c.autoReceiveMaxBytes
}

func (c *Core) readSettings() settingsFile {
	b, err := os.ReadFile(c.settingsPath)
	if err != nil {
		return settingsFile{AutoLockMinutes: c.opts.AutoLockMinutes}
	}
	var s settingsFile
	if err := json.Unmarshal(b, &s); err != nil {
		return settingsFile{AutoLockMinutes: c.opts.AutoLockMinutes}
	}
	return s
}

// writeSettings 读取现有设置、应用修改后原子写回（保留未修改字段）。
func (c *Core) writeSettings(patch func(*settingsFile)) error {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	s := c.readSettings()
	patch(&s)
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := c.settingsPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, c.settingsPath)
}

func (c *Core) loadAutoLock() int {
	s := c.readSettings()
	for _, m := range AllowAutoLockMinutes {
		if m == s.AutoLockMinutes {
			return m
		}
	}
	return c.opts.AutoLockMinutes
}

func (c *Core) saveAutoLock(minutes int) error {
	return c.writeSettings(func(s *settingsFile) { s.AutoLockMinutes = minutes })
}

// ---- 会话 ----

// dialChannel 取得（必要时建立）某信道的会话。密钥只在内存中使用。
func (c *Core) dialChannel(channelID string) (Session, error) {
	return c.dialChannelWithProfile(channelID, nil)
}

// dialChannelWithProfile 按指定网络配置建立会话；profile=nil 时使用活动网络或兼容地址。
func (c *Core) dialChannelWithProfile(channelID string, profile *NetworkProfile) (Session, error) {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()

	c.mu.Lock()
	var replaced Session
	if profile == nil {
		if s := c.sessions[channelID]; s != nil {
			if a, ok := s.(interface{ Alive() bool }); !ok || a.Alive() {
				c.mu.Unlock()
				return s, nil
			}
			// 已失效的缓存会话：剔除后重新建连。
			delete(c.sessions, channelID)
			c.mu.Unlock()
			c.stopRosterPoller(channelID)
			c.mu.Lock()
		}
	} else {
		// 切换网络：保留旧会话直到新连接成功，失败时不打断现有连接。
		replaced = c.sessions[channelID]
	}
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return nil, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	ch, err := st.GetChannel(channelID)
	if err != nil {
		c.mu.Unlock()
		return nil, errorf("信道不存在")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		c.mu.Unlock()
		return nil, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	selected := NetworkProfile{}
	if profile != nil {
		selected = *profile
	} else if p, ok := c.boundNetworkForChannelLocked(ch.ID, ch.NetworkID); ok {
		selected = p
	} else if p, ok := c.networkProfileForChannelLocked(channelID); ok {
		selected = p
	}
	addr := c.opts.RelayAddr
	insecure := c.opts.Insecure
	tlsCA := c.opts.TLSCAFile
	serverName := c.opts.ServerName
	if selected.ID != "" {
		addr = selected.address()
		insecure = selected.Insecure
		tlsCA = selected.TLSCAFile
		serverName = selected.ServerName
	}
	channelPK := ch.PK
	joinKey := resolveJoinKey(st, ch, key)
	identity := c.vault.Identity
	// 新会话期开始：收敛标记清零，SAS 回到 waiting 直到握手与 roster 完成。
	c.joined[channelID] = false
	c.rosterSynced[channelID] = false
	c.relay = RelayState{State: "connecting", Addr: addr, Since: c.opts.Now().UnixMilli(), Attempt: c.relay.Attempt + 1,
		NetworkID: selected.ID, NetworkName: selected.Name, ChannelID: channelID}
	connecting := c.relay
	c.mu.Unlock()
	c.bus.Emit(EventRelayState, connecting)

	ctx, cancel := context.WithTimeout(context.Background(), c.opts.DialTimeout)
	defer cancel()
	sess, err := c.opts.Dialer.Dial(ctx, DialConfig{
		Addr:         addr,
		Insecure:     insecure,
		TLSCAFile:    tlsCA,
		ServerName:   serverName,
		ChannelID:    channelID,
		ChannelKey:   key,
		JoinKey:      joinKey,
		Identity:     identity,
		KeyID:        ch.KeyID,
		TerminalType: localTerminalType(),
		Nickname:     c.effectiveNickname(channelID),
		Logger:       c.opts.Logger,
		KeyLookup: func(keyID uint32) []byte {
			k, err := st.GetChannelKey(channelPK, keyID)
			if err != nil {
				return nil
			}
			return k
		},
		OnData: func(senderID string, keyID, kind uint32, msgID []byte, ts int64, targetID, body []byte) {
			c.handleData(channelID, senderID, keyID, kind, msgID, ts, targetID, body)
		},
		OnPresence: func(memberID []byte, status uint32) {
			c.handlePresence(channelID, memberID, status)
		},
		OnRoster: func(roster []RosterMember) {
			c.applyRoster(channelID, roster)
		},
		OnAck: func(msgID []byte, status uint32, detail string) {
			c.handleDeliveryAck(channelID, msgID, status, detail)
		},
		OnError: func(code uint32, msg string) {
			appErr := FromWire(code, msg)
			c.bus.Emit(EventErrorToast, appErr)
		},
	})

	c.mu.Lock()
	if err != nil {
		appErr := wrapDialError(err, addr)
		c.relay = RelayState{State: "backoff", Addr: addr, Since: c.opts.Now().UnixMilli(), Attempt: connecting.Attempt, NextRetryMs: 2000, LastError: appErr,
			NetworkID: selected.ID, NetworkName: selected.Name, ChannelID: channelID}
		failed := c.relay
		c.mu.Unlock()
		c.bus.Emit(EventRelayState, failed)
		return nil, appErr
	}
	c.sessions[channelID] = sess
	c.joined[channelID] = true
	c.relay = RelayState{State: "active", Addr: addr, Since: c.opts.Now().UnixMilli(), Attempt: connecting.Attempt,
		NetworkID: selected.ID, NetworkName: selected.Name, ChannelID: channelID}
	active := c.relay
	c.mu.Unlock()
	c.bus.Emit(EventRelayState, active)
	c.emitSASState(channelID)
	if replaced != nil && replaced != sess {
		_ = replaced.Close()
	}
	c.startRosterPoller(channelID, sess)
	c.watchSession(channelID, sess)
	// 若文件管理器已先于会话创建（离线发送排队），补挂入站文件帧回调。
	c.mu.Lock()
	fileHandler := c.fileHandlers[channelID]
	c.mu.Unlock()
	if fileHandler != nil {
		if fs, ok := sess.(fileSession); ok {
			fs.SetInboundFileDataHandler(fileHandler)
		}
	}
	if _, err := c.distributePendingRotation(channelID, sess); err != nil {
		c.bus.Emit(EventErrorToast, NewAppError(CodeInternal, "密钥轮换分发未完成，将在下次连接重试"))
	}
	return sess, nil
}

// wrapDialError 把底层 gRPC 连接错误转为面向用户的中文提示，
// 避免把英文 rpc error 原文弹到界面；其余错误沿用 WrapError。
func wrapDialError(err error, addr string) *AppError {
	if err == nil {
		return nil
	}
	if appErr := AsAppError(err); appErr != nil {
		return appErr
	}
	text := strings.ToLower(err.Error())
	if status.Code(err) == codes.Unavailable ||
		strings.Contains(text, "connection error") ||
		strings.Contains(text, "error while dialing") ||
		strings.Contains(text, "connectex") ||
		strings.Contains(text, "connection refused") {
		return NewAppError(CodeInternal, "无法连接中继服务器（"+addr+"），请检查服务端是否已启动、地址与端口是否正确")
	}
	return WrapError(err)
}

// resolveJoinKey 取首建信道时的原始信道密钥用于派生命中 join verifier。
// 中继上的 verifier_seed 由首建者提交且不随密钥轮换变化，轮换后重连仍必须用初始钥。
func resolveJoinKey(st *store.Store, ch *store.Channel, current []byte) []byte {
	if raw, err := st.GetMeta(metaJoinKey(ch.ID)); err == nil {
		if id, perr := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32); perr == nil {
			if k, kerr := st.GetChannelKey(ch.PK, uint32(id)); kerr == nil && len(k) == 32 {
				return k
			}
		}
	}
	if id, err := st.FirstChannelKeyID(ch.PK); err == nil {
		_ = st.PutMeta(metaJoinKey(ch.ID), []byte(strconv.FormatUint(uint64(id), 10)))
		if k, kerr := st.GetChannelKey(ch.PK, id); kerr == nil && len(k) == 32 {
			return k
		}
	}
	return current
}

// RelayStatus 返回当前中继状态。
func (c *Core) RelayStatus() RelayState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relay
}

// Reconnect 重新连接全部已配置信道（不局限于当前活动网络）；无在线目标时返回错误。
func (c *Core) Reconnect() error {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()
	channels, err := st.ListChannels()
	if err != nil {
		return WrapError(err)
	}
	if len(channels) == 0 {
		return NewAppError(CodeInternal, "还没有加入任何信道")
	}
	connected := false
	for _, ch := range channels {
		c.dropSession(ch.ID)
		if _, derr := c.dialChannel(ch.ID); derr == nil {
			connected = true
		}
	}
	if !connected {
		return NewAppError(CodeInternal, "没有可连接的信道")
	}
	return nil
}

// connectAllChannels 后台连接全部已绑定的信道/网络（无论当前活动连接/信道），保证全量接收消息。
func (c *Core) connectAllChannels() {
	if c.opts.DisableAutoDial {
		return
	}
	go func() {
		c.mu.Lock()
		ok := c.state == StateUnlocked && c.st != nil
		st := c.st
		c.mu.Unlock()
		if !ok || st == nil {
			return
		}
		list, err := st.ListChannels()
		if err != nil {
			return
		}
		for _, ch := range list {
			_, _ = c.dialChannel(ch.ID)
		}
	}()
}

// handleData 处理入站 Data 帧：只把已解密明文写本地库，再以 DTO 事件通知前端。
// targetID 仅定向单聊/定向控制帧非空（relayclient 已校验 target==self 并用 DMKey 解密）。
func (c *Core) handleData(channelID, senderID string, keyID, kind uint32, msgID []byte, ts int64, targetID, body []byte) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.migrating {
		c.mu.Unlock()
		return
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	switch kind {
	case wire.KindText:
		decoded := body
		if plain, derr := c.decryptChatBody(st, channelID, body); derr == nil {
			decoded = plain
		}
		text, reply, ttl := decodeTextBody(decoded)
		// 收到的消息以本机接收时间作为本地排序/展示时间（不改变发送方 ts）；TTL 锚点同为本机接收时间。
		receivedAt := c.opts.Now().UnixMilli()
		msg := store.Message{
			MsgID: msgID, SenderID: senderID, KeyID: keyID, Kind: kind, TS: ts, LocalTs: receivedAt, Body: body, State: stateReceived,
			TTLSec: ttl, BurnState: store.BurnStateNone,
		}
		if ttl > 0 {
			msg.BurnState = store.BurnStateCounting
			msg.BurnAnchorTS = receivedAt
			msg.BurnAt = receivedAt + int64(ttl)*1000
		}
		inserted, err := st.InsertMessageIfNew(ch.PK, msg)
		if err != nil || !inserted {
			return // 重复帧不重复入库/通知（docs/03 §11）
		}
		if ttl > 0 {
			c.kickBurn()
		}
		c.emitMessageDebug(channelID, uuidString(msgID), senderID, nil, "in", body, ts)
		c.bus.Emit(EventMessageNew, c.messageDTO(ch, msg, selfID, text, reply))
		_ = st.IncrementChannelUnread(ch.PK)
		if updated, uerr := st.GetChannel(channelID); uerr == nil {
			c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *updated))
		}
		c.notifyIncoming(channelID, "", uuidString(msgID))
	case kindDirectText:
		if len(targetID) != 8 || senderID == selfID || len(msgID) != 16 {
			return
		}
		decoded := body
		if plain, derr := c.decryptChatBody(st, channelID, body); derr == nil {
			decoded = plain
		}
		text, reply, ttl := decodeTextBody(decoded)
		receivedAt := c.opts.Now().UnixMilli()
		msg := store.Message{
			MsgID: msgID, SenderID: senderID, PeerID: senderID, KeyID: keyID, Kind: kind, TS: ts, LocalTs: receivedAt, Body: body, State: stateReceived,
			TTLSec: ttl, BurnState: store.BurnStateNone,
		}
		if ttl > 0 {
			msg.BurnState = store.BurnStateCounting
			msg.BurnAnchorTS = receivedAt
			msg.BurnAt = receivedAt + int64(ttl)*1000
		}
		inserted, err := st.InsertMessageIfNew(ch.PK, msg)
		if err != nil || !inserted {
			return
		}
		if ttl > 0 {
			c.kickBurn()
		}
		peer := senderID
		c.emitMessageDebug(channelID, uuidString(msgID), senderID, &peer, "in", body, ts)
		c.bus.Emit(EventMessageNew, c.messageDTO(ch, msg, selfID, text, reply))
		_ = st.IncrementDMUnread(ch.PK, senderID)
		if updated, uerr := st.GetChannel(channelID); uerr == nil {
			c.bus.Emit(EventChannelUpdate, c.channelDTO(st, *updated))
		}
		c.notifyIncoming(channelID, senderID, uuidString(msgID))
	case wire.KindRecall:
		if len(body) < 16 {
			return
		}
		if err := st.UpdateMessageState(ch.PK, body[:16], stateRecalled); err != nil {
			return
		}
		c.bus.Emit(EventMessageState, map[string]any{
			"channelId": channelID,
			"messageId": uuidString(body[:16]),
			"state":     MessageStateRecalled,
			"error":     nil,
		})
	case wire.KindRead:
		if len(body) < 16 {
			return
		}
		var readTS int64
		if len(body) >= 24 {
			readTS = int64(binaryBigEndianUint64(body[16:24]))
		}
		c.bus.Emit(EventReadUpdate, map[string]any{
			"channelId": channelID,
			"memberId":  senderID,
			"messageId": uuidString(body[:16]),
			"ts":        readTS,
		})
	case wire.KindTyping:
		c.bus.Emit(EventTypingUpdate, map[string]any{
			"channelId": channelID,
			"memberId":  senderID,
			"until":     c.opts.Now().Add(5 * time.Second).UnixMilli(),
		})
	case wire.KindRotate:
		c.handleRotation(channelID, senderID, keyID, body)
	default:
		// 文件链路（F1-F4）由文件传输线处理，本轮忽略。
	}
}

func (c *Core) handlePresence(channelID string, memberID []byte, status uint32) {
	if len(memberID) != 8 {
		return
	}
	id := hex.EncodeToString(memberID)
	st := statusName(status)
	c.mu.Lock()
	if c.presence[channelID] == nil {
		c.presence[channelID] = map[string]string{}
	}
	prevStatus := c.presence[channelID][id]
	c.presence[channelID][id] = st
	stStore := c.st
	selfID := c.selfID
	c.mu.Unlock()

	member := Member{ID: id, DisplayName: id, Status: st, Fingerprint: "", TerminalType: wire.TerminalDesktop}
	var ch *store.Channel
	if stStore != nil {
		if got, err := stStore.GetChannel(channelID); err == nil {
			ch = got
			if list, err := stStore.ListMembers(ch.PK); err == nil {
				for _, m := range list {
					if m.MemberID == id {
						member.TerminalType = normalizeTerminalType(m.TerminalType)
						member.Fingerprint = fingerprint(m.PubEd)
						if m.Alias != "" {
							member.DisplayName = m.Alias
						}
						if m.LastSeen > 0 {
							ts := m.LastSeen * 1000
							member.LastSeen = &ts
						}
						member.IsSelf = id == selfID
						member.Trust = trustName(m.Trust)
					}
				}
			}
		}
	}
	if id == selfID {
		if nick := c.effectiveNickname(channelID); nick != "" {
			member.DisplayName = nick
		}
	}
	if member.DisplayName == "" {
		member.DisplayName = shortID(id)
	}
	c.bus.Emit(EventMemberPresence, map[string]any{
		"channelId": channelID,
		"member":    member,
	})
	if ch != nil {
		c.bus.Emit(EventChannelUpdate, c.channelDTO(stStore, *ch))
	}
	// 在线成员缺 Ed25519/X25519 公钥时立即拉取一次 roster 补齐（DM 也需要 PubX）。
	if st == MemberOnline && ch != nil && stStore != nil {
		if m, gerr := stStore.GetMember(ch.PK, id); gerr != nil || len(m.PubEd) != 32 || len(m.PubX) != 32 {
			c.requestRosterOnce(channelID)
		}
	}
	c.emitSASState(channelID)
	if st == MemberOnline && prevStatus != MemberOnline {
		c.wakePendingOutbox(channelID)
	}
}

// wakePendingOutbox 当有成员新上线时，立即唤醒仍处于待发送（attempts=0）的 outbox 条目重发。
func (c *Core) wakePendingOutbox(channelID string) {
	c.mu.Lock()
	st := c.st
	c.mu.Unlock()
	if st == nil {
		return
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return
	}
	_ = st.WakePendingOutbox(ch.PK, c.opts.Now().UnixMilli())
	if ob := c.outboxWorker(); ob != nil {
		ob.kick()
	}
	// 成员上线时同步唤醒排队中的离线附件（queued 状态）立即重发 OFFER。
	c.transferMu.Lock()
	entry := c.transfers[channelID]
	c.transferMu.Unlock()
	if entry != nil && entry.mgr != nil {
		entry.mgr.FlushQueued()
	}
}

// requestRosterOnce 在当前会话上尽力请求一次在线成员快照。
func (c *Core) requestRosterOnce(channelID string) {
	c.mu.Lock()
	sess := c.sessions[channelID]
	c.mu.Unlock()
	rs, ok := sess.(RosterSession)
	if !ok {
		return
	}
	go func() { _ = rs.RequestRoster() }()
}

func statusName(status uint32) string {
	switch status {
	case wire.PresenceOnline:
		return MemberOnline
	case wire.PresenceAway:
		return MemberAway
	default:
		return MemberOffline
	}
}

// presenceOf 返回某成员在当前内存中的在线状态。
func (c *Core) presenceOf(channelID, memberID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m := c.presence[channelID]; m != nil {
		if s, ok := m[memberID]; ok {
			return s
		}
	}
	return MemberOffline
}

func (c *Core) selfMemberID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.selfID
}

func binaryBigEndianUint64(b []byte) uint64 {
	var v uint64
	for i := 0; i < 8; i++ {
		v = v<<8 | uint64(b[i])
	}
	return v
}
