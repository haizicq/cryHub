package service

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"cryhub/client/internal/security"
	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

// Channels 实现 docs/09 §2 的 ChannelApi。
type Channels struct {
	core *Core
}

// NewChannels 构造信道服务。
func NewChannels(core *Core) *Channels { return &Channels{core: core} }

// List 返回本地全部信道（含在线数、最近一条消息预览）。
func (s *Channels) List() ([]Channel, error) {
	c := s.core
	c.Touch()
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return []Channel{}, nil
	}
	st := c.st
	c.mu.Unlock()

	list, err := st.ListChannels()
	if err != nil {
		return nil, WrapError(err)
	}
	out := make([]Channel, 0, len(list))
	for _, ch := range list {
		out = append(out, c.channelDTO(st, ch))
	}
	return out, nil
}

// Create 创建信道并绑定默认/活动网络（兼容旧调用；界面新增信道使用 CreateWithNetwork 选择已有网络）。
func (s *Channels) Create(name string) (Channel, error) {
	network, err := s.core.defaultNetworkForNewChannel()
	if err != nil {
		return Channel{}, err
	}
	return s.createChannel(name, network.ID)
}

// CreateWithNetwork 创建信道并绑定已有网络；每个信道必须依赖一个网络。
func (s *Channels) CreateWithNetwork(name, networkID string) (Channel, error) {
	return s.createChannel(name, networkID)
}

// CreateWithOptions 在新建信道时可预先提交聊天 RSA 密钥对与初始水印开关。
// 未提供密钥时仍自动生成；水印开关随信道持久化并随邀请包导出，使所有成员保持一致。
func (s *Channels) CreateWithOptions(name, networkID, chatPrivatePEM, chatPublicPEM string, watermarkEnabled bool) (Channel, error) {
	return s.createChannelWithOptions(name, networkID, chatPrivatePEM, chatPublicPEM, watermarkEnabled)
}

// ChannelRSAKeys 是新建信道窗口预览/重随机的聊天 RSA 密钥对。
type ChannelRSAKeys struct {
	PrivateKeyPEM string `json:"privateKeyPem"`
	PublicKeyPEM  string `json:"publicKeyPem"`
}

// GenerateChatRSAKeys 生成一对新的聊天 RSA 密钥（仅返回给新建信道窗口，不落盘）。
func (s *Channels) GenerateChatRSAKeys() (ChannelRSAKeys, error) {
	s.core.Touch()
	priv, pub, err := crypto.GenerateChatRSAKeyPair()
	if err != nil {
		return ChannelRSAKeys{}, WrapError(err)
	}
	return ChannelRSAKeys{PrivateKeyPEM: priv, PublicKeyPEM: pub}, nil
}

func (s *Channels) createChannel(name, networkID string) (Channel, error) {
	return s.createChannelWithOptions(name, networkID, "", "", true)
}

