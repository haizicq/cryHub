# CryHub 总体架构

> 关联：[概览](00-overview.md) · [密码学](02-crypto.md) · [协议](03-protocol.md) · [服务端](05-server.md) · [UI](06-ui.md)

## 1. 系统上下文

```
┌─────────────┐        gRPC/TLS（单向双向流）        ┌──────────────┐
│  CryHub 客户端 A │ ◄──────────────────────────────► │  CryHub 中继   │
│  (Wails 3)     │       仅密文 + 元数据              │  (Go, 内存)   │
└──────┬────────┘                                    └──────┬───────┘
       │ 本地全密存储                                          │ 仅存
┌──────▼────────┐                                    ┌──────▼───────┐
│ Vault 目录     │                                    │ 在线会话表     │
│ (SQLite+Blob) │                                    │ channelID→peer│
└───────────────┘                                    └──────────────┘
       ▲                                                     ▲
       │ 同一套协议                                           │
┌──────┴────────┐                                            │
│  CryHub 客户端 B │ ◄──────────────────────────────────────────┘
│  (Wails 3)     │
└───────────────┘
```

信任边界：

1. **客户端进程内**：唯一持有明文与密钥的地方。进程内存被攻破 = 全盘失守（威胁模型明确接受）。
2. **客户端磁盘**：只有密文。攻击者拿到 Vault 目录，等价于面对 Argon2id 暴力破解。
3. **网络**：TLS 保护传输，信道密钥保护内容。中继可见的元数据见 [§6](#6-元数据暴露面)。
4. **中继内存**：可见信道 ID、成员 ID、消息大小与时间，不可见内容、不可见密钥。

## 2. 组件分解

### 2.1 客户端（`client/`，Wails 3 应用）

| 组件 | 职责 | 关键约束 |
|---|---|---|
| `service/VaultService` | 建库、解锁、锁定、改密、会话状态 | 唯一持有 MasterKey 的地方，导出方法只返回状态不返回密钥 |
| `service/ChannelService` | 信道 CRUD、邀请、成员、轮换 | 所有写入走 store 层加密 |
| `service/MessageService` | 发送/接收/搜索/撤回 | 明文只在函数栈内短期存在 |
| `service/TransferService` | 文件分块、收发、断点续传、转发 | `io.Pipe` 流式，禁止临时明文文件 |
| `service/RelayService` | gRPC 连接管理、重连退避、心跳 | 断线不丢本地待发队列 |
| `vault` | Vault 头解析、KDF、密钥包裹 | 不依赖 UI，可单测 |
| `store` | SQLite + 字段级 AEAD + blob 读写 | 所有敏感列强制加密，AAD 绑定行标识 |
| `crypto` | 见 `shared/crypto` | 纯函数，可单测 |
| `frontend` | Vue 3 + TS + Tailwind + Lucide | 不接触密钥，只拿状态与明文片段 |

### 2.2 中继（`web/`）

| 组件 | 职责 |
|---|---|
| `relay` | gRPC 服务实现，帧编解码，TLS 终止，连接生命周期 |
| `hub` | 内存路由：`channelID → channelState{verifier, peers}`，扇出、背压、限流 |
| `config` | 配置文件 + 环境变量 + 校验 |
| `metrics` | Prometheus 指标、健康检查、admin 本地口 |

中继**没有**数据库、没有对象存储、没有缓存目录。唯一的持久化是配置文件本身。

### 2.3 共享库（`shared/`）

| 包 | 内容 | 使用方 |
|---|---|---|
| `shared/crypto` | KDF、AEAD、密钥包裹、信道派生、邀请码、身份签名、SAS | 客户端 + 测试 |
| `shared/wire` | 帧结构、编解码、大小校验、版本协商 | 客户端 + 服务端 |
| `shared/ids` | UUIDv7、Crockford Base32、指纹格式化 | 双方 |

## 3. 技术栈与版本

| 层 | 选型 | 版本约束 | 理由 |
|---|---|---|---|
| 桌面框架 | Wails v3 | `v3.0.0`（2026-10-26 发布）/ `v3.1.0`（2026-11-01） | 官方 v3 桌面端为稳定范围，要求 Go 1.26；来源：wails.io 发布公告与 v3.wails.io |
| Go | Go | ≥ 1.26 | Wails v3 的构建要求 |
| 前端 | Vue 3 + TypeScript + Vite + Tailwind CSS 4 + Lucide | 最新稳定 | 体积小、模板支持、图标按需引入 |
| RPC | gRPC-Go（HTTP/2 + TLS 1.3） | 最新稳定 | 双向流天然适合长连接帧 |
| 序列化 | Protocol Buffers v3 | proto3 | 跨语言、向前兼容 |
| AEAD | XChaCha20-Poly1305（`golang.org/x/crypto`） | — | 192-bit 随机 nonce，无需计数器状态，无 AES 硬件依赖 |
| KDF | Argon2id + HKDF-SHA256 | — | 抗 GPU/ASIC，域分离 |
| 哈希 | BLAKE3 | — | 快、可派生密钥、适合文件校验 |
| 签名 | Ed25519 | 标准库 | 短签名、快速验证 |
| 密钥交换 | X25519 | 标准库 | 轮换密钥封装 |
| 本地库 | SQLite（`modernc.org/sqlite`，纯 Go） | — | 无 CGO，交叉编译友好 |
| 受保护内存 | `memguard` | — | `mlock` 防换页落盘 |
| 可观测 | Prometheus + `/healthz` | — | 不含内容 |

> 版本锁定策略：`go.mod` 固定 Wails 与 gRPC 小版本，升级需过一遍 `docs/07-roadmap.md` 的升级检查单。

## 4. 仓库结构

```
cryHub/
├── go.work                     # client / server / shared 三模块工作区
├── docs/                       # 本套设计文档
├── proto/cryhub/v1/relay.proto # 唯一协议契约
├── buf.yaml / buf.gen.yaml     # 代码生成配置
├── shared/                     # module: cryhub/shared
│   ├── crypto/                 # KDF/AEAD/包裹/信道/邀请/身份
│   ├── wire/                   # 帧编解码
│   └── ids/                    # ID 与指纹
├── web/                        # module: cryhub/server（目录名按产品要求为 web）
│   ├── cmd/cryhub-relay/
│   └── internal/{config,hub,relay,metrics}
└── client/                     # module: cryhub/client（Wails 3）
    ├── main.go
    ├── internal/{vault,store,relayclient,transfer,service}
    ├── frontend/               # Vue 3 工程
    └── Taskfile.yml
```

依赖方向：`client → shared`、`server → shared`，`shared` 不反向依赖。`shared/crypto` 不依赖 `wire`，保证密码学层可独立审计。

## 5. 关键流程

### 5.1 首次启动建库

```
用户输入密码 P（二次确认）
 → 生成 salt(32) / MasterKey(32) / 身份种子
 → KEK = Argon2id(P, salt, m=64MiB, t=3, p=2)
 → wrapped = XChaCha20Poly1305(KEK, nonce, MasterKey, AAD=header)
 → 写 vault 头；创建 store.db（加密空库）；初始化身份密钥
 → 进入已解锁状态
```

### 5.2 创建信道并邀请

```
Owner: 生成 channelKey(32) → channelID = B32(BLAKE3(channelKey,"channel-id")[:10])
     → verifier_seed = BLAKE3(channelKey,"join-verifier")
     → 写本地 channels/channel_keys（加密）
     → 连中继，HELLO(channelID, verifier, 身份公钥)
     → 生成邀请包（含 relay 地址、channelID、channelKey、过期时间、Owner 指纹）
     → 分享链接 / .cryhub 文件 / 二维码
```

### 5.3 成员加入

```
成员导入邀请 → 本地存信道（加密）→ 派生 verifier_seed
 → 连中继 HelloRequest(channelID) → 服务端 Challenge(nonce, 60s)
 → Hello(proof=HMAC(seed, ctx‖nonce), sig) → 服务端校验身份绑定/自签名/proof
     · 信道不存在：存 verifier_seed（首个到达者定义）
     · 已存在：seed 不匹配则 VERIFIER_REJECT（信道 10 min TTL 后可重建）
 → JOINED 返回 roster（memberID + 公钥 + 在线状态）
 → 客户端 TOFU：首次记录的成员公钥指纹入库；后续不一致则红标告警
```

### 5.4 发送文本消息

```
输入 → msgID=UUIDv7 → keyID=当前信道密钥版本
 → ciphertext = AEAD(channelKey(keyID), AAD=channelID|sender|msgID|keyID|ts)
 → sig = Ed25519(identity, BLAKE3(header|ciphertext))
 → 写入 outbox（密文）→ gRPC DATA → 中继校验帧大小/限流 → 扇出给同信道在线 peer
 → 接收方验签 + 解密 → 入库 → 推送前端事件 message:new
 → 发送方收到 ACK（服务端已入队）→ 从 outbox 移除
```

### 5.5 发送文件

```
发送方：生成 fileID + DEK(32) → 计算明文的 BLAKE3（流式）
 → FILE_OFFER{fileID, name, size, blake3, wrappedDEK(用信道 fileKey 包裹)}
 → 逐块加密：chunk_i = AEAD(key=HKDF(channelKey,"file/"+keyID+fileID), nonce=prefix||i, AAD=fileID|i|total)
 → 中继转发；接收方逐块解密 → 立即用本地 file 主密钥重加密写 blob → 更新位图
 → 全部到齐后校验 BLAKE3 → 标记完成 → ACK 给发送方
```

> DEK 由发送方生成，用**信道密钥**包裹后放进 OFFER 的 payload；接收方解出 DEK 后只在内存使用。

### 5.6 密钥轮换

```
触发（Owner 手动 / 成员移除 / 到期）
 → 生成 newKey(32) + newKeyID
 → 对每个成员：sealed = SealedBox(memberX25519Pub, newKeyID||newKey, AAD=channelID|memberID|keyID)
 → 广播 ROTATE（旧 key 加密的控制帧，或逐成员单播）
 → 各成员：解封 → 写入 keyring → 切换当前 keyID → 之后的 DATA 用新 key
 → 历史消息保留旧 keyID，仍可解
```

## 6. 元数据暴露面

即使内容全密，以下信息仍可能被中继或流量观察者看到，**文档如实列出**：

| 项 | 暴露程度 | 缓解 |
|---|---|---|
| channelID | 中继可见 | 高熵、不写入日志、可轮换 |
| memberID / 设备 ID | 中继可见 | 与真实身份无绑定，指纹随机生成 |
| 在线时间与 IP | 中继可见 | 建议中继不记录访问日志 |
| 消息长度与时间 | 中继可见 | 可选填充到固定分档（P2） |
| 文件大小与块数 | 中继可见 | 同上 |
| 信道成员数量 | 中继可见 | 无 |
| 消息内容 / 文件名 / 文件内容 | 不可见 | AEAD + AAD 绑定 |

## 7. 并发模型

### 7.1 客户端

- Wails 服务方法为并发调用入口，所有状态用 `sync.RWMutex` 或串行 actor 保护。
- 每个信道一个接收 goroutine，写入 store 用单写者队列，避免 SQLite 写竞争。
- 文件传输用固定大小缓冲池（`sync.Pool`，256 KiB），每连接最多 4 个在途块。
- 加密操作不持有全局锁，密钥对象不可变，轮换时原子替换指针。

### 7.2 服务端

- 每连接：一个读 goroutine + 一个写 goroutine + 一个发送队列（`chan []byte`，容量 32）。**除 writer 外任何 goroutine 不得调用 `Send`**。
- hub 用 `sync.RWMutex` 保护 `map[channelID]*channelState`；每个 Channel 另有自己的 `RWMutex` 保护成员表，扇出先快照再释放锁。
- 扇出在调用方 goroutine 中完成，向每个 peer 的非阻塞 `select` 投递；`sendBytes` 用 CAS 维护，队列满即断开慢消费者，**扇出循环内禁止 `go`**。
- 全局内存预算用原子计数，统计队列字节 + goroutine 栈 + gRPC 流缓冲；达到预算拒新连接，0.9 倍时驱逐最慢 5%（带滞回）。

## 8. 错误处理与降级

| 场景 | 行为 | 用户可见 |
|---|---|---|
| 中继不可达 | 指数退避重连（1s→30s，带抖动），保留 outbox | 顶栏图标变红 + 一行状态 |
| 发送时对端离线 | 消息入 outbox，标记"未送达" | 单条气泡右上角感叹号图标 |
| 帧过大 | 客户端发送前拦截；服务端返回 `FRAME_TOO_LARGE` | 提示"文件/消息过大" |
| 验签失败 | 丢弃并记录本地审计事件（不含内容） | 该成员消息区显示红色盾牌图标 |
| 密钥版本缺失 | 请求对方重发 ROTATE；仍缺则标记"无法解密" | 气泡占位 + 锁图标 |
| Vault 损坏 | 拒绝启动，给出备份恢复入口 | 全屏错误态 |
| 密码错误 | 解包失败，仅提示"密码错误"，不区分原因 | 输入框抖动 |

## 9. 性能预算

| 环节 | 预算 | 手段 |
|---|---|---|
| 解锁 | ≤ 600 ms | Argon2id m=64MiB/t=3/p=2，异步执行 + 进度指示 |
| 消息加密 | ≤ 1 ms / 条 | 复用 AEAD 实例，密钥缓存 |
| 消息入库 | ≤ 5 ms（乐观更新到落盘 < 50 ms） | WAL + 批量提交（16 ms 窗口），关键状态 FULL |
| 文件加密 | ≥ 150 MiB/s | 分块并行（≤ 4 并发），BLAKE3 流式 |
| 前端渲染 | 首屏 ≤ 800 ms | 路由懒加载、游标分页 200 条、图标按需 |
| 客户端内存 | RSS < 450 MB（含 WebView） | 固定缓冲池，不缓存全部历史 |

## 10. 部署拓扑

| 形态 | 说明 |
|---|---|
| 单机二进制 | `cryhub-relay.exe` / Linux 二进制，systemd 或 Windows 服务托管 |
| 容器 | `read_only: true`、`tmpfs /tmp`、`--cap-drop ALL`、`mem_limit 1g` + `memswap_limit 0` + `GOMEMLIMIT=800MiB` |
| 反向代理 | 若前面挂 Nginx/Caddy，必须开启 HTTP/2 透传（gRPC），TLS 由代理或进程终止 |
| 多实例 | 不支持（内存态无法共享）；扩容靠分信道部署多实例 + 不同邀请地址 |

## 11. 未决事项

见 [07-roadmap.md §12](07-roadmap.md#12-待决策项)。
