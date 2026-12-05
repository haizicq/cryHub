# CryHub 密码学设计

> 关联：[架构](01-architecture.md) · [协议](03-protocol.md) · [存储](04-storage.md) · [服务端](05-server.md)

## 1. 目标与不变量

任何实现都必须满足下列不变量，代码评审以此为准：

1. **无密码不可解**：磁盘上的任何内容都不能在没有用户密码的情况下还原，包括主密钥。
2. **中继零知识**：服务端进程内不存在能解密业务内容的密钥；`verifier_seed` 是单向承诺，准入走一次性挑战应答。
3. **域分离**：同一 MasterKey 派生的每个用途密钥都有唯一标签，跨用途不可互换。
4. **绑定上下文**：所有 AEAD 的 AAD 必须包含信道、发送者、消息/文件标识，密文不可跨信道、跨消息搬移。
5. **nonce 不重用**：随机 nonce 使用 192-bit XChaCha20；计数器 nonce 只用于文件块且前缀随机。
6. **密钥可轮换**：信道密钥有 keyID，历史密钥保留在本地 keyring，切换不影响历史解密。
7. **最小明文窗口**：明文只在渲染/计算瞬间存在于内存，不写临时文件、不进日志、不进崩溃转储。

## 2. 算法清单

| 用途 | 算法 | 参数 | 来源 |
|---|---|---|---|
| 密码派生 | Argon2id | m=64 MiB, t=3, p=2, out=32B, salt=32B | `golang.org/x/crypto/argon2` |
| 子密钥派生 | HKDF-SHA256 | salt=nil, info=域标签 | `golang.org/x/crypto/hkdf` |
| 内容加密 | XChaCha20-Poly1305 | 24B nonce, 16B tag | `golang.org/x/crypto/chacha20poly1305` |
| 哈希/校验 | BLAKE3 | 32B 输出 | `lukechampine.com/blake3` |
| 签名 | Ed25519 | 标准 | `crypto/ed25519` |
| 密钥封装 | X25519 + HKDF + XChaCha20-Poly1305 | 临时密钥对 | `crypto/ecdh` |
| 常量时间比较 | `crypto/subtle` | — | 标准库 |
| 受保护内存 | memguard（mlock + 清零） | — | `github.com/awnumar/memguard` |

**为什么不是 AES-GCM**：需要随机 nonce 且不能依赖硬件 AES（老 CPU、虚拟机），XChaCha20 的 192-bit nonce 在随机生成下碰撞概率可忽略；同时避免 AES 查表时序问题。代价是纯软件实现略慢，实测通常仍 > 1 GB/s。

**为什么不是 bcrypt/scrypt**：Argon2id 抗 GPU/ASIC 更强，参数可独立调内存与时间。

## 3. 密钥层级

```
用户密码 P
   │  Argon2id(salt, m=64MiB, t=3, p=2)
   ▼
  KEK (32B)  ── 只用于解包 MasterKey，不参与任何数据加密
   │  XChaCha20-Poly1305 解包（AAD = Vault 头明文部分）
   ▼
 MasterKey (32B, 随机)
   ├─ HKDF(ikm=MasterKey, info="cryhub/v1/store")    → StoreKey   ：SQLite 字段加密
   ├─ HKDF(ikm=MasterKey, info="cryhub/v1/blob")     → BlobKey    ：本地文件 DEK 包裹
   ├─ HKDF(ikm=MasterKey, info="cryhub/v1/identity") → Ed25519 种子：消息签名
   ├─ HKDF(ikm=MasterKey, info="cryhub/v1/box")      → X25519 私钥：轮换密钥解封
   └─ HKDF(ikm=MasterKey, info="cryhub/v1/backup")   → BackupKey  ：加密备份

信道维度（与 MasterKey 完全独立）
 channelKey (32B, 创建者随机)
   ├─ channelID      = Crockford32(BLAKE3(channelKey, "cryhub/v1/channel-id")[:10])
   ├─ verifier_seed  = BLAKE3(channelKey, "cryhub/v1/join-verifier")   # 仅首建信道提交；准入用挑战应答，见协议 §10
   ├─ msgKey(keyID)  = HKDF(channelKey, nil, "cryhub/v1/msg/" + keyID_be)    # keyID 为 4B 大端
   └─ fileKey(keyID) = HKDF(channelKey, nil, "cryhub/v1/file/" + keyID_be)   # 包裹每个文件的随机 DEK
```

