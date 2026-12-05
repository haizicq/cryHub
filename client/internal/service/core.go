package service

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/client/internal/vault"
	"cryhub/shared/crypto"
	"cryhub/shared/wire"
)

const (
	defaultAutoLockMinutes = 10
	defaultOutboxInterval  = 500 * time.Millisecond
	defaultDialTimeout     = 8 * time.Second
	defaultMaxAttempts     = 8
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
	// MaxOutboxAttempts 是单条消息最大重发次数。
	MaxOutboxAttempts int
	// DialTimeout 是单次建连超时。
	DialTimeout time.Duration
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
	if o.MaxOutboxAttempts <= 0 {
		o.MaxOutboxAttempts = defaultMaxAttempts
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = defaultDialTimeout
	}
	return o
}

// Core 是服务层的共享内核：持有 vault / store / 会话 / 事件 / 计时器。
// 所有写操作串行化（docs/09 §2：Go 侧串行化写）。
type Core struct {
	opts Options
	bus  *Bus

	mu       sync.Mutex
	dialMu   sync.Mutex
	state    string
	vault    *vault.Vault
	st       *store.Store
	lastErr  *AppError
	autoLock int
	selfID   string // 16 hex
	relay    RelayState
	presence map[string]map[string]string // channelID → memberID(hex) → status
	sessions map[string]Session
	sec      *security.Registry // SAS 核对状态（仅内存，锁定即清空）

	locker       *autoLocker
	outbox       *outboxWorker
	settingsPath string
	closed       bool
}

// New 创建 Core（不触碰磁盘，需再调用 Init）。
func New(opts Options) *Core {
	opts = opts.withDefaults()
	c := &Core{
		opts:     opts,
		bus:      opts.Bus,
		state:    StateUninitialized,
		autoLock: opts.AutoLockMinutes,
		presence: map[string]map[string]string{},
		sessions: map[string]Session{},
		sec:      security.NewRegistry(opts.Now),
		relay: RelayState{
			State: "disconnected",
			Addr:  opts.RelayAddr,
			Since: opts.Now().UnixMilli(),
		},
		settingsPath: filepath.Join(opts.Dir, "settings.json"),
	}
	c.locker = newAutoLocker(func() { c.lockInternal() })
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
	c.autoLock = c.loadAutoLock()
	if _, err := os.Stat(filepath.Join(c.opts.Dir, vault.FileName)); err == nil {
		c.state = StateLocked
	} else {
		c.state = StateUninitialized
	}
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
	}
}

// Touch 重置空闲计时（由各服务方法入口调用）。
func (c *Core) Touch() { c.locker.touch() }

// Create 建库并解锁（docs/00 §6 A1：≥10 字符 + 强度校验）。
func (c *Core) Create(password string) (VaultState, error) {
	if err := CheckPassword(password); err != nil {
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
	v, err := vault.Create(c.opts.Dir, password)
	if err != nil {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "创建保险库失败")
	}
	st, err := store.Open(filepath.Join(c.opts.Dir, "store.db"), v.StoreKey)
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

	c.startWorkers()
	c.emitVaultState(state)
	return state, nil
}

// Unlock 解锁已有 vault。
func (c *Core) Unlock(password string) (VaultState, error) {
	c.mu.Lock()
	if c.state == StateUnlocked {
		state := c.vaultStateLocked()
		c.mu.Unlock()
		return state, nil
	}
	if c.state == StateUninitialized {
		c.mu.Unlock()
		return VaultState{}, NewAppError(CodeInternal, "尚未初始化保险库")
	}
	dir := c.opts.Dir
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

	c.startWorkers()
	c.emitVaultState(state)
	return state, nil
}

// Lock 手动锁定。
func (c *Core) Lock() {
	c.lockInternal()
}

