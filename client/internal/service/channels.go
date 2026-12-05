package service

import (
	"fmt"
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

// Create 创建信道（本地生成 32B 信道密钥，Owner 角色）。
func (s *Channels) Create(name string) (Channel, error) {
	c := s.core
	c.Touch()
	name = strings.TrimSpace(name)
	if err := validateChannelName(name); err != nil {
		return Channel{}, err
	}
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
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
	pk, err := st.PutChannel(store.Channel{ID: channelID, Name: name, Role: 1, KeyID: keyID})
	if err != nil {
		return Channel{}, WrapError(err)
	}
	if err := st.PutChannelKey(pk, keyID, key); err != nil {
		return Channel{}, WrapError(err)
	}
	// 记录创建者（公开 memberID），供接收端校验 ROTATE 只能由 Owner 发起。
	storeOwner(st, channelID, selfID)
	// 把自己的公钥记进成员表，成员列表立即可用（docs/09 §3 Member.isSelf）。
	if ident != nil {
		_ = st.PutMember(pk, store.Member{
			MemberID:  selfID,
			PubEd:     ident.Ed25519Pub,
			PubX:      ident.X25519Pub,
			FirstSeen: time.Now().Unix(),
		})
	}
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return Channel{}, WrapError(err)
	}
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	return dto, nil
}

// ImportInvite 导入邀请（cryhub:// 链接或 .cryhub 文件内容），以 member 身份落库。
func (s *Channels) ImportInvite(invite string) (Channel, error) {
	c := s.core
	c.Touch()
	invite = strings.TrimSpace(invite)
	if invite == "" {
		return Channel{}, NewAppError(CodeChannelInvalid, "邀请内容为空")
	}
	var (
		inv crypto.Invite
		err error
	)
	if strings.HasPrefix(invite, "cryhub://invite/") {
		inv, err = crypto.DecodeInviteLink(invite)
	} else {
		inv, err = crypto.ParseInviteFile([]byte(invite))
	}
	if err != nil {
		return Channel{}, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	if err := inv.Validate(); err != nil {
		return Channel{}, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return Channel{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	ident := c.vault.Identity
	selfID := c.selfID
	c.mu.Unlock()

	exists, err := st.HasChannel(inv.ChannelID)
	if err != nil {
		return Channel{}, WrapError(err)
	}
	if exists {
		return Channel{}, NewAppError(CodeAlreadyJoined, "已经加入该信道")
	}
	keyID := crypto.KeyID(inv.ChannelKey)
	name := "邀请信道 " + inv.ChannelID[len(inv.ChannelID)-4:]
	pk, err := st.PutChannel(store.Channel{ID: inv.ChannelID, Name: name, Role: 0, KeyID: keyID})
	if err != nil {
		return Channel{}, WrapError(err)
	}
	if err := st.PutChannelKey(pk, keyID, inv.ChannelKey); err != nil {
		return Channel{}, WrapError(err)
	}
	// 记录邀请中的 Owner 指纹（公开信息），用于接收端锁定 ROTATE 来源。
	if inv.OwnerFingerprint != "" {
		_ = st.PutMeta(metaOwnerFP(inv.ChannelID), []byte(inv.OwnerFingerprint))
	}
	if ident != nil {
		_ = st.PutMember(pk, store.Member{
			MemberID:  selfID,
			PubEd:     ident.Ed25519Pub,
			PubX:      ident.X25519Pub,
			FirstSeen: time.Now().Unix(),
		})
	}
	ch, err := st.GetChannel(inv.ChannelID)
	if err != nil {
		return Channel{}, WrapError(err)
	}
	dto := c.channelDTO(st, *ch)
	c.bus.Emit(EventChannelUpdate, dto)
	return dto, nil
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
	c.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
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
			ID:          m.MemberID,
			Fingerprint: fingerprint(m.PubEd),
			DisplayName: m.Alias,
			Status:      c.presenceOf(channelID, m.MemberID),
			IsSelf:      m.MemberID == selfID,
			Trust:       trustName(m.Trust),
			KeyChanged:  m.Trust == 2,
		}
		if dto.DisplayName == "" {
			dto.DisplayName = shortID(m.MemberID)
		}
		if m.LastSeen > 0 {
			ts := m.LastSeen * 1000
			dto.LastSeen = &ts
		}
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
	dto := Channel{
		ID:           ch.ID,
		Name:         ch.Name,
		Role:         roleName(ch.Role),
		KeyID:        fmt.Sprintf("%08x", ch.KeyID),
		MemberCount:  memberCount,
		Unread:       ch.Unread,
		Muted:        false,
		Archived:     false,
		RelayAddr:    c.opts.RelayAddr,
		CreatedAt:    ch.CreatedAt * 1000,
		LastActiveAt: ch.LastActiveAt * 1000,
	}
	if list, err := st.ListMessages(ch.PK, 1); err == nil && len(list) > 0 {
		text, _ := decodeTextBody(list[0].Body)
		var textPtr *string
		if list[0].Kind == wire.KindText {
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
	online := 0
	c.mu.Lock()
	for _, status := range c.presence[ch.ID] {
		if status == MemberOnline {
			online++
		}
	}
	c.mu.Unlock()
	dto.OnlineCount = online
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
