// Package service 是 CryHub 桌面客户端的 Go 服务层：
// 严格按 docs/09-client-contract.md v1.1.0 向前端暴露 app/vault/channels/messages/relay，
// 并实现 outbox 重发、空闲自动锁定与事件分发。
//
// 边界（docs/09 §0）：
//   - 过桥只允许 string/number/boolean/null 及 DTO；
//   - channelKey、MasterKey、私钥、DEK、完整密文、SQLite 行一律不出本包。
package service

import (
	"encoding/json"
	"errors"
	"fmt"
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
	m := make(codeNames, len(wireCodes))
	for _, name := range wireCodes {
		m[name] = true
	}
	return m
}()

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
	return &AppError{Code: code, Message: message, Retryable: retryableCodes[code]}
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