func (s *Channels) createChannelWithOptions(name, networkID, chatPrivatePEM, chatPublicPEM string, watermarkEnabled bool) (Channel, error) {
	c := s.core
	c.Touch()
	name = strings.TrimSpace(name)
	if err := validateChannelName(name); err != nil {
		return Channel{}, err
	}
	chatPrivatePEM = strings.TrimSpace(chatPrivatePEM)
	chatPublicPEM = strings.TrimSpace(chatPublicPEM)
	if (chatPrivatePEM == "") != (chatPublicPEM == "") {
		return Channel{}, NewAppError(CodeChannelInvalid, "聊天 RSA 密钥对不完整")
	}
	if chatPrivatePEM != "" {
		if _, err := crypto.ParseRSAPrivateKeyPEM(chatPrivatePEM); err != nil {
			return Channel{}, NewAppError(CodeChannelInvalid, "聊天 RSA 私钥无效")
		}
		if _, err := crypto.ParseRSAPublicKeyPEM(chatPublicPEM); err != nil {
			return Channel{}, NewAppError(CodeChannelInvalid, "聊天 RSA 公钥无效")
		}
	}
	networkID = strings.TrimSpace(networkID)
	if networkID == "" {
		return Channel{}, NewAppError(CodeInternal, "请选择要绑定的网络")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if _, ok := c.findNetworkLocked(networkID); !ok {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "网络配置不存在，请先新增网络")
	} else if profile, _ := c.findNetworkLocked(networkID); profile.Private {
		owner := profile.OwnerFingerprint
		selfFP := ""
		if c.vault != nil {
			selfFP = fingerprint(c.vault.Identity.Ed25519Pub)
		}
		if owner != "" && owner != selfFP {
			c.mu.Unlock()
			return Channel{}, NewAppError(CodeChannelInvalid, "私密连接仅创建者可新建信道")
		}
	}
	st := c.st
	ident := c.vault.Identity
	selfID := c.selfID
	c.mu.Unlock()

	key, err := crypto.NewChannelKey()
	if err != nil {
		return Channel{}, WrapError(err)
	}
	channelID := crypto.ChannelID(key)
	keyID := crypto.KeyID(key)
	pk, err := st.PutChannel(store.Channel{ID: channelID, Name: name, Role: 1, KeyID: keyID, NetworkID: networkID})
	if err != nil {
		return Channel{}, WrapError(err)
	}
	if err := st.PutChannelKey(pk, keyID, key); err != nil {
		return Channel{}, WrapError(err)
	}
	_ = st.PutMeta(metaJoinKey(channelID), []byte(fmt.Sprintf("%d", keyID)))
	// 记录创建者（公开 memberID），供接收端校验 ROTATE 只能由 Owner 发起。
	storeOwner(st, channelID, selfID)
	// 每个信道使用新建窗口提交的聊天 RSA 密钥对；未提交时自动生成。
	if chatPrivatePEM != "" {
		if err := c.storeChannelChatKeys(st, channelID, chatPrivatePEM, chatPublicPEM); err != nil {
			_ = st.DeleteChannel(channelID)
			return Channel{}, err
		}
	} else if _, _, err := c.channelChatKeys(st, channelID); err != nil {
		_ = st.DeleteChannel(channelID)
		return Channel{}, err
	}
	// 水印开关在新建时确定；开启为默认策略（无需写 meta），关闭时显式持久化，并由邀请导出携带。
	if !watermarkEnabled {
		if err := st.PutMeta(watermarkMetaKey(channelID), []byte("0")); err != nil {
			_ = st.DeleteChannel(channelID)
			return Channel{}, WrapError(err)
		}
	}
	if ident != nil {
		_ = st.PutMember(pk, store.Member{
			MemberID:     selfID,
			PubEd:        ident.Ed25519Pub,
			PubX:         ident.X25519Pub,
			FirstSeen:    time.Now().Unix(),
			TerminalType: localTerminalType(),
		})
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st != st {
		c.mu.Unlock()
		_ = st.DeleteChannel(channelID)
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if err := c.saveNetworksLocked(c.networks, networkID); err != nil {
		c.mu.Unlock()
		_ = st.DeleteChannel(channelID)
		return Channel{}, WrapError(err)
	}
	c.activeNetwork = networkID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, WrapError(err)
	}
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	c.kickDial(channelID)
	return dto, nil
}

// ExportInvite 导出当前密钥版本的邀请（链接与 .cryhub 文件同源）。
func (s *Channels) ExportInvite(channelID string) (InviteExport, error) {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return InviteExport{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return InviteExport{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	ident := c.vault.Identity
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return InviteExport{}, errorf("信道不存在")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil {
		return InviteExport{}, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}
	profile, err := c.ensureChannelNetwork(channelID)
	if err != nil {
		return InviteExport{}, err
	}
	profile.ChannelID = ""
	relayAddr := profile.address()
	if strings.TrimSpace(relayAddr) == "" {
		return InviteExport{}, NewAppError(CodeInternal, "中继地址未配置，无法导出邀请")
	}
	chatPriv, chatPub, err := c.channelChatKeys(st, ch.ID)
	if err != nil {
		return InviteExport{}, err
	}
	exp := c.opts.Now().Add(24 * time.Hour).Unix()
	bundle := channelExportBundle{
		Version:   channelBundleVersion,
		ExpiresAt: exp,
		RelayAddr: relayAddr,
		Network:   profile,
		Channel: channelExportChannel{
			ID:               ch.ID,
			Name:             ch.Name,
			KeyID:            fmt.Sprintf("%08x", ch.KeyID),
			ChannelKey:       key,
			OwnerFingerprint: fingerprint(ident.Ed25519Pub),
			Watermark:        &channelWatermarkSetting{Enabled: boolPtr(c.channelWatermarkEnabled(st, ch.ID))},
		},
		ChatKeys: channelChatKeys{PrivateKey: chatPriv, PublicKey: chatPub},
	}
	sealed, err := sealChannelBundle(bundle)
	if err != nil {
		return InviteExport{}, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	link := inviteLinkPrefix + sealed
	expMS := exp * 1000
	return InviteExport{
		ChannelID:        ch.ID,
		RelayAddr:        relayAddr,
		Link:             link,
		File:             sealed,
		ExpiresAt:        &expMS,
		OwnerFingerprint: bundle.Channel.OwnerFingerprint,
		Network:          profile,
	}, nil
}

func (c *Core) relayAddrForChannel(channelID string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if profile, ok := c.networkProfileForChannelLocked(channelID); ok {
		return profile.address()
	}
	return c.opts.RelayAddr
}

// ExportInviteFile 导出邀请并写入指定文件（.cryhub 内容）；返回本次导出结果供界面同步展示。
func (s *Channels) ExportInviteFile(channelID, destPath string) (InviteExport, error) {
	destPath = strings.TrimSpace(destPath)
	if destPath == "" {
		return InviteExport{}, NewAppError(CodeInternal, "保存路径为空")
	}
	exp, err := s.ExportInvite(channelID)
	if err != nil {
		return InviteExport{}, err
	}
	if err := os.WriteFile(destPath, []byte(exp.File), 0o600); err != nil {
		return InviteExport{}, NewAppError(CodeInternal, "保存邀请文件失败，请检查保存路径")
	}
	return exp, nil
}

// kickDial 异步确保信道与中继建连（不阻塞 Create/ImportInvite 返回）。
func (c *Core) kickDial(channelID string) {
	if c.opts.DisableAutoDial {
		return
	}
	go func() {
		c.mu.Lock()
		unlocked := c.state == StateUnlocked && c.st != nil
		c.mu.Unlock()
		if !unlocked {
			return
		}
		_, _ = c.dialChannel(channelID)
	}()
}

// networkInputFromInvite 从旧版邀请中还原网络配置；旧版邀请无 network 字段时退回 relay 地址与本地参数。
func (c *Core) networkInputFromInvite(inv crypto.Invite) NetworkProfileInput {
	name := "邀请网络"
	if len(inv.ChannelID) >= 4 {
		name = "邀请网络 " + inv.ChannelID[len(inv.ChannelID)-4:]
	}
	host, port := parseRelayHostPort(inv.RelayAddr)
	insecure := c.opts.Insecure
	ca := strings.TrimSpace(c.opts.TLSCAFile)
	serverName := strings.TrimSpace(c.opts.ServerName)
	if inv.Network != nil {
		if strings.TrimSpace(inv.Network.Name) != "" {
			name = strings.TrimSpace(inv.Network.Name)
		}
		host = inv.Network.Host
		port = inv.Network.Port
		insecure = inv.Network.Insecure
		serverName = inv.Network.ServerName
		ca = strings.TrimSpace(inv.Network.TLSCAFile)
	}
	if !insecure && ca == "" {
		insecure = true
	}
	return NetworkProfileInput{
		Name:       name,
		Host:       host,
		Port:       port,
		ChannelID:  inv.ChannelID,
		Insecure:   insecure,
		ServerName: serverName,
		TLSCAFile:  ca,
	}
}

// ImportInvite 导入邀请（软件固定 RSA 公钥解密导出字符串），分别校验并建立网络与信道。
func (s *Channels) ImportInvite(invite string) (Channel, error) {
	c := s.core
	c.Touch()
	invite = strings.TrimSpace(invite)
	if invite == "" {
		return Channel{}, NewAppError(CodeChannelInvalid, "邀请内容为空")
	}
	bundle, bundleErr := c.openChannelBundle(invite)
	if bundleErr != nil {
		// 水印字段非法属于明确拒绝，不能回退按旧格式解析。
		if appErr := AsAppError(bundleErr); appErr != nil && appErr.Message == "邀请中的水印设置无效" {
			return Channel{}, appErr
		}
		// 兼容升级前的旧邀请格式（明文 crypto.Invite）。
		bundle, bundleErr = c.legacyInviteBundle(invite)
		if bundleErr != nil {
			return Channel{}, bundleErr
		}
	}

	channelID := strings.ToUpper(bundle.Channel.ID)
	channelKey := bundle.Channel.ChannelKey
	keyID := crypto.KeyID(channelKey)

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	ident := c.vault.Identity
	selfID := c.selfID
	c.mu.Unlock()

	if _, appErr := normalizeNetworkProfile(NetworkProfileInput{
		Name: bundle.Network.Name, Host: bundle.Network.Host, Port: bundle.Network.Port, WSPort: bundle.Network.WSPort,
		ChannelID: "", Insecure: bundle.Network.Insecure, ServerName: bundle.Network.ServerName, TLSCAFile: bundle.Network.TLSCAFile,
		Private: bundle.Network.Private, OwnerFingerprint: bundle.Network.OwnerFingerprint,
	}, c.opts.Now()); appErr != nil {
		return Channel{}, NewAppError(CodeChannelInvalid, "邀请中的网络配置无效")
	}
	exists, err := st.HasChannel(channelID)
	if err != nil {
		return Channel{}, WrapError(err)
	}
	if exists {
		ch, cerr := st.GetChannel(channelID)
		if cerr != nil {
			return Channel{}, WrapError(cerr)
		}
		stored, kerr := st.GetChannelKey(ch.PK, keyID)
		if kerr == nil && bytes.Equal(stored, channelKey) {
			return Channel{}, NewAppError(CodeAlreadyJoined, "已经加入该信道")
		}
		// 同一 channelID 但密钥不一致：绝不覆盖本地信道/密钥。
		return Channel{}, NewAppError(CodeChannelInvalid, "邀请密钥与本地信道不一致")
	}

	profile, err := c.importChannelNetwork(bundle.Network)
	if err != nil {
		return Channel{}, err
	}
	name := strings.TrimSpace(bundle.Channel.Name)
	if name == "" {
		name = "邀请信道 " + channelID[len(channelID)-4:]
	}
	pk, err := st.PutChannel(store.Channel{ID: channelID, Name: name, Role: 0, KeyID: keyID, NetworkID: profile.ID})
	if err != nil {
		return Channel{}, WrapError(err)
	}
	if err := st.PutChannelKey(pk, keyID, channelKey); err != nil {
		return Channel{}, WrapError(err)
	}
	_ = st.PutMeta(metaJoinKey(channelID), []byte(fmt.Sprintf("%d", keyID)))
	// 保存邀请中交换的信道独立聊天 RSA 密钥对。
	if err := c.storeChannelChatKeys(st, channelID, bundle.ChatKeys.PrivateKey, bundle.ChatKeys.PublicKey); err != nil {
		return Channel{}, err
	}
	if bundle.Channel.OwnerFingerprint != "" {
		_ = st.PutMeta(metaOwnerFP(channelID), []byte(bundle.Channel.OwnerFingerprint))
	}
	// 邀请携带水印开关（可选字段）：新包显式写入，旧包/缺省不写（读取时缺省 true）。
	if bundle.Channel.Watermark != nil && bundle.Channel.Watermark.Enabled != nil {
		val := "0"
		if *bundle.Channel.Watermark.Enabled {
			val = "1"
		}
		if err := st.PutMeta(watermarkMetaKey(channelID), []byte(val)); err != nil {
			return Channel{}, WrapError(err)
		}
	}
	if ident != nil {
		_ = st.PutMember(pk, store.Member{
			MemberID:     selfID,
			PubEd:        ident.Ed25519Pub,
			PubX:         ident.X25519Pub,
			FirstSeen:    time.Now().Unix(),
			TerminalType: localTerminalType(),
		})
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, WrapError(err)
	}
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	c.kickDial(channelID)
	return dto, nil
}

// legacyInviteBundle 把旧版 crypto.Invite 链接/文件转换为导入包（聊天 RSA 密钥缺失时现生成）。
func (c *Core) legacyInviteBundle(invite string) (*channelExportBundle, error) {
	var (
		inv crypto.Invite
		err error
	)
	if strings.HasPrefix(invite, "cryhub://invite/") {
		inv, err = crypto.DecodeInviteLink(invite)
	} else {
		inv, err = crypto.ParseInviteFile([]byte(invite))
	}
	if err != nil || inv.Validate() != nil {
		return nil, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	networkInput := c.networkInputFromInvite(inv)
	networkInput.ChannelID = ""
	profile, appErr := normalizeNetworkProfile(networkInput, c.opts.Now())
	if appErr != nil {
		return nil, NewAppError(CodeChannelInvalid, "邀请中的网络配置无效")
	}
	chatPriv, chatPub, gerr := crypto.GenerateChatRSAKeyPair()
	if gerr != nil {
		return nil, WrapError(gerr)
	}
	channelID := strings.ToUpper(inv.ChannelID)
	return &channelExportBundle{
		Version:   channelBundleVersion,
		ExpiresAt: inv.ExpiresAt,
		RelayAddr: inv.RelayAddr,
		Network:   profile,
		Channel: channelExportChannel{
			ID: channelID, Name: "邀请信道 " + channelID[len(channelID)-4:], KeyID: fmt.Sprintf("%08x", crypto.KeyID(inv.ChannelKey)),
			ChannelKey: inv.ChannelKey, OwnerFingerprint: inv.OwnerFingerprint,
		},
		ChatKeys: channelChatKeys{PrivateKey: chatPriv, PublicKey: chatPub},
	}, nil
}

// Leave 退出信道并删除全部本地数据（消息、密钥、成员、outbox），随后 VACUUM。
func (s *Channels) Leave(channelID string) error {
	c := s.core
	c.Touch()
	if !wire.ValidChannelID(channelID) {
		return NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	sess := c.sessions[channelID]
	delete(c.sessions, channelID)
	delete(c.presence, channelID)
	delete(c.joined, channelID)
	delete(c.rosterSynced, channelID)
	c.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	c.stopRosterPoller(channelID)
	c.dropTransferManager(channelID)
	if err := st.DeleteChannel(channelID); err != nil {
		return WrapError(err)
	}
	_ = st.Vacuum()
	c.bus.Emit(EventChannelRemoved, map[string]any{"channelId": channelID, "reason": "left"})
	return nil
}

// Members 返回信道成员列表（含在线状态与指纹）。
func (s *Channels) Members(channelID string) ([]Member, error) {
	c := s.core
	c.Touch()
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return []Member{}, nil
	}
	st := c.st
	selfID := c.selfID
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return nil, errorf("信道不存在")
	}
	list, err := st.ListMembers(ch.PK)
	if err != nil {
		return nil, WrapError(err)
	}
	out := make([]Member, 0, len(list))
	for _, m := range list {
		dto := Member{
			ID:           m.MemberID,
			Fingerprint:  fingerprint(m.PubEd),
			DisplayName:  m.Alias,
			Status:       c.presenceOf(channelID, m.MemberID),
			IsSelf:       m.MemberID == selfID,
			Trust:        trustName(m.Trust),
			KeyChanged:   m.Trust == 2,
			TerminalType: normalizeTerminalType(m.TerminalType),
		}
		if dto.IsSelf {
			if nick := c.effectiveNickname(channelID); nick != "" {
				dto.DisplayName = nick
			}
		}
		if dto.DisplayName == "" {
			dto.DisplayName = shortID(m.MemberID)
		}
		if m.LastSeen > 0 {
			ts := m.LastSeen * 1000
			dto.LastSeen = &ts
		}
		dto.Unread = st.DMUnread(ch.PK, m.MemberID)
		out = append(out, dto)
	}
	return out, nil
}

// Rename 修改信道名称（名称仍以密文落库）。
func (s *Channels) Rename(channelID, name string) (Channel, error) {
	c := s.core
	c.Touch()
	name = strings.TrimSpace(name)
	if err := validateChannelName(name); err != nil {
		return Channel{}, err
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()

	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, errorf("信道不存在")
	}
	ch.Name = name
	if _, err := st.PutChannel(*ch); err != nil {
		return Channel{}, WrapError(err)
	}
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	return dto, nil
}

// RotateKey 手动轮换信道密钥（Owner 一键）：新密钥落库、旧版本保留供历史解密，
// 并按剩余成员逐个 SealedBox 单播新钥（docs/02 §7.2）。
func (s *Channels) RotateKey(channelID string) (Channel, error) {
	s.core.Touch()
	if !wire.ValidChannelID(channelID) {
		return Channel{}, NewAppError(CodeChannelInvalid, "信道 ID 无效")
	}
	dto, _, err := s.core.rotateChannelKey(channelID, security.RotateManual)
	if err != nil {
		return Channel{}, err
	}
	return dto, nil
}

// channelDTO 把本地行转为契约 DTO（不包含任何密钥/密文）。
func (c *Core) channelDTO(st *store.Store, ch store.Channel) Channel {
	memberCount, _ := st.CountMembers(ch.PK)
	relayAddr := c.opts.RelayAddr
	networkID := ""
	networkName := ""
	online := 0
	c.mu.Lock()
	selfID := c.selfID
	if profile, ok := c.boundNetworkForChannelLocked(ch.ID, ch.NetworkID); ok {
		relayAddr = profile.address()
		networkID = profile.ID
		networkName = profile.Name
	} else if profile, ok := c.networkProfileForChannelLocked(ch.ID); ok {
		relayAddr = profile.address()
		networkID = profile.ID
		networkName = profile.Name
	}
	for _, status := range c.presence[ch.ID] {
		if status == MemberOnline {
			online++
		}
	}
	c.mu.Unlock()
	dto := Channel{
		ID:               ch.ID,
		Name:             ch.Name,
		Role:             roleName(ch.Role),
		KeyID:            fmt.Sprintf("%08x", ch.KeyID),
		MemberCount:      memberCount,
		OnlineCount:      online,
		Unread:           ch.Unread,
		DMUnread:         st.TotalDMUnread(ch.PK),
		Muted:            ch.Muted,
		Archived:         false,
		RelayAddr:        relayAddr,
		NetworkID:        networkID,
		NetworkName:      networkName,
		CreatedAt:        ch.CreatedAt * 1000,
		LastActiveAt:     ch.LastActiveAt * 1000,
		WatermarkEnabled: c.channelWatermarkEnabled(st, ch.ID),
		WatermarkCode:    c.channelWatermarkCode(st, &ch, selfID),
	}
	if list, err := st.ListMessages(ch.PK, 1); err == nil && len(list) > 0 {
		var textPtr *string
		if list[0].Kind == wire.KindText && list[0].BurnState != store.BurnStateBurned {
			body := list[0].Body
			if decoded, derr := c.decryptChatBody(st, ch.ID, body); derr == nil {
				body = decoded
			}
			text, _, _ := decodeTextBody(body)
			textPtr = &text
		}
		dto.LastMessage = &MessagePreview{
			ID:       uuidString(list[0].MsgID),
			SenderID: list[0].SenderID,
			Kind:     int(list[0].Kind),
			Text:     textPtr,
			TS:       list[0].TS,
		}
	}
	return dto
}

func validateChannelName(name string) *AppError {
	if name == "" {
		return NewAppError(CodeInternal, "信道名称不能为空")
	}
	if utf8.RuneCountInString(name) > 64 {
		return NewAppError(CodeInternal, "信道名称最多 64 个字符")
	}
	return nil
}

func fingerprint(pub []byte) string { return ids.Fingerprint(pub) }

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}
