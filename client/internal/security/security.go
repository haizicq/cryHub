// Package security 实现 CryHub 客户端的安全子模块：
// 信道密钥轮换（历史 keyring / 逐成员 SealedBox 单播）与 SAS 核对。
//
// 边界：
//   - 本包只做纯逻辑与 shared/crypto 原语的组合，不接触 SQLite、不写文件；
//   - 密钥只以 []byte 形式在内存中传递，不进入 DTO、日志或错误文案；
//   - 轮换载荷格式严格对应 docs/02 §7.2（newKeyID(4)‖newKey(32)‖effectiveFrom(8)‖reason(1)）。
package security

import "errors"

var (
	// ErrInvalidRotation 表示轮换载荷字段非法或 keyID 与密钥不匹配。
	ErrInvalidRotation = errors.New("security: invalid rotation payload")
	// ErrKeyConflict 表示同一 keyID 已绑定不同密钥（碰撞/回滚），必须拒绝。
	ErrKeyConflict = errors.New("security: key id conflict")
	// ErrKeyNotFound 表示历史 keyring 中没有该版本密钥。
	ErrKeyNotFound = errors.New("security: key not found")
	// ErrInvalidMember 表示成员 ID/公钥长度或绑定关系非法。
	ErrInvalidMember = errors.New("security: invalid member key")
	// ErrInvalidSAS 表示 SAS 文本无法归一化为 6 组 4 位数字。
	ErrInvalidSAS = errors.New("security: invalid sas")
)
