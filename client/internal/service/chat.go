package service

// 单聊业务 kind（协议定稿为 12 DIRECT_TEXT，与 shared/wire 对齐）。
// 先在本包定义为常量，便于在 shared/wire 更新前保持客户端可编译。
const (
	kindDirectText uint32 = 12
	kindTextMax    uint32 = kindDirectText
)
