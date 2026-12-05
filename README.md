# CryHub

中继不掌握任何秘密的团队加密消息与文件传输工具。设计文档见 [docs/](docs/README.md)。

本仓库包含两个独立产品：

| 目录 | 产品 | 技术 |
|---|---|---|
| `web/` | 中继服务端（无持久化、只转发密文） | Go + gRPC |
| `client/` | 桌面客户端（本地全密存储） | Wails v3 + Go + Vue 3 |
| `shared/` | 双端共享的密码学、ID 与帧编解码 | Go |
| `proto/` | 唯一协议契约 `cryhub.v1.Relay` | protobuf |

## 环境

- Go 1.26（`GOTOOLCHAIN=auto` 会自动下载；本机已验证 go1.26.10 可用）
- Node.js 20+ / npm（前端；不使用 pnpm）
- Windows 10/11 + WebView2 Runtime（运行客户端）
- 代码生成工具装在仓库内 `.tools/bin`，不污染系统 PATH

## 快速开始

```powershell
# 1) 安装 proto 生成工具（一次）
powershell -ExecutionPolicy Bypass -File scripts/tools.ps1

# 2) 生成 protobuf 代码到 shared/wire/gen
powershell -ExecutionPolicy Bypass -File scripts/proto.ps1

# 3) 构建与测试
go build ./...
go test -race ./...

# 4) 启动中继（开发证书）
go run ./web/cmd/cryhub-gencert -out ./dev-certs
go run ./web/cmd/cryhub-relay -config ./web/config.dev.yaml

# 5) 客户端前端
cd client/frontend
npm install
npm run build
```

## 开发约定

- 协议改动必须同一次提交修改 `proto/cryhub/v1/relay.proto` 与 `docs/03-protocol.md`。
- 参数以 `docs/07-roadmap.md §8` 为唯一权威值。
- 实现决策与文档冲突裁决见 [docs/08-implementation-decisions.md](docs/08-implementation-decisions.md)。
- 不接受明文落盘：日志、临时文件、SQLite 敏感列均按 `docs/02`、`docs/04` 约束。

## 当前状态

实现进行中；以 `docs/verification-report.md` 的验收结论为准。
