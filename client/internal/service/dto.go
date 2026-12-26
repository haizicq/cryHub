package service

import "cryhub/client/internal/store"

// 本文件逐字对应 docs/09 §3「DTO 与 Go struct 对照」表，json tag 不允许漂移。

// ContractVersion 由 AppInfo.contractVersion 返回（docs/09 §0）。
const ContractVersion = "2.0.0"

// Vault 状态机取值（docs/09 §3）。
const (
	StateUninitialized = "uninitialized"
	StateLocked        = "locked"
	StateUnlocking     = "unlocking"
	StateUnlocked      = "unlocked"
	StateError         = "error"
)

// AllowAutoLockMinutes 是 docs/07 §8 允许的自动锁定时长。
var AllowAutoLockMinutes = []int{1, 5, 10, 30}

// AppInfo 对应 TS AppInfo。
type AppInfo struct {
	Version         string `json:"version"`
	ContractVersion string `json:"contractVersion"`
	Platform        string `json:"platform"`
	WailsVersion    string `json:"wailsVersion"`
}

// VaultState 对应 TS VaultState。
// 1.6 增补 spaceId / spaceName / passwordHint：密码提示词是用户填写的非敏感辅助信息，
// 不需要密码即可读取（锁定状态也返回）；不含任何密钥。
type VaultState struct {
	State           string    `json:"state"`
	AutoLockMinutes int       `json:"autoLockMinutes"`
	VaultVersion    int       `json:"vaultVersion"`
	LastError       *AppError `json:"lastError"`
	SpaceID         string    `json:"spaceId"`
	SpaceName       string    `json:"spaceName"`
	PasswordHint    string    `json:"passwordHint"`
	// SoftLocked 为 true 时表示空闲自动锁屏：界面隐藏但中继连接与会话保持在线，解锁无需重连。
	SoftLocked bool `json:"softLocked,omitempty"`
}

// SpaceInfo 对应 TS SpaceInfo（1.6 增补）：本地数据空间列表项，不含任何密钥。
type SpaceInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Initialized bool   `json:"initialized"`
	Active      bool   `json:"active"`
	CreatedAt   int64  `json:"createdAt"`
}

// Channel 对应 TS Channel。
type Channel struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Role             string          `json:"role"`
	KeyID            string          `json:"keyId"`
	MemberCount      int             `json:"memberCount"`
	OnlineCount      int             `json:"onlineCount"`
	Unread           int             `json:"unread"`
	DMUnread         int             `json:"dmUnread"`
	Muted            bool            `json:"muted"`
	Archived         bool            `json:"archived"`
	RelayAddr        string          `json:"relayAddr"`
	NetworkID        string          `json:"networkId"`
	NetworkName      string          `json:"networkName"`
	LastMessage      *MessagePreview `json:"lastMessage"`
	CreatedAt        int64           `json:"createdAt"`
	LastActiveAt     int64           `json:"lastActiveAt"`
	WatermarkEnabled bool            `json:"watermarkEnabled"`
	WatermarkCode    string          `json:"watermarkCode"`
}

// MessagePreview 对应 TS MessagePreview。
type MessagePreview struct {
	ID       string  `json:"id"`
	SenderID string  `json:"senderId"`
	Kind     int     `json:"kind"`
	Text     *string `json:"text"`
	TS       int64   `json:"ts"`
}

// Member 对应 TS Member。
type Member struct {
	ID           string `json:"id"`
	Fingerprint  string `json:"fingerprint"`
	DisplayName  string `json:"displayName"`
	Status       string `json:"status"`
	IsSelf       bool   `json:"isSelf"`
	Trust        string `json:"trust"`
	KeyChanged   bool   `json:"keyChanged"`
	LastSeen     *int64 `json:"lastSeen"`
	Unread       int    `json:"unread"`
	TerminalType string `json:"terminalType"`
}

