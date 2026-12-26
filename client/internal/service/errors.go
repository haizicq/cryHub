// Package service 是 归墟 / CryHub 桌面客户端的 Go 服务层：
// 严格按 docs/09-client-contract.md v1.4.0 向前端暴露 app/vault/channels/messages/transfers/relay/system，
// 并实现 outbox 重发、空闲自动锁定与事件分发。
//
// 边界（docs/09 §0）：
//   - 过桥只允许 string/number/boolean/null 及 DTO；
//   - channelKey、MasterKey、私钥、DEK、SQLite 行一律不出本包；完整密文仅在密文调试开关开启时经 message:debug 事件输出。
package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
)

// 错误码（docs/03 §6 / docs/09 §5）名称。
const (
	CodeChannelInvalid     = "CHANNEL_INVALID"
	CodeVerifierReject     = "VERIFIER_REJECT"
	CodeMemberConflict     = "MEMBER_CONFLICT"
	CodeSessionReplaced    = "SESSION_REPLACED"
	CodeVersionUnsupported = "VERSION_UNSUPPORTED"
	CodeIdentityMismatch   = "IDENTITY_MISMATCH"
	CodeChannelLocked      = "CHANNEL_LOCKED"
	CodeTooManyDevices     = "TOO_MANY_DEVICES"

	CodeFrameTooLarge   = "FRAME_TOO_LARGE"
	CodeRateLimited     = "RATE_LIMITED"
	CodeQueueFull       = "QUEUE_FULL"
	CodeChannelFull     = "CHANNEL_FULL"
	CodeEmptyBody       = "EMPTY_BODY"
	CodeTargetForbidden = "TARGET_FORBIDDEN"

	CodeNotRegistered     = "NOT_REGISTERED"
	CodeInternal          = "INTERNAL"
	CodeAlreadyJoined     = "ALREADY_JOINED"
	CodeChallengeExpired  = "CHALLENGE_EXPIRED"
	CodeChallengeRequired = "CHALLENGE_REQUIRED"

	CodeServerShutdown = "SERVER_SHUTDOWN"

	// 本轮客户端增补（仅本地产生，无 wire 码）：
	// CodeSASNotReady 表示成员/roster 尚未收敛，暂不允许核对 SAS。
	CodeSASNotReady = "SAS_NOT_READY"
	// CodeTargetOffline 表示单聊目标不在线或公钥尚未同步。
	CodeTargetOffline = "TARGET_OFFLINE"
)

// retryableCodes 与 docs/09 §5 的 retryable 列一致。
var retryableCodes = map[string]bool{
	CodeChannelLocked:     true,
	CodeRateLimited:       true,
	CodeInternal:          true,
	CodeChallengeExpired:  true,
	CodeChallengeRequired: true,
	CodeServerShutdown:    true,
}

// wireCodes 是 wire 数字码 → 契约字符串码（docs/03 §6）。
var wireCodes = map[uint32]string{
	1000: CodeChannelInvalid, 1001: CodeVerifierReject, 1002: CodeMemberConflict,
	1003: CodeSessionReplaced, 1004: CodeVersionUnsupported, 1005: CodeIdentityMismatch,
	1006: CodeChannelLocked, 1007: CodeTooManyDevices,
	2001: CodeFrameTooLarge, 2002: CodeRateLimited, 2003: CodeQueueFull, 2004: CodeChannelFull,
	2005: CodeEmptyBody, 2006: CodeTargetForbidden,
	3001: CodeNotRegistered, 3002: CodeInternal, 3003: CodeAlreadyJoined,
	3004: CodeChallengeExpired, 3005: CodeChallengeRequired,
	4001: CodeServerShutdown,
}

type codeNames = map[string]bool

var knownCodes = func() codeNames {
	m := make(codeNames, len(wireCodes)+2)
	for _, name := range wireCodes {
		m[name] = true
	}
	m[CodeSASNotReady] = true
	m[CodeTargetOffline] = true
	return m
}()

// errorLanguage 控制过桥错误文案（zh-CN / en）。
// 所有 NewAppError 会自动按当前语言翻译；未知文案保留原文。
var errorLanguage atomic.Value

func init() { errorLanguage.Store(LanguageZH) }