HKDF 参数约定（全项目统一）：`HKDF-SHA256(ikm, salt, info)`，`ikm` 为上一级密钥，`salt` 为 nil 或显式域标签，`info` 为 ASCII 域标签；`keyID` 一律按 **4 字节大端** 拼进 info。信道密钥在**每个信道独立随机生成**（32B），因此即使 keyID 碰撞，不同信道的 `msgKey` 也因 ikm 不同而不相同；不存在跨信道密钥复用。

设计取舍：

- **KEK 不直接用于数据加密**。改密时只需重新包裹 32 字节 MasterKey，不必重加密全库。
- **信道密钥不派生自 MasterKey**。它是团队共享秘密，必须能独立生成、分发、轮换、销毁；派生会导致"一人泄露全信道"变成"一设备泄露全信道"。
- **每个文件一个随机 DEK**，用 `fileKey(keyID)` 包裹后随 OFFER 分发。DEK 随机意味着同一文件重复发送也不会产生相同密文；接收方落盘时用本地 `BlobKey` 重新包裹同一 DEK，无需重算内容。`dek_mode` 字段为将来"确定性派生 DEK"预留。

## 4. Vault 文件格式（`vault.head`）

固定长度头 + 变长包裹区。所有多字节整数为大端。

| 偏移 | 长度 | 字段 | 说明 |
|---:|---:|---|---|
| 0 | 8 | magic | `"CRYHUB01"` |
| 8 | 2 | version | 1 |
| 10 | 2 | flags | bit0=启用 memguard，其余保留 |
| 12 | 4 | argonMemKiB | 65536 |
| 16 | 4 | argonTime | 3 |
| 20 | 1 | argonThreads | 2 |
| 21 | 1 | keyLen | 32 |
| 22 | 32 | salt | 随机 |
| 54 | 24 | wrapNonce | 随机 |
| 78 | 2 | wrappedLen | 48（32 密文 + 16 tag） |
| 80 | 48 | wrappedMasterKey | AEAD(KEK, wrapNonce, MasterKey, AAD=头[0..80)) |
| 128 | 32 | identityPub | Ed25519 公钥（可公开，便于核对指纹） |
| 160 | 32 | boxPub | X25519 公钥（可公开） |
| 192 | 8 | createdAt | Unix 秒 |
| 200 | 32 | checksum | BLAKE3(头[0..200))，防误改 |

- 解析顺序：校验 magic/version/checksum → 取 salt 与参数 → 派生 KEK → 解包 MasterKey。任一步失败统一报"密码或文件损坏"，不区分原因。
- 头文件权限：Windows 依赖 ACL，Linux/macOS 设 `0600`。
- `identityPub`/`boxPub` 是公开信息，泄露无风险；但可被用来关联设备，属可接受元数据。

## 5. KDF 参数

| 参数 | 默认 | 可调范围 | 标定方法 |
|---|---|---|---|
| memory | 64 MiB | 32–256 MiB | 低配设备 32 MiB 仍 ≥ 100 ms |
| iterations | 3 | 2–6 | 目标单核 250–500 ms |
| parallelism | 2 | 1–4 | 与服务端无关，仅本地 |
| salt | 32B | 固定 | 建库随机，改密重新生成 |

- 参数写入 Vault 头，升级参数只需重写头（解锁时重新包裹）。
- 解锁在后台 goroutine 执行，前端显示进度动画；连续 5 次失败后指数退避（2s、4s、8s…上限 60s），仅进程内计数，不落盘。
- 密码策略：长度 ≥ 10，zxcvbn 评分 ≥ 3，禁止纯数字；建库界面显示强度条（图标化）。

## 6. 消息签名与 AAD