// FileInfo 对应 TS FileInfo（文件链路由文件传输线实现，本轮恒为 null）。
type FileInfo struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Size        int64   `json:"size"`
	Mime        *string `json:"mime"`
	Blake3      string  `json:"blake3"`
	TotalChunks int     `json:"totalChunks"`
}

// Message 对应 TS Message。
type Message struct {
	ID         string `json:"id"`
	ChannelID  string `json:"channelId"`
	SenderID   string `json:"senderId"`
	SenderName string `json:"senderName"`
	Kind       int    `json:"kind"`
	TS         int64  `json:"ts"`
	// LocalTs 是本机收发时间（ms）：自己发送为本地发送时间，收到为本地接收时间；前端按此排序。
	LocalTs  int64     `json:"localTs"`
	State    string    `json:"state"`
	Mine     bool      `json:"mine"`
	Text     *string   `json:"text"`
	File     *FileInfo `json:"file"`
	ReplyTo  *string   `json:"replyTo"`
	Recalled bool      `json:"recalled"`
	TargetID *string   `json:"targetId"`
	// DeliveredTo 是群聊发送后服务端 Ack 回执中已入队接收的在线成员 ID 列表（不含自身）。
	DeliveredTo []string `json:"deliveredTo,omitempty"`
	// 阅后即焚（只增不改）：普通消息 ttlSec=0、burnState="none"、burnAt=null。
	TTLSec    int    `json:"ttlSec"`
	BurnState string `json:"burnState"`
	BurnAt    *int64 `json:"burnAt"`
}

// FailedMessage 是发送失败消息列表的一项（跨信道/单聊，含信道与会话信息）。
type FailedMessage struct {
	ID           string  `json:"id"`
	ChannelID    string  `json:"channelId"`
	ChannelName  string  `json:"channelName"`
	Conversation string  `json:"conversation"` // group | direct
	PeerID       *string `json:"peerId,omitempty"`
	PeerName     *string `json:"peerName,omitempty"`
	Kind         int     `json:"kind"`
	Text         *string `json:"text"`
	TS           int64   `json:"ts"`
	Reason       string  `json:"reason"`
}

// MessageDebug 是开启密文调试时过桥的密文记录（仅实时发送/接收，不落盘历史）。
type MessageDebug struct {
	ChannelID  string  `json:"channelId"`
	MessageID  string  `json:"messageId"`
	SenderID   string  `json:"senderId"`
	PeerID     *string `json:"peerId"`
	Direction  string  `json:"direction"` // out | in
	Ciphertext string  `json:"ciphertext"`
	TS         int64   `json:"ts"`
}

// MessagePage 对应 TS MessagePage。
type MessagePage struct {
	Items      []Message `json:"items"`
	NextCursor *string   `json:"nextCursor"`
	HasMore    bool      `json:"hasMore"`
}

// MessageHit 对应 TS MessageHit（2026-12-19 增补：会话类型/对方信息/信道名）。
type MessageHit struct {
	Message      Message `json:"message"`
	Snippet      string  `json:"snippet"`
	Conversation string  `json:"conversation"` // "group" | "direct"
	PeerID       *string `json:"peerId"`       // 单聊对端 16hex；群聊 nil
	PeerName     *string `json:"peerName"`     // 单聊对端显示名；群聊 nil
	ChannelName  string  `json:"channelName"`  // 信道名
}

// RelayState 对应 TS RelayState。
type RelayState struct {
	State          string    `json:"state"`
	Addr           string    `json:"addr"`
	TLSFingerprint *string   `json:"tlsFingerprint"`
	Since          int64     `json:"since"`
	Attempt        int       `json:"attempt"`
	NextRetryMs    int       `json:"nextRetryMs"`
	LastError      *AppError `json:"lastError"`
	// 1.3.0 增补：当前网络配置与信道（空字符串表示未选择）。
	NetworkID   string `json:"networkId"`
	NetworkName string `json:"networkName"`
	ChannelID   string `json:"channelId"`
}

