// Package redact 提供日志脱敏：在 slog 出口统一抹掉密钥、口令、邀请链接、
// 长十六进制串与超长正文，保证日志既可用于排障，又不会把明文/payload 写进磁盘。
//
// 依据：docs/00 §6（崩溃转储与日志脱敏，P0）、docs/02 §10、docs/08 D3。
//
// 规则（与 docs/06 §13 / docs/09 §0 一致）：
//   - 密钥类字段名（password / channelKey / masterKey / dek / token / invite …）值整段替换；
//   - 形状像密钥的值（≥32 字符连续 hex/base64、cryhub://invite/…）替换；
//   - 其余字符串截断到 MaxTextBytes（默认 512），避免整段消息正文入库；
//   - []byte 属性只记录长度，不记录内容。
package redact

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

// Placeholder 是脱敏后的统一占位符。
const Placeholder = "[redacted]"

// MaxTextBytes 是单条字符串属性的保留上限（按字节）。
const MaxTextBytes = 512

var (
	// 键值形态：password=xxx / channelKey: xxx（大小写不敏感）。
	kvPattern = regexp.MustCompile(`(?i)\b(password|passwd|pwd|channel[_-]?key|master[_-]?key|store[_-]?key|blob[_-]?key|file[_-]?key|dek|wrapped[_-]?dek|secret|token|invite|verifier)\b\s*[:=]\s*("[^"]*"|'[^']*'|\S+)`)
	// 邀请链接：只保留 scheme，后面全部抹掉（链接等同密钥）。
	invitePattern = regexp.MustCompile(`cryhub://invite/[A-Za-z0-9._~+/=-]*`)
	// ≥32 字符的连续 hex（16 字节以上）：可能是密钥、DEK、摘要盐。
	longHexPattern = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	// ≥40 字符的连续 base64url（30 字节以上）。
	longB64Pattern = regexp.MustCompile(`\b[A-Za-z0-9_-]{40,}={0,2}\b`)
)

// 敏感属性名（小写，去分隔符后比较）。
var sensitiveKeys = map[string]bool{
	"password": true, "passwd": true, "pwd": true,
	"channelkey": true, "masterkey": true, "storekey": true, "blobkey": true, "filekey": true,
	"dek": true, "wrappeddek": true, "secret": true, "token": true, "invite": true,
	"verifier": true, "joinverifier": true, "privatekey": true, "priv": true,
	"ciphertext": true, "ct": true, "payload": true, "plaintext": true, "body": true,
}

// String 脱敏一段文本（用于 error/日志正文）。
func String(s string) string {
	if s == "" {
		return s
	}
	s = kvPattern.ReplaceAllString(s, "$1="+Placeholder)
	s = invitePattern.ReplaceAllString(s, "cryhub://invite/"+Placeholder)
	s = longHexPattern.ReplaceAllString(s, Placeholder)
	s = longB64Pattern.ReplaceAllString(s, Placeholder)
	if len(s) > MaxTextBytes {
		s = s[:MaxTextBytes] + "…"
	}
	return s
}

// Key 判断属性名是否属于密钥/机密字段。
func Key(name string) bool {
	normalized := strings.Map(func(r rune) rune {
		switch r {
		case '_', '-', '.', ' ':
			return -1
		}
		return r
	}, strings.ToLower(name))
	return sensitiveKeys[normalized]
}

// Value 脱敏一个 slog 属性值。
func Value(key string, value any) any {
	if Key(key) {
		return Placeholder
	}
	switch v := value.(type) {
	case string:
		return String(v)
	case []byte:
		return "[bytes:" + itoa(len(v)) + "]"
	case error:
		return String(v.Error())
	default:
		return value
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// Handler 包装任意 slog.Handler，在写出前统一脱敏。
type Handler struct {
	next slog.Handler
}

// Wrap 包装 next；next 为 nil 时返回 nil。
func Wrap(next slog.Handler) slog.Handler {
	if next == nil {
		return nil
	}
	return &Handler{next: next}
}

// Enabled 透传。
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

// Handle 脱敏消息与属性后交给下游。
func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	out := slog.NewRecord(record.Time, record.Level, String(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		out.AddAttrs(sanitizeAttr(attr))
		return true
	})
	return h.next.Handle(ctx, out)
}

// WithAttrs 脱敏后继属性。
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	safe := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		safe = append(safe, sanitizeAttr(attr))
	}
	return &Handler{next: h.next.WithAttrs(safe)}
}

// WithGroup 透传分组。
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{next: h.next.WithGroup(name)}
}

func attrsToAny(attrs []slog.Attr) []any {
	out := make([]any, len(attrs))
	for i, attr := range attrs {
		out[i] = attr
	}
	return out
}

func sanitizeAttr(attr slog.Attr) slog.Attr {
	if attr.Key == "" && attr.Value.Kind() == slog.KindGroup {
		group := attr.Value.Group()
		safe := make([]slog.Attr, 0, len(group))
		for _, item := range group {
			safe = append(safe, sanitizeAttr(item))
		}
		return slog.Group("", attrsToAny(safe)...)
	}
	value := attr.Value.Resolve()
	if value.Kind() == slog.KindGroup {
		group := value.Group()
		safe := make([]slog.Attr, 0, len(group))
		for _, item := range group {
			safe = append(safe, sanitizeAttr(item))
		}
		return slog.Group(attr.Key, attrsToAny(safe)...)
	}
	if Key(attr.Key) {
		return slog.String(attr.Key, Placeholder)
	}
	switch value.Kind() {
	case slog.KindString:
		return slog.String(attr.Key, String(value.String()))
	case slog.KindAny:
		return slog.Any(attr.Key, Value(attr.Key, value.Any()))
	default:
		return slog.Attr{Key: attr.Key, Value: value}
	}
}
