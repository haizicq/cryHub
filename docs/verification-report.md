# CryHub 验收报告（阶段性）

> 日期：2026-12-05 ｜ 状态：**部分通过，不可交付**
> 环境：Windows 10/11，Go 1.26（GOTOOLCHAIN 自动切换），Node 24.20 / npm 11.19，WebView2 141。

## 1. 本轮已落地产物

| 模块 | 内容 |
|---|---|
| `shared/crypto` | Argon2id、XChaCha20-Poly1305、MasterKey 包裹、身份、信道派生、JoinProof、SealedBox、SAS、invite、blob/DEK |
| `shared/ids` / `shared/wire` | UUIDv7、Crockford Base32、指纹；帧编解码、大小校验、错误码/kind 常量 |
| `web/` | 中继入口、config、hub、relay；Challenge→Hello 准入、memberID/自签名校验、冲突/顶替、扇出、限流、预算、TTL、TLS（CA/服务器证书）、`/healthz`、`/metrics`、优雅停机 |
| `client/internal/vault` | vault.head 建库/解锁/改密/锁定；错误密码与头篡改检测 |
| `client/internal/store` | SQLite 加密存储、字段级 AEAD + AAD rowKey、消息去重、outbox 表、blob DEK |
| `client/internal/relayclient` | gRPC 会话、挑战应答、首建/已存在信道重试、文本加解密与验签 |
| `client/cmd/cryhub-e2e` | 双 Vault + 双客户端对真实中继的文本往返 |
| `client/frontend` | Vue 3 全组件、bridge types/mock、`docs/09-client-contract.md` |

## 2. 验证结果（真实命令）

| 命令 | 结果 |
|---|---|
| `go test ./...`（shared） | 通过（crypto 单测含 KDF/AEAD/包裹/身份/proof/SealedBox/SAS/invite/blob/Data/Hello） |
| `go test ./...`（web） | 通过（config / hub / relay，含 bufconn 会话测试） |
| `go build ./...`（web） | 通过 |
| `go test ./...`（client） | 通过（vault 建库/错误密码/改密/头篡改；store 往返/去重/行搬移失败） |
| `go run ./cmd/cryhub-e2e -relay 127.0.0.1:19443` | **PASS**：`channel=685JZ3F48YS04V4W`，A/B 双向收发成功，且消息已落库（persistedA=2, persistedB=1） |
| `go run ./cmd/cryhub-gencert` + TLS 中继 + `cryhub-e2e -insecure=false -ca dev-certs/ca.pem` | **PASS**：`channel=6BEZE95VWTASASM3`，TLS 1.3 双向收发成功 |
| `GET /healthz` / `GET /metrics` | `{"status":"ok","connections":0}`；Prometheus 文本含 `cryhub_connections`、`cryhub_peers` |
| `npm run build`（client/frontend） | 通过；JS 130.23 kB，**gzip 47.44 kB**（预算 300 KiB） |

## 3. 本轮修复的真实缺陷

1. `chacha20poly1305.Overhead()` 常量误当函数调用，导致全项目编译失败。
2. `randRead` 返回值签名不一致。
3. `CRYBLB1` 实际 7 字符，补 NUL 对齐文档的 8 字节 magic。
4. Hello 签名使用的 `seq` 与实际发送的 `seq` 不一致，服务端返回 `IDENTITY_MISMATCH`。
5. 已存在信道要求 `join_verifier` 置空；客户端增加“带 seed → 1001 后用空 seed 重试”。
6. vault AAD 原按 `head[0:80)`，但 nonce/wrappedLen 在包裹后才生成，形成循环；改为包裹前已确定的 `head[0:54)`，并在代码注释说明。

## 4. 未完成项（阻断交付）

| 项 | 状态 |
|---|---|
| TLS / 证书固定 | TLS 1.3 + 开发 CA 已实现并验证；生产证书固定/轮换未实现 |
| Prometheus `/metrics` | 已提供 `cryhub_connections` / `cryhub_peers`；完整指标集（延迟/队列/错误码）未实现 |
| Wails v3 桌面壳与真实绑定 | 未实现；前端只接 mock |
| 文件传输 OFFER/CHUNK/END/CTRL、断点续传、转发 | 未实现 |
| 密钥轮换、移除成员、SAS 核对流程 | 未实现（crypto 原语已有） |
| 撤回/已读/正在输入/搜索/剪贴板/自动锁定/托盘/通知 | 未实现 |
| 跨信道隔离、重放、慢消费者、1000 连接压测 | 中继单测覆盖一部分，未跑全量验收 |
| `-race` | Windows 未装 gcc/CGO，`go test -race` 未能执行；普通单测已通过 |
| 客户端消息服务层与 outbox 重发 | 未实现（表与 relay 客户端已有，未接线） |

## 5. 结论

当前版本可证明“密码学内核 + 中继准入/扇出 + 客户端加密存储 + 双实例文本往返”链路成立，但不满足 `docs/00 §6` 的 P0/P1 全量功能，**不可交付**。下一步应按 `plan-fe2ddd853135` 的 client-core / relay-dev / client-ui 任务继续：先接 Wails 与消息服务，再补文件、轮换与 TLS/指标，最后跑全量验收。