func (c *Core) lockInternal() {
	c.mu.Lock()
	if c.state != StateUnlocked {
		c.mu.Unlock()
		return
	}
	c.state = StateLocked
	c.locker.stop()
	ob := c.outbox
	c.outbox = nil
	sessions := c.sessions
	c.sessions = map[string]Session{}
	st := c.st
	c.st = nil
	v := c.vault
	c.vault = nil
	c.selfID = ""
	c.presence = map[string]map[string]string{}
	if c.sec != nil {
		c.sec.Clear()
	}
	c.relay = RelayState{State: "disconnected", Addr: c.opts.RelayAddr, Since: c.opts.Now().UnixMilli()}
	state := c.vaultStateLocked()
	relay := c.relay
	c.mu.Unlock()

	if ob != nil {
		ob.stop()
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
	if verifyVaultPassword(c.opts.Dir, oldPassword) != nil {
		return NewAppError(CodeInternal, "原密码错误")
	}

	c.mu.Lock()
	v := c.vault
	c.mu.Unlock()
	if v != nil {
		if err := v.ChangePassword(newPassword); err != nil {
			return WrapError(err)
		}
		return nil
	}
	// 锁定状态改密：打开临时 Vault 验证后重新包裹，再清零。
	tmp, err := vault.Open(c.opts.Dir, oldPassword)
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
}

func (c *Core) emitVaultState(state VaultState) {
	c.bus.Emit(EventVaultState, state)
}

type settingsFile struct {
	AutoLockMinutes int `json:"autoLockMinutes"`
}

func (c *Core) loadAutoLock() int {
	b, err := os.ReadFile(c.settingsPath)
	if err != nil {
		return c.opts.AutoLockMinutes
	}
	var s settingsFile
	if err := json.Unmarshal(b, &s); err != nil {
		return c.opts.AutoLockMinutes
	}
	for _, m := range AllowAutoLockMinutes {
		if m == s.AutoLockMinutes {
			return m
		}
	}
	return c.opts.AutoLockMinutes
}

func (c *Core) saveAutoLock(minutes int) error {
	b, err := json.Marshal(settingsFile{AutoLockMinutes: minutes})
	if err != nil {
		return err
	}
	return os.WriteFile(c.settingsPath, b, 0o600)
}

// ---- 会话 ----

// dialChannel 取得（必要时建立）某信道的会话。密钥只在内存中使用。
func (c *Core) dialChannel(channelID string) (Session, error) {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()

	c.mu.Lock()
	if s := c.sessions[channelID]; s != nil {
		c.mu.Unlock()
		return s, nil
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
	channelPK := ch.PK
	identity := c.vault.Identity
	addr := c.opts.RelayAddr
	c.relay = RelayState{State: "connecting", Addr: addr, Since: c.opts.Now().UnixMilli(), Attempt: c.relay.Attempt + 1}
	connecting := c.relay
	c.mu.Unlock()
	c.bus.Emit(EventRelayState, connecting)

	ctx, cancel := context.WithTimeout(context.Background(), c.opts.DialTimeout)
	defer cancel()
	sess, err := c.opts.Dialer.Dial(ctx, DialConfig{
		Addr:       addr,
		Insecure:   c.opts.Insecure,
		TLSCAFile:  c.opts.TLSCAFile,
		ServerName: c.opts.ServerName,
		ChannelID:  channelID,
		ChannelKey: key,
		Identity:   identity,
		KeyID:      ch.KeyID,
		KeyLookup: func(keyID uint32) []byte {
			k, err := st.GetChannelKey(channelPK, keyID)
			if err != nil {
				return nil
			}
			return k
		},
		OnData: func(senderID string, keyID, kind uint32, msgID []byte, ts int64, body []byte) {
			c.handleData(channelID, senderID, keyID, kind, msgID, ts, body)
		},
		OnPresence: func(memberID []byte, status uint32) {
			c.handlePresence(channelID, memberID, status)
		},
		OnError: func(code uint32, msg string) {
			appErr := FromWire(code, msg)
			c.bus.Emit(EventErrorToast, appErr)
		},
	})

	c.mu.Lock()
	if err != nil {
		c.relay = RelayState{State: "backoff", Addr: addr, Since: c.opts.Now().UnixMilli(), Attempt: connecting.Attempt, NextRetryMs: 2000, LastError: WrapError(err)}
		failed := c.relay
		c.mu.Unlock()
		c.bus.Emit(EventRelayState, failed)
		return nil, WrapError(err)
	}
	c.sessions[channelID] = sess
	c.relay = RelayState{State: "active", Addr: addr, Since: c.opts.Now().UnixMilli(), Attempt: connecting.Attempt}
	active := c.relay
	c.mu.Unlock()
	c.bus.Emit(EventRelayState, active)
	if _, err := c.distributePendingRotation(channelID, sess); err != nil {
		c.bus.Emit(EventErrorToast, NewAppError(CodeInternal, "密钥轮换分发未完成，将在下次连接重试"))
	}
	return sess, nil
}

// RelayStatus 返回当前中继状态。
func (c *Core) RelayStatus() RelayState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relay
}

// Reconnect 重连所有已入会话或首个信道。
func (c *Core) Reconnect() error {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	var current []string
	for id := range c.sessions {
		current = append(current, id)
	}
	channels, err := c.st.ListChannels()
	c.mu.Unlock()
	if err != nil {
		return WrapError(err)
	}
	if len(current) == 0 {
		if len(channels) == 0 {
			return NewAppError(CodeInternal, "还没有加入任何信道")
		}
		current = []string{channels[0].ID}
	}
	for _, id := range current {
		c.mu.Lock()
		if s := c.sessions[id]; s != nil {
			delete(c.sessions, id)
			c.mu.Unlock()
			_ = s.Close()
		} else {
			c.mu.Unlock()
		}
		if _, err := c.dialChannel(id); err != nil {
			return WrapError(err)
		}
	}
	return nil
}

// handleData 处理入站 Data 帧：只把已解密明文写本地库，再以 DTO 事件通知前端。
func (c *Core) handleData(channelID, senderID string, keyID, kind uint32, msgID []byte, ts int64, body []byte) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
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
		text, reply := decodeTextBody(body)
		if err := st.InsertMessage(ch.PK, store.Message{
			MsgID: msgID, SenderID: senderID, KeyID: keyID, Kind: kind, TS: ts, Body: body, State: stateReceived,
		}); err != nil {
			return
		}
		c.bus.Emit(EventMessageNew, c.messageDTO(ch, store.Message{
			MsgID: msgID, SenderID: senderID, KeyID: keyID, Kind: kind, TS: ts, Body: body, State: stateReceived,
		}, selfID, text, reply))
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
	id := hex.EncodeToString(memberID)
	st := statusName(status)
	c.mu.Lock()
	if c.presence[channelID] == nil {
		c.presence[channelID] = map[string]string{}
	}
	c.presence[channelID][id] = st
	c.mu.Unlock()

	member := Member{ID: id, DisplayName: id, Status: st, Fingerprint: ""}
	c.mu.Lock()
	stStore := c.st
	selfID := c.selfID
	c.mu.Unlock()
	if stStore != nil {
		c.mu.Lock()
		ch, err := stStore.GetChannel(channelID)
		c.mu.Unlock()
		if err == nil {
			if list, err := stStore.ListMembers(ch.PK); err == nil {
				for _, m := range list {
					if m.MemberID == id {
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
	c.bus.Emit(EventMemberPresence, map[string]any{
		"channelId": channelID,
		"member":    member,
	})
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