// SetErrorLanguage 由 Core 在启动/切换语言时调用。
func SetErrorLanguage(language string) {
	if strings.EqualFold(strings.TrimSpace(language), LanguageEN) {
		errorLanguage.Store(LanguageEN)
		return
	}
	errorLanguage.Store(LanguageZH)
}

func currentErrorLanguage() string {
	if v, ok := errorLanguage.Load().(string); ok {
		return v
	}
	return LanguageZH
}

var errorMessagesEN = map[string]string{
	"IP / 主机不能为空":               "IP / host is required",
	"IP / 主机格式无效":               "Invalid IP / host format",
	"SAS 格式无效，应为 6 组 4 位数字":     "Invalid SAS format; expected 6 groups of 4 digits",
	"SAS 核对不一致，请通过其他渠道核实成员指纹":   "SAS mismatch; verify member fingerprints out of band",
	"安全连接需要 CA 文件；本地开发可开启不安全连接": "Secure connections need a CA file; enable insecure mode for local development",
	"安全模块未初始化":                  "Security module is not initialized",
	"保险库已存在，请解锁":                "A vault already exists; unlock it instead",
	"保险库已解锁":                    "Vault is already unlocked",
	"保险库已锁定":                    "Vault is locked",
	"备份路径为空":                    "Backup path is empty",
	"备份校验失败，未做任何修改":             "Backup validation failed; nothing was changed",
	"本地没有该信道，请先导入邀请":            "This channel is not available locally; import an invite first",
	"不能移除自己，请使用退出信道":            "You cannot remove yourself; use Leave channel instead",
	"不是有效的 CryHub 备份文件":         "Not a valid CryHub backup file",
	"成员 ID 无效":                  "Invalid member ID",
	"成员不存在":                     "Member does not exist",
	"成员公钥缺失，无法计算 SAS":           "Member public key is missing; cannot calculate SAS",
	"成员公钥无效，无法核对 SAS":           "Member public key is invalid; cannot verify SAS",
	"成员公钥无效，无法计算 SAS":           "Member public key is invalid; cannot calculate SAS",
	"传输不存在":                     "Transfer does not exist",
	"创建保险库失败":                   "Failed to create the vault",
	"打开本地库失败":                   "Failed to open the local store",
	"待发队列数据损坏":                  "Outbox data is corrupted",
	"单条消息不能超过 64 KiB":           "A message cannot exceed 64 KiB",
	"当前环境不支持剪贴板操作":              "Clipboard operations are not supported in this environment",
	"当前会话不支持文件传输":               "This session does not support file transfer",
	"端口必须在 1-65535 之间":          "Port must be between 1 and 65535",
	"还没有加入任何信道":                 "No channels have been joined yet",
	"剪贴板内容为空":                   "Clipboard content is empty",
	"仅信道创建者可移除成员":               "Only the channel owner can remove members",
	"没有可连接的信道":                  "No channel can be connected",
	"密码错误或保险库已损坏":               "Wrong password or the vault is corrupted",
	"密码错误或备份已损坏":                "Wrong password or the backup is corrupted",
	"密码过长（最多 256 个字符）":          "Password is too long (maximum 256 characters)",
	"密码强度不足：请混合大小写字母、数字与符号，避免常见口令": "Password is too weak: mix upper/lowercase letters, digits, and symbols; avoid common passwords",
	"密码至少 10 个字符":                     "Password must be at least 10 characters",
	"密钥轮换分发未完成，将在下次连接重试":              "Key rotation distribution is incomplete; it will retry on the next connection",
	"切换网络失败":                          "Failed to switch network",
	"请输入备份密码":                         "Enter the backup password",
	"请先解锁保险库":                         "Unlock the vault first",
	"请先解锁保险库再导出备份":                    "Unlock the vault before exporting a backup",
	"请先解锁保险库再配置网络":                    "Unlock the vault before configuring networks",
	"请先解锁保险库再修改网络":                    "Unlock the vault before changing networks",
	"请先锁定保险库再导入备份":                    "Lock the vault before importing a backup",
	"请选择网络":                           "Select a network",
	"尚未初始化保险库":                        "The vault has not been initialized",
	"网络 ID 为空":                        "Network ID is empty",
	"网络名称不能为空":                        "Network name is required",
	"网络名称最多 64 个字符":                   "Network name cannot exceed 64 characters",
	"网络配置不存在":                         "Network configuration does not exist",
	"每个信道必须保留至少一个网络，请先离开该信道":          "Every channel must keep at least one network; leave the channel first",
	"邀请中的网络配置无效":                      "Invalid network configuration in invite",
	"信道未绑定网络":                         "Channel is not bound to a network",
	"请选择要绑定的网络":                       "Select a network to bind",
	"网络配置不存在，请先新增网络":                  "Network configuration does not exist; add a network first",
	"该网络已绑定信道，请先为信道切换其他网络":            "This network is bound to a channel; switch the channel to another network first",
	"该网络未绑定任何信道，请先为信道绑定该网络":           "This network is not bound to any channel; bind a channel to it first",
	"邀请版本不支持":                         "Unsupported invite version",
	"邀请中的聊天密钥无效":                      "Invalid chat key in invite",
	"未知的密钥轮换原因":                       "Unknown key rotation reason",
	"无法创建临时目录":                        "Cannot create a temporary directory",
	"无法创建数据目录":                        "Cannot create the data directory",
	"无法替换现有保险库（请关闭占用程序）":              "Cannot replace the existing vault (close programs using it)",
	"消息 ID 无效":                        "Invalid message ID",
	"消息不能包含 NUL 字符":                   "Messages cannot contain NUL characters",
	"消息内容为空":                          "Message is empty",
	"写入保险库失败，已回滚":                     "Failed to write the vault; changes were rolled back",
	"写入剪贴板失败":                         "Failed to write to the clipboard",
	"新密码不能与原密码相同":                     "The new password must differ from the old password",
	"信道 ID 必须是 16 位 Crockford Base32": "Channel ID must be 16-character Crockford Base32",
	"信道 ID 无效":                        "Invalid channel ID",
	"信道不存在或已离开":                       "Channel does not exist or has been left",
	"信道不存在":                           "Channel does not exist",
	"信道密钥缺失，需重新加入":                    "Channel key is missing; re-join the channel",
	"信道名称不能为空":                        "Channel name is required",
	"信道名称最多 64 个字符":                   "Channel name cannot exceed 64 characters",
	"信道内没有其他在线成员，消息不会被服务端存储":          "No other members are online; the relay does not store messages",
	"邀请内容为空":                          "Invite content is empty",
	"邀请无效或已过期":                        "Invite is invalid or expired",
	"已经加入该信道":                         "Already joined this channel",
	"引用消息 ID 无效":                      "Invalid referenced message ID",
	"原密码错误":                           "Old password is incorrect",
	"自动锁定只支持 1/5/10/30 分钟":            "Auto-lock only supports 1/5/10/30 minutes",
	"不支持的语言":                          "Unsupported language",
	"成员列表尚未同步完成，请稍后再核对":               "Member list has not synced yet; try verifying SAS again shortly",
	"双方不在同一信道，请导入同一邀请后重试":             "Both sides are not in the same channel; import the same invite and retry",
	"邀请密钥与本地信道不一致":                    "Invite key does not match the local channel",
	"对方不在线或公钥尚未同步，单聊消息无法送达":           "The peer is offline or its public key has not synced; direct message cannot be delivered",
	"单聊不支持文件传输":                       "File transfer is only available in group chat",
	"成员公钥发生变化，可能存在中间人":                "A member public key changed; possible man-in-the-middle",
	// 2026-12-19：附件选择、连接分享包与昵称。
	"当前环境不支持文件选择对话框":  "File selection dialog is not supported in this environment",
	"当前环境不支持保存对话框":    "Save dialog is not supported in this environment",
	"无法打开文件选择对话框":     "Cannot open the file selection dialog",
	"无法读取所选文件":        "Cannot read the selected file",
	"昵称最多 32 个字符":     "Nickname cannot exceed 32 characters",
	"昵称不能包含控制字符":      "Nickname cannot contain control characters",
	"连接包内容为空":         "Connection package content is empty",
	"连接包格式无效":         "Invalid connection package format",
	"连接包版本不支持":        "Unsupported connection package version",
	"连接包缺少邀请":         "Connection package is missing the invite",
	"连接包信道 ID 与邀请不一致": "Connection package channel ID does not match the invite",
	"不能给自己发送单聊":       "You cannot send a direct message to yourself",
	"没有可发送的文件":        "No files to send",
	// 2026-12-19：附件预览/本地打开/预览缓存与目录迁移。
	"当前环境不支持目录选择对话框":          "Directory selection dialog is not supported in this environment",
	"无法读取所选目录":                "Cannot read the selected directory",
	"当前环境不支持调用本地软件打开":         "Opening with a local application is not supported in this environment",
	"无法调用本地软件打开文件":            "Cannot open the file with a local application",
	"文件不存在或已被移动":              "The file does not exist or has been moved",
	"传输未完成，无法预览":              "The transfer is not finished; preview is unavailable",
	"传输未完成，无法打开":              "The transfer is not finished; opening is unavailable",
	"文件超过 20 MiB，仅支持另存为或本地打开": "The file exceeds 20 MiB; only Save As or Open Locally is available",
	"该文件类型不支持内联预览，请使用本地软件打开":  "Inline preview is not supported for this file type; open it with a local application",
	"无法创建临时预览文件":              "Cannot create a temporary preview file",
	"无法写入临时预览文件":              "Cannot write the temporary preview file",
	"读取文件失败":                  "Failed to read the file",
	"解密文件失败":                  "Failed to decrypt the file",
	"正在迁移数据，请稍候":              "Data migration is in progress; please wait",
	"请填写密码提示词（必填，遗忘密码时用于回忆）":  "Password hint is required (used to help you remember the password)",
	"密码提示词过长（最多 120 个字符）":     "Password hint is too long (maximum 120 characters)",
	"目录必须为绝对路径":               "The directory must be an absolute path",
	"不能选择磁盘根目录":               "The disk root cannot be selected",
	"所选路径不是目录":                "The selected path is not a directory",
	"目标聊天目录已存在数据":             "The target chat directory already contains data",
	"文件目录不能与聊天目录相同":           "The files directory cannot be the same as the chat directory",
	"保存密码提示词失败":               "Failed to save the password hint",
	"保存设置失败":                  "Failed to save settings",
	"保存目录配置失败":                "Failed to save directory settings",
	"请等待传输完成或取消后再迁移":          "Wait for transfers to finish or cancel them before migrating",
	"源目录与目标目录不能相互包含":          "The source and target directories cannot contain each other",
	"目标附件目录必须为空":              "The target files directory must be empty",
	"无法创建目标附件目录":              "Cannot create the target files directory",
	"复制附件目录失败":                "Failed to copy the files directory",
	"无法创建目标聊天目录":              "Cannot create the target chat directory",
	"复制聊天数据失败":                "Failed to copy chat data",
	"生成聊天库快照失败":               "Failed to create a chat database snapshot",
	"打开新聊天库失败":                "Failed to open the new chat database",
	"更新附件路径失败":                "Failed to update attachment paths",
	"新聊天库校验失败":                "Validation of the new chat database failed",
	"无法校验附件是否完整":              "Unable to verify whether attachments are complete",
	"部分附件文件缺失，可能无法预览或打开":      "Some attachment files are missing and may not preview or open",
	// 2026-12-19：Gitee 版本更新检查（多平台多仓库多令牌）。
	"当前平台尚未配置更新仓库地址，请按 README「版本更新配置」填写 client/internal/service/update_config.go 对应平台变量": "Update repository is not configured for this platform; fill the platform variables in client/internal/service/update_config.go (see README)",
	"尚未配置更新仓库地址，请在 client/internal/service/update_config.go 填写 UpdateGiteeRepo":          "Update repository is not configured; fill the platform variables in client/internal/service/update_config.go",
	"无法连接 Gitee 更新服务，请检查网络后重试":                                                           "Cannot reach the Gitee update service; check your network and retry",
	"Gitee 令牌无效或无权访问更新仓库":                                                                "The Gitee token is invalid or cannot access the update repository",
	"未找到更新仓库或尚未发布正式版本":                                                                   "Update repository not found or no release has been published yet",
	"Gitee 请求过于频繁，请稍后再试":                                                                 "Too many Gitee requests; try again later",
	"无法解析 Gitee 返回的版本信息":                                                                 "Cannot parse the version information returned by Gitee",
	"该版本暂未提供当前平台的安装包":                                                                    "This release does not provide an installer for the current platform",
	"该版本暂未提供 Windows 安装包":                                                                "This release does not provide a Windows installer",
	"更新正在下载中，请稍候":                                                                        "An update is already downloading; please wait",
	"当前已是最新版本，无需更新":                                                                      "You are already on the latest version",
	"下载更新失败，请稍后重试":                                                                       "Failed to download the update; try again later",
	"下载更新失败，请检查网络后重试":                                                                    "Failed to download the update; check your network and retry",
	"无法创建更新缓存目录":                                                                         "Cannot create the update cache directory",
	"更新安装包写入失败":                                                                          "Failed to write the update installer",
	"更新安装包下载不完整，请重试":                                                                     "The update installer download is incomplete; retry",
	"启动更新安装程序失败":                                                                         "Failed to start the update installer",
	"当前平台不支持下载并安装更新（仅支持 Windows 与 macOS）":                                                "Automatic update installation is only supported on Windows and macOS",
	"仅 Windows 支持下载并安装更新":                                                                "Automatic update installation is only supported on Windows",
	"更新仓库地址格式无效（应类似 https://gitee.com/owner/repo）":                                       "Invalid update repository address (expected something like https://gitee.com/owner/repo)",
}