// Bootstrap 对应 TS Bootstrap。
type Bootstrap struct {
	Vault    VaultState `json:"vault"`
	Channels []Channel  `json:"channels"`
	Relay    RelayState `json:"relay"`
	// 1.3.0 增补：本地网络配置列表与当前活动网络。
	Networks        []NetworkProfile `json:"networks"`
	ActiveNetworkID string           `json:"activeNetworkId"`
	// Language 是当前界面语言：zh-CN / en（安装器写入，设置页可改）。
	Language string `json:"language"`
}

// BackupInfo 对应 TS BackupInfo（v1.2.0 只增）。path 只用于 UI 展示，不写日志。
type BackupInfo struct {
	Path        string `json:"path"`
	SizeBytes   int64  `json:"sizeBytes"`
	CreatedAt   int64  `json:"createdAt"`
	TotalChunks int    `json:"totalChunks"`
}

// MessageState 取值（docs/09 §3）。
const (
	MessageStateReceived      = "received"
	MessageStateSending       = "sending"
	MessageStatePending       = "pending"
	MessageStateSent          = "sent"
	MessageStateDelivered     = "delivered"
	MessageStateFailed        = "failed"
	MessageStateRecalled      = "recalled"
	MessageStateUndecryptable = "undecryptable"
)

// 阅后即焚 DTO 取值（独立于 MessageState，不改枚举）。
const (
	BurnStateNone     = "none"
	BurnStateCounting = "counting"
	BurnStateBurned   = "burned"
)

func burnStateName(v int) string {
	switch v {
	case store.BurnStateCounting:
		return BurnStateCounting
	case store.BurnStateBurned:
		return BurnStateBurned
	default:
		return BurnStateNone
	}
}

// 本地 messages.state 列取值（顺序与 TS MessageState 一致，便于双向映射）。
const (
	stateReceived = iota
	stateSending
	stateSent
	stateDelivered
	stateFailed
	stateRecalled
	stateUndecryptable
	statePending
)

func messageStateName(v int) string {
	switch v {
	case stateSending:
		return MessageStateSending
	case statePending:
		return MessageStatePending
	case stateSent:
		return MessageStateSent
	case stateDelivered:
		return MessageStateDelivered
	case stateFailed:
		return MessageStateFailed
	case stateRecalled:
		return MessageStateRecalled
	case stateUndecryptable:
		return MessageStateUndecryptable
	default:
		return MessageStateReceived
	}
}

// MemberStatus 取值（docs/09 §3）。
const (
	MemberOnline  = "online"
	MemberAway    = "away"
	MemberOffline = "offline"
)

// Trust 取值（docs/09 §3）。
const (
	TrustTOFU     = "tofu"
	TrustVerified = "verified"
	TrustConflict = "conflict"
)

func trustName(v int) string {
	switch v {
	case 1:
		return TrustVerified
	case 2:
		return TrustConflict
	default:
		return TrustTOFU
	}
}

func roleName(v int) string {
	if v == 1 {
		return "owner"
	}
	return "member"
}

// PickedFile 是原生文件选择/拖放返回的本地文件描述（只含路径/名称/大小，不含内容）。
type PickedFile struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ProfileSettings 是个人昵称配置（全局 + 按信道覆盖）。
type ProfileSettings struct {
	Nickname         string            `json:"nickname"`
	ChannelNicknames map[string]string `json:"channelNicknames"`
}

// ConnectionShareVersion 是连接分享包的当前版本。
const ConnectionShareVersion = 1

// ConnectionShare 是连接分享包（含信道邀请，等同密钥，敏感；不得写日志）。
type ConnectionShare struct {
	Version    int    `json:"version"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	ChannelID  string `json:"channelId"`
	Insecure   bool   `json:"insecure"`
	ServerName string `json:"serverName"`
	TLSCAFile  string `json:"tlsCaFile"`
	Invite     string `json:"invite"`
	InviteFile string `json:"inviteFile"`
	ExpiresAt  *int64 `json:"expiresAt"`
	ExportedAt int64  `json:"exportedAt"`
}
