package service

// 本文件逐字对应 docs/09 §3「DTO 与 Go struct 对照」表，json tag 不允许漂移。

// ContractVersion 由 AppInfo.contractVersion 返回（docs/09 §0）。
const ContractVersion = "1.1.0"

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
type VaultState struct {
	State           string    `json:"state"`
	AutoLockMinutes int       `json:"autoLockMinutes"`
	VaultVersion    int       `json:"vaultVersion"`
	LastError       *AppError `json:"lastError"`
}

// Channel 对应 TS Channel。
type Channel struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Role         string          `json:"role"`
	KeyID        string          `json:"keyId"`
	MemberCount  int             `json:"memberCount"`
	OnlineCount  int             `json:"onlineCount"`
	Unread       int             `json:"unread"`
	Muted        bool            `json:"muted"`
	Archived     bool            `json:"archived"`
	RelayAddr    string          `json:"relayAddr"`
	LastMessage  *MessagePreview `json:"lastMessage"`
	CreatedAt    int64           `json:"createdAt"`
	LastActiveAt int64           `json:"lastActiveAt"`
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
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	DisplayName string `json:"displayName"`
	Status      string `json:"status"`
	IsSelf      bool   `json:"isSelf"`
	Trust       string `json:"trust"`
	KeyChanged  bool   `json:"keyChanged"`
	LastSeen    *int64 `json:"lastSeen"`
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
	ID         string    `json:"id"`
	ChannelID  string    `json:"channelId"`
	SenderID   string    `json:"senderId"`
	SenderName string    `json:"senderName"`
	Kind       int       `json:"kind"`
	TS         int64     `json:"ts"`
	State      string    `json:"state"`
	Mine       bool      `json:"mine"`
	Text       *string   `json:"text"`
	File       *FileInfo `json:"file"`
	ReplyTo    *string   `json:"replyTo"`
	Recalled   bool      `json:"recalled"`
}

// MessagePage 对应 TS MessagePage。
type MessagePage struct {
	Items      []Message `json:"items"`
	NextCursor *string   `json:"nextCursor"`
	HasMore    bool      `json:"hasMore"`
}

// MessageHit 对应 TS MessageHit。
type MessageHit struct {
	Message Message `json:"message"`
	Snippet string  `json:"snippet"`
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
}

// Bootstrap 对应 TS Bootstrap。
type Bootstrap struct {
	Vault    VaultState `json:"vault"`
	Channels []Channel  `json:"channels"`
	Relay    RelayState `json:"relay"`
}

// MessageState 取值（docs/09 §3）。
const (
	MessageStateReceived      = "received"
	MessageStateSending       = "sending"
	MessageStateSent          = "sent"
	MessageStateDelivered     = "delivered"
	MessageStateFailed        = "failed"
	MessageStateRecalled      = "recalled"
	MessageStateUndecryptable = "undecryptable"
)

// 本地 messages.state 列取值（顺序与 TS MessageState 一致，便于双向映射）。
const (
	stateReceived = iota
	stateSending
	stateSent
	stateDelivered
	stateFailed
	stateRecalled
	stateUndecryptable
)

func messageStateName(v int) string {
	switch v {
	case stateSending:
		return MessageStateSending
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
