# CryHub 实现决策记录（ADR）

> 状态：已冻结 v0.1（2026-12-05）｜ 依据：docs/00–07 设计基线
> 规则：本文件记录"文档没写死、但实现必须选一个"的决策；改动需说明兼容性与回滚。

## D1 目录与模块

| 决策 | 值 |
|---|---|
| 服务端目录 | `web/`（产品要求；文档原写 `server/`，已同步修正） |
| 客户端目录 | `client/` |
| 共享库 | `shared/` |
| 协议契约 | `proto/cryhub/v1/relay.proto` |
| Go 模块 | `cryhub/shared`、`cryhub/server`（位于 `web/`）、`cryhub/client` |
| 工作区 | `go.work` 三模块，`go 1.26.0` |

依据：用户明确要求服务端落 `web/`；模块路径与目录名解耦，避免 import 路径随目录变化。
回滚：改目录时同步 `go.work`、各 `go.mod`、文档目录树，不影响协议。

## D2 工具链

| 项 | 决策 | 依据 |
|---|---|---|
| Go | `go 1.26.0`，`GOTOOLCHAIN=auto` | Wails v3.0.0 的 `go.mod` 要求 `go 1.26.0`；本机实测可下载 go1.26.10 |
| 桌面框架 | Wails v3.1.0（回退 v3.0.0） | 文档锁定 v3；两版本均在模块代理可用 |
| 前端 | Vue 3 + TS + Vite + Tailwind CSS 4 + Lucide | 文档技术栈 |
| 包管理器 | npm | 本机无 pnpm |
| SQLite | `modernc.org/sqlite`（纯 Go） | 文档要求无 CGO |
| 哈希 | `lukechampine.com/blake3` | 文档要求 BLAKE3 |
| 运行时 | Windows 10/11 + WebView2（本机 141 已安装） | 客户端目标平台 |

## D3 protobuf 代码生成

- 工具：`buf` + `protoc-gen-go` + `protoc-gen-go-grpc`，安装到 `.tools/bin`（`scripts/tools.ps1`）。
- 生成：`scripts/proto.ps1` → `shared/wire/gen/relay.pb.go`、`relay_grpc.pb.go`（`package wirepb`）。
- 生成物入库，保证无工具链也能构建；`.tools/` 不入库。
- 回滚：生成物可随时由 `buf generate` 重建；`buf.yaml`/`buf.gen.yaml` 与 proto 同版本管理。
- 风险：`@latest` 工具版本漂移；以 `shared/wire/gen` 的生成头注释记录版本，升级需重跑全部测试。

## D4 帧与传输

- 单一 gRPC 双向流承载全部帧；protobuf 消息本身即帧，不额外加长度前缀。
- 单帧上限 320 KiB（序列化后），超限由客户端发送前拦截、服务端 `FRAME_TOO_LARGE`。
- 消息上限 64 KiB，文件块 256 KiB 明文（+16 B tag）。
- 服务端只按 `channel_id` 路由；`Hello` 必须通过 `member_id == BLAKE3(ed25519_pub)[:8]`、自签名与挑战 `proof` 校验。

## D5 密码学常量

- 严格采用 docs/02 §3–§8 的域标签与 AAD，逐字集中定义在 `shared/crypto/domains.go`，禁止散落字符串。
- Argon2id：64 MiB / 3 / 2，salt 32 B；KEK 只解包 MasterKey。
- 消息/文件：XChaCha20-Poly1305，24 B 随机 nonce；文件块 nonce 采用 `prefix(16) || index_be(8)`（文档 §8.2）。
- `keyID` 一律 4 字节大端参与 HKDF info。
- 密钥对象不可变、轮换原子替换；进程内不写日志、不落盘。

## D6 本地存储

- `vault.head` 固定 232 B 布局按 docs/02 §4；`checksum = BLAKE3(head[0..200))`。
- SQLite PRAGMA 按 docs/04 §4；敏感列格式 `nonce(24) || ciphertext+tag`；AAD = `"cryhub/v1/store" || table || 0x00 || rowKey`。
- 单写者队列串行写；关键状态（outbox 删除、`files.state=1`）用 `synchronous=FULL`。
- blob：`.bin.part` → 每 16 块/4 MiB fsync → 更新位图 → 全量校验 → rename + 目录 fsync → `state=1`。

## D7 开发期 TLS

- `web/cmd/cryhub-gencert` 生成本地 CA + 服务器证书（SAN：`localhost`、`127.0.0.1`、`::1`），输出 PEM 到 `dev-certs/`。
- 生产：公网 CA 或自签 + 客户端固定指纹；开发客户端只在显式 `-insecure` 时跳过校验。
- 中继默认监听 `127.0.0.1:7443`，配置见 `web/config.example.yaml`。

## D8 客户端接口契约

- 前端只通过 Wails 绑定拿 DTO（字符串/数字/布尔/明文片段），永不接触密钥或 SQLite。
- 事件：`vault:state`、`channel:update`、`message:new`、`message:state`、`transfer:progress`、`relay:state`、`member:presence`、`error:toast`。
- DTO 与 mock bridge 形状见 `docs/09-client-contract.md`；前端可在无 Go 侧时用 mock 独立开发。
- 日志与错误对象不含 payload、密钥、明文文件名。

## D9 文档矛盾裁决

| 冲突 | 裁决 |
|---|---|
| 03 §9 每连接 5 MiB/s vs 07 §5 要求 ≥20 MiB/s | 默认配置 5 MiB/s；性能验收使用 `config.perf.yaml`（32 MiB/s），并在报告中注明测试条件 |
| 07 §5 "1 GiB 文件 ≥20 MiB/s" 与默认限速矛盾 | 同上，验收以 perf 配置为准，不修改默认安全值 |
| M2 "第三个客户端在另一信道" | 用第三个身份加入独立 `channelID`，验证不可投递、不可解密 |
| 05 §3 peer 队列 4 MiB vs 1000 连接预算 | 采用 `min(4 MiB, 全局剩余/在线数)`，并有 0.9/0.8 滞回驱逐 |
| 04 §4 `messages.state` 与 outbox 状态重叠 | 发送中消息写 `messages.state=1`，outbox 只存待发密文与重试时间；ACK 后更新为 2/3 |

## D10 测试与验收

- `go test -race ./...`；crypto 覆盖率 ≥ 90%，关键包 ≥ 80%。
- `web` 用 `bufconn` 做双端集成；`client/cmd/cryhub-e2e` 用真实中继跑双实例文本/文件/重连/轮换。
- 双实例 GUI 联调作为人工验收补充；无证据不得标记完成。
- 验收报告：`docs/verification-report.md`；安全评审：`docs/reviews/security-review.md`。

## D11 明确不做 / 降级

- 不做离线投递、服务端文件暂存、多设备多身份、P2P 直连（与 docs/00 §3 一致）。
- 截屏防护、托盘、通知为尽力而为；不支持的平台/版本降级为提示，不阻塞核心功能。
- 若 Wails v3 在目标机无法构建，回退为"同一 Go 服务层 + 原生 WebView2 壳"，必须先更新本 ADR 与 docs/06，禁止静默降级。