func localizeErrorMessage(message string) string {
	if currentErrorLanguage() != LanguageEN {
		return message
	}
	if translated, ok := errorMessagesEN[message]; ok {
		return translated
	}
	if strings.HasPrefix(message, "无法创建数据目录：") {
		return "Cannot create the data directory: " + strings.TrimPrefix(message, "无法创建数据目录：")
	}
	return message
}

// AppError 是过桥的唯一错误形状（docs/09 §5），Error() 输出 JSON。
type AppError struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Retryable    bool   `json:"retryable"`
	RetryAfterMs *int64 `json:"retryAfterMs"`
}

// NewAppError 构造 AppError，retryable 由错误码表决定。
func NewAppError(code, message string) *AppError {
	if !knownCodes[code] {
		code = CodeInternal
	}
	return &AppError{Code: code, Message: localizeErrorMessage(message), Retryable: retryableCodes[code]}
}

// WithRetryAfter 设置退避毫秒数。
func (e *AppError) WithRetryAfter(ms int64) *AppError {
	e.RetryAfterMs = &ms
	return e
}

// Error 返回 JSON 文本（docs/09 §5：Go 侧 error.Error() 必须是 JSON AppError）。
func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	b, err := json.Marshal(e)
	if err != nil {
		return `{"code":"INTERNAL","message":"unknown error","retryable":true,"retryAfterMs":null}`
	}
	return string(b)
}