元数据（`senderID`、`msgID`、`keyID`、`kind`、`ts`）由 [协议 §3](03-protocol.md#3-帧结构) 的 protobuf 字段承载，**不另造一套二进制头**。加密与签名只基于这些字段的规范序列化，避免两份布局漂移。

每个 `Data` 帧做两件事：AEAD 加密载荷；Ed25519 签名关键字段（不含 `sig` 自身）。规范签名原文（严格字节序）：

```
sign_input = "cryhub/v1/data" || channelID(16B) || senderID(8B) || msgID(16B)
             || keyID(4B BE) || kind(1B) || ts(8B BE)
             || targetLen(1B) || targetID(0|8B) || ciphertext
sig = Ed25519_sign(identityKey, BLAKE3(sign_input))
```

AAD 使用同一串的头部部分（保证"签什么就绑什么"）：

```
aad = "cryhub/v1/data" || channelID || senderID || msgID || keyID || kind || ts
      || targetLen(1B) || targetID(0|8B)
```

规则：

- 接收方**先验签、后解密**，避免对恶意密文做解密运算。
- `target_id` 必须纳入签名与 AAD，否则持有密钥的成员可把广播消息改写成定向消息。协议层限制 `target_id` 只允许出现在 ROTATE / FILE_CTRL / READ / RECALL 四类帧，其余帧带 target 一律拒绝（`TARGET_FORBIDDEN`）。
- `senderID = BLAKE3(ed25519Pub)[:8]`，服务端不校验（无密钥），由接收方校验。
- AAD 防篡改与跨信道/跨消息搬移；签名防伪造与抵赖，两者不可互相替代。
- 重放防护：本地 `(senderID, msgID)` 去重表保留 30 天 + LRU 20 万条（见协议 §11），并拒绝 `|now − ts| > 5 分钟` 的帧；outbox 重发会重签 ts，不受该窗口限制。
- 文件块帧（`kind=FILE_CHUNK`）`sig` 可为空：完整性由块级 AEAD + 文件整体 BLAKE3 保证，逐块签名开销过大。
- 填充（P2）：`ciphertext` 长度固定分档（1K/4K/16K/64K），减少长度侧信道。

## 7. 信道密钥轮换

### 7.1 keyID

`keyID = BLAKE3(channelKey, "cryhub/v1/key-id")[:4]`，4 字节，随信道密钥天然唯一（碰撞概率 2⁻³²，客户端建库时检测冲突并拒绝导入）。

### 7.2 轮换消息

`kind=ROTATE` 的 DATA 帧，其密文用**旧 key** 加密，内层载荷：

```
newKeyID(4) || newKey(32) || effectiveFrom(8) || reason(1)
```

用于所有成员都在线且无成员变更的场景。若成员被移除或需要防止被移除者获得新钥，则改用**逐成员单播**：

```
SealedBox = ephPub(32) || nonce(24) || AEAD(sharedKey, nonce, newKeyID||newKey, AAD="cryhub/v1/rotate"||channelID||recipientID)
sharedKey = HKDF(X25519(eph, recipientPub), "cryhub/v1/rotate")
```

- 每个成员单独封装，被移除者不在名单内，无法获得新钥。
- 服务端只转发，无法解封（没有私钥）。
- **必须签名**：单播帧整体走 §6 的 Data 签名；接收方只接受来自当前 Owner 的 ROTATE（Owner 的 memberID 在信道元数据中固定），其余成员发来的 ROTATE 丢弃并告警。
- **防回滚**：轮换带单调 `epoch`（= keyID 的字典序，或单独的 u64 计数），小于等于本地已见 epoch 的 ROTATE 一律丢弃，防止重放旧帧把成员拉回已泄露的密钥。
- `ephPub` 与 `recipientID` 必须进 AAD；否则攻击者可把自己生成的临时公钥拼到别人的封装上（KCI）。

### 7.3 触发规则

| 触发 | 强制 | 说明 |
|---|---|---|
| Owner 手动轮换 | 是 | UI 一键，二次确认 |
| 移除成员 | 是 | 移除后立即逐成员单播新钥 |
| 新成员加入 | 是（默认） | 加入即轮换：新成员只拿到当前密钥，读不到加入前历史；可在信道设置中关闭（不推荐） |
| 定期 | 可选 | 30/90 天，默认关闭 |
| 疑似泄露 | 是 | 建议同时作废旧邀请链接 |

### 7.4 历史密钥

`channel_keys(keyID, key_ciphertext, created_at, retired_at)`，全部用 StoreKey 加密。轮换不删除旧钥，否则历史消息永久不可读。信道退出时整条删除。

> 客户端实现：`client/internal/security` 提供版本化 `Keyring`（Active/Lookup/Retired/Forget）与 45B 轮换载荷编解码；`service.rotateChannelKey` 落库新钥、保留旧钥并标 `retired_at`，再按剩余成员逐个 SealedBox 单播。接收端校验 Owner 来源与单调 epoch，重复/回滚帧丢弃告警。

## 8. 文件加密

### 8.1 blob 格式（本地与传输一致）

```
magic "CRYBLB1" (8)
version u16 (1)
alg u8 (1 = XChaCha20-Poly1305)
chunkSize u32 (262144)
fileID [16]
noncePrefix [16]        随机，每块 nonce = prefix || uint64_be(index)
wrappedDEK [48]         AEAD(BlobKey 或 channelFileKey, nonce, DEK)
plainSize u64
blake3 [32]             明文的整体哈希
chunks...
```

每块：`ciphertext(≤ chunkSize + 16B tag)`。**传输与落盘用不同 AAD，不能混用**：

- 传输（`FILE_CHUNK` 帧内）：`"cryhub/v1/chunk" || channelID || senderID || fileID || index(8B BE) || total(4B BE)`
- 本地 blob：`"cryhub/v1/blob" || fileID || index(8B BE) || total(4B BE)`

nonce 固定 24B：`prefix(16B 随机，每文件一次) || index_be(8B)`，与 XChaCha20-Poly1305 的 nonce 长度严格一致；index 溢出（> 2⁶⁴-1）不可能发生（单文件 ≤ 2 GiB / 256 KiB = 8192 块）。

- 传输时块作为 `FILE_CHUNK` 帧载荷，接收方按 index 落位，位图记录缺失块，支持断点续传。
- **落盘重加密**：接收方解密得到明文块后，立即用本地 `BlobKey` 包裹的 DEK 重加密写盘，明文块用完即清零。
- **转发**：读本地 blob → 用 BlobKey 解密 → 用目标信道 fileKey 加密 → 发送，全程 `io.Pipe`，无临时文件。
- 大文件按 4 块并行加解密，内存上限 = 4 × 256 KiB × 并发传输数。

### 8.2 DEK 分发

OFFER 载荷（与 [协议 §4](03-protocol.md#4-业务类型datakind) 一致）：`fileID(16) || nameLen(2) || name || size(8) || blake3(32) || totalChunks(4) || dekMode(1) || wrappedDEK(48)`，外层用信道 `msgKey(keyID)` 加密；`wrappedDEK = AEAD(fileKey(keyID), nonce, DEK)`，接收方解出 DEK 后仅在内存使用，落盘时改用 `BlobKey` 重新包裹。

## 9. 身份与信任

- **身份密钥**：Ed25519，种子由 MasterKey 经 HKDF 派生 → 同一 Vault 恒定；多设备需显式"派生设备子身份"（预留，本期不做）。
- **指纹**：`Crockford32(BLAKE3(ed25519Pub)[:10])` → 16 字符，分组显示 `ABCD-EFGH-IJKL-MNOP`。
- **TOFU**：首次见到某 memberID 的公钥即记录；后续公钥变化触发红色告警，要求人工确认。
- **SAS 短认证串**：定义唯一算法，避免两端算出不同结果：`SAS = 6 × (u16_be(BLAKE3("cryhub/v1/sas" || sorted(memberID_A, memberID_B) || pubA || pubB)[2i:2i+2]) mod 2048)`，词表固定 2048 词（中/英各一份，随版本锁定）。群信道用**全体成员公钥排序后**生成唯一信道 SAS，由 Owner 带外广播；成员变动后 SAS 必然变化，需重新核对。
- 新成员首次上线时，客户端展示其 SAS 与指纹，由 Owner 或已有成员带外确认后才标记 `trust=1`。
- 服务端不认证身份，只按 channelID 分组；因此**必须**有 SAS 或带外核对邀请者指纹的流程，文档在 UI 中提供入口。

## 10. 密钥生命周期与内存

| 阶段 | 处理 |
|---|---|
| 建库 | 生成 MasterKey/盐/身份密钥，包装后写头，内存保留 MasterKey |
| 解锁 | KDF → 解包 → 派生 4 个子密钥 → 全部放入 memguard Enclave |
| 使用 | 每次取用 `Open()` 拿临时缓冲，用完 `Destroy()` |
| 锁定 | 销毁 Enclave，清零所有缓冲；关闭 DB 连接；清空前端状态 |
| 改密 | 新盐 + 新 KEK，重新包裹同一 MasterKey，原子替换头文件（写临时文件 + fsync + rename）；**不轮换 MasterKey**：旧 KEK 已失效，重包全库 blob 无安全收益且代价极高 |
| 退出 | 同锁定，并触发 GC 前的显式清零 |
| 崩溃 | 不写转储（见 §13），内存随进程消失 |

实现注意：

```go
// 错误示范：密钥留在普通 []byte 里，可能被换页、被转储
key := hkdf.Expand(...)

// 推荐：memguard 包裹，显式销毁
buf, _ := memguard.NewBufferFromBytes(hkdf.Expand(...))
defer buf.Destroy()
```

- Go 的 `[]byte` 可能被 GC 复制，单纯 `for i := range b { b[i]=0 }` 不能保证清除所有副本；因此密钥一律走 memguard，普通缓冲只放派生后的短期值并及时清零。
- 禁止把密钥、密码、明文放进 `fmt.Errorf`、日志、panic 消息。

## 11. 威胁模型

### 11.1 攻击者能力

| 编号 | 能力 | 假设 |
|---|---|---|
| A1 | 完全控制中继服务器（读内存、改代码、录流量） | 强攻击者，必须假设 |
| A2 | 拿到客户端磁盘镜像（关机状态） | 常见取证场景 |
| A3 | 网络中间人（可替换邀请链接中的地址） | 可能 |
| A4 | 信道内的恶意成员（持有合法密钥） | 内部威胁 |
| A5 | 暴力破解密码 | 离线，有 GPU 集群 |
| A6 | 拿到旧邀请链接（已退出成员） | 常见 |
| A7 | 物理接触运行中的设备（内存取证、截屏） | 超出防护范围 |

### 11.2 STRIDE 对照

| 威胁 | 场景 | 防护 | 残余风险 |
|---|---|---|---|
| Spoofing | 伪造他人发送消息 | Ed25519 签名 + TOFU + SAS | 未核对 SAS 时可被中继替换公钥 |
| Tampering | 篡改密文或头部 | AEAD + 签名 + AAD 绑定 | 中继可丢弃消息（DoS，不可检测） |
| Repudiation | 成员否认发送 | 签名可作证据（但密钥可被窃取） | 非法律级不可否认 |
| Information disclosure | 中继读内容 / 磁盘取证 | 端到端加密 + 本地全密 | 运行中内存、截屏、输入法 |
| Denial of service | 占位、灌流量、慢消费者 | verifier 挑战应答、限流、队列上限 | channelID 泄露可占位 |
| Elevation of privilege | 非成员读信道 | 无密钥不可解 | 邀请链接外泄 |
| 元数据分析 | 通信图谱 | 仅减少日志 | 时间/大小/在线状态可见 |

### 11.3 明确不防

- 终端已被完全控制（键盘记录、屏幕录制、内存 dump）。
- 用户主动转发、截屏、把邀请链接发到公开渠道。
- 流量分析推断"谁在和谁通信、何时通信、发了多大文件"。
- 服务端被 DDoS 导致不可用。
- 密码被社工或穷举（Argon2id 只是抬高成本）。
- SSD 上的"安全删除"不可靠（TRIM/Wear Leveling），删除只是逻辑删除。

## 12. 已知弱点与缓解

| 弱点 | 影响 | 缓解 |
|---|---|---|
| 无前向安全性（共享信道密钥） | 密钥泄露可解**泄露前**的历史与之后消息 | 轮换只能限制泄露后新消息的暴露面，不能挽回历史；成员变动强制换钥；文档如实标注，不承诺 PFS |
| channelID 泄露 | 可被占位 DoS | verifier 承诺 + 挑战应答（防重放 HELLO）、空信道 10 分钟 TTL、失败计数、客户端一键重建信道、运维白名单 |
| 服务端重启丢失 verifier_seed | 首个连接者重建信道，可能被抢注 | 客户端 JOINED 中核对成员公钥集合；运维启动时预注册 verifier；TTL 到期释放被占位信道 |
| Owner 权限非强制 | 恶意客户端伪造管理动作 | 管理帧签名 + 客户端二次确认 + 成员人工核对 |
| 中继可选择性丢弃 | 消息静默丢失 | ACK/已读回执、用户可感知"未送达"；不承诺抗审查 |
| 时钟偏差 | 消息被判过期 | 5 分钟容忍窗，客户端显示本地时间 |
| 本地库元数据 | 时间、大小、条数泄露 | 文档列出；可选时间桶化（P2） |

## 13. 实现检查单

- [ ] 所有 AEAD 调用都传非空 AAD，且 AAD 含信道与实体标识。
- [ ] 不存在 `rand.Read` 之外的随机源；`math/rand` 禁用。
- [ ] 所有比较密钥/verifier 的地方使用 `subtle.ConstantTimeCompare`。
- [ ] 所有密钥缓冲用 memguard，`defer Destroy()`。
- [ ] 所有错误信息不含密钥、密码、明文、完整路径。
- [ ] 邀请链接解析失败不 panic，长度与字符集严格校验。
- [ ] 文件块索引与总数做上限校验（防 2⁶⁴ 分配）。
- [ ] keyID 冲突在建库/导入时检测。
- [ ] 所有 `Data` 帧 `sig` 非空（`FILE_CHUNK` 例外，但其 AAD 必含 `channelID‖senderID`）。
- [ ] `target_id` 只出现在白名单 kind（ROTATE/FILE_CTRL/READ/RECALL）。
- [ ] ROTATE 只接受 Owner 发起，且 `epoch` 严格递增；旧 epoch 直接丢弃并告警。
- [ ] SAS 输入按 memberID 排序，两端结果一致（单测固定向量）。
- [ ] 锁定 / 退出时销毁前端页面（不只遮罩），并清空明文缓存。
- [ ] 单测覆盖：错误密码、篡改 1 bit、AAD 错配、nonce 复用检测、邀请码往返、跨信道重放。

## 14. 测试向量要求

| 用例 | 输入 | 期望 |
|---|---|---|
| KDF 固定向量 | 固定密码/salt/参数 | 输出 32B 固定值（跨版本不得变化） |
| 包裹往返 | MasterKey + KEK | 解包一致；改 1 bit 失败 |
| 消息 AEAD | 固定 key/nonce/AAD/明文 | 密文固定值；AAD 改 1 字节失败 |
| 邀请码往返 | 随机字段 | 解析后逐字段相等 |
| keyID 冲突 | 构造同前缀密钥 | 导入时拒绝 |
| 轮换解封 | 两对 X25519 | 仅目标私钥可解 |
| 文件块越界 | index ≥ total | 拒绝且不分配内存 |
| 挑战应答 | 固定 seed/nonce | proof 固定值；换 nonce 不通过；同一 nonce 第二次失败 |
| 身份绑定 | memberID ≠ BLAKE3(pub)[:8] | 拒绝（IDENTITY_MISMATCH） |
| 轮换回滚 | 重放旧 epoch 的 ROTATE | 丢弃并告警，当前 key 不变 |
| SAS 一致性 | A/B 两端交换拼接顺序 | 得到同一组 6 词 |
