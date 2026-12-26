// Package cryhub 是仓库根模块的占位包，仅用于让根目录 `go build ./...` /
// `go test ./...` 有可解析的包图（见 go.mod 注释）。
//
// 真实实现分布在三个子模块：
//
//	client/  桌面客户端（Wails v3 + Go 服务层）
//	shared/  双端共享密码学、ID 与帧编解码
//	web/     中继服务端
package cryhub