// Is 支持 errors.Is(err, target) 按错误码比较（便于服务层内部判断）。
func (e *AppError) Is(target error) bool {
	var other *AppError
	if errors.As(target, &other) {
		return e.Code == other.Code
	}
	return false
}

// FromWire 把 wire 数字码映射为 AppError；未知码降级为 INTERNAL。
func FromWire(code uint32, msg string) *AppError {
	name, ok := wireCodes[code]
	if !ok {
		name = CodeInternal
	}
	if msg == "" {
		msg = "中继返回错误"
	}
	return NewAppError(name, msg)
}

// WrapError 把任意 error 归一化为 AppError（不泄露路径以外的敏感数据）。
func WrapError(err error) *AppError {
	if err == nil {
		return nil
	}
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	msg := err.Error()
	if msg == "" {
		msg = "未知错误"
	}
	return NewAppError(CodeInternal, msg)
}

// AsAppError 提取 AppError（不是则返回 nil）。
func AsAppError(err error) *AppError {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	return nil
}

// MarshalError 是 application.Options.MarshalError 的实现：
// 保证所有服务方法返回的 error 都以 JSON AppError 形状过桥。
func MarshalError(err error) []byte {
	if err == nil {
		return nil
	}
	b, mErr := json.Marshal(WrapError(err))
	if mErr != nil {
		return []byte(`{"code":"INTERNAL","message":"unknown error","retryable":true,"retryAfterMs":null}`)
	}
	return b
}

// errorf 构造带上下文的 INTERNAL 错误。
func errorf(format string, args ...any) *AppError {
	return NewAppError(CodeInternal, fmt.Sprintf(format, args...))
}
