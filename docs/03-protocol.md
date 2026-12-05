# CryHub 协议设计

> 关联：[架构](01-architecture.md) · [密码学](02-crypto.md) · [存储](04-storage.md) · [服务端](05-server.md)
> 契约文件：`proto/cryhub/v1/relay.proto`（本文档与其保持同步，改一处必须改另一处）

## 1. 设计要点

1. **一条流承载全部业务**：注册、在线状态、消息、文件块、轮换、心跳都走同一个 gRPC 双向流，避免多连接带来的状态同步与 NAT 问题。
2. **中继不理解内容**：服务端只按 `channel_id` 路由，不解析 `ciphertext`；但**必须**做两项无密钥校验：`member_id == BLAKE3(ed25519_pub)[:8]` 与 Hello 自签名，否则可伪造他人身份顶替。
3. **帧有硬上限**：单帧 ≤ 320 KiB，超限直接拒绝，防止内存放大攻击。
4. **无离线存储**：`ACK` 只表示"已入队/已转发"，不表示"已送达"。送达状态由应用层回执决定。
5. **版本可协商**：`proto_version` 不在支持列表内直接拒绝，不做降级兼容。

## 2. 服务定义

```proto
syntax = "proto3";
package cryhub.v1;
option go_package = "cryhub/shared/wire/gen;wirepb";

service Relay {
  // 单条双向流承载全部帧
  rpc Session(stream ClientFrame) returns (stream ServerFrame);
}
```

## 3. 帧结构

### 3.1 客户端 → 服务端

```proto
message ClientFrame {
  uint32 seq = 1;              // 客户端自增；携带 Hello 的那一帧的 seq 参与 hello_input（§10），其余帧仅用于调试与单连接内去重
  oneof body {
    HelloRequest hello_request = 9;
    Hello hello = 10;
    Data  data  = 11;
    Ack   ack   = 12;
    Ping  ping  = 13;
    Leave leave = 14;
  }
}

// 第一步：只声明意图，不提交任何凭证
message HelloRequest {
  string channel_id    = 1;    // 16 字符 Crockford Base32
  uint32 proto_version = 2;    // 1
  uint64 capabilities  = 3;    // 位图，见 §12
}

message Hello {
  string channel_id    = 1;
  bytes  member_id     = 2;    // 8B，必须 == BLAKE3(ed25519_pub)[:8]
  bytes  device_id     = 3;    // 16B，本地随机，同一 member 最多 2 个设备
  bytes  ed25519_pub   = 4;    // 32B
  bytes  x25519_pub    = 5;    // 32B
  bytes  join_verifier = 6;    // 32B，仅首建信道时提交；已存在信道置空
  int64  ts            = 7;    // 毫秒
  uint32 proto_version = 8;
  string client_version= 9;    // 仅日志
  uint64 capabilities  = 10;
  bytes  nonce_echo    = 11;   // 服务端 Challenge 下发的 32B nonce 原样回填
  bytes  proof         = 12;   // 32B。HMAC-SHA256(verifier_seed, "cryhub/v1/join"||channel_id||member_id||nonce)；
                               // 首建信道时 join_verifier 即 seed，已存在信道时 seed 由服务端持有，故 proof 恒定必填
  bytes  sig           = 13;   // Ed25519 覆盖 §10 定义的 hello_input
}

message Data {
  string channel_id  = 1;
  bytes  sender_id   = 2;      // 8B
  bytes  msg_id      = 3;      // 16B UUIDv7
  uint32 key_id      = 4;
  uint32 kind        = 5;      // 见 §4
  int64  ts          = 6;
  bytes  ciphertext  = 7;      // 业务密文（含内层结构）
  bytes  sig         = 8;      // Ed25519；FILE_CHUNK / TYPING 可空，其余 kind 必须有
  bytes  target_id   = 9;      // 定向单播，仅白名单 kind 可用（见 §4）
}

message Ack {
  bytes  msg_id      = 1;
  uint32 status      = 2;      // 0=accepted 1=rejected 2=rate_limited 3=no_peer
  string detail      = 3;
}

message Ping  { int64 ts = 1; }
message Leave { uint32 reason = 1; }
```

### 3.2 服务端 → 客户端

```proto
message ServerFrame {
  uint32 seq = 1;
  oneof body {
    Challenge challenge = 9;
    Joined   joined   = 10;
    Presence presence = 11;
    Data     data     = 12;
    Ack      ack      = 13;
    Pong     pong     = 14;
    Error    error    = 15;
  }
}

// 准入挑战：收到 HelloRequest 后下发，一次性
message Challenge {
  bytes nonce      = 1;   // 32B 随机
  int64 expires_at = 2;   // 服务器时钟，默认 +60s
}

message Joined {
  string channel_id     = 1;
  bytes  self_member_id = 2;
  repeated RosterMember roster = 3;
  bool   channel_created = 4;   // true = 本次连接重建了服务端丢失的信道
  int64  server_time    = 5;
  uint32 max_frame_bytes= 6;
  uint64 capabilities   = 7;    // 服务端能力位图
}

message RosterMember {
  bytes  member_id   = 1;
  bytes  ed25519_pub = 2;
  bytes  x25519_pub  = 3;
  uint32 status      = 4;       // 0 离线 1 在线 2 离开
  int64  joined_at   = 5;
}

message Presence {
  bytes  member_id = 1;
  uint32 status    = 2;
  int64  ts        = 3;
}

message Pong { int64 ts = 1; }

message Error {
  uint32 code          = 1;     // 见 §6
  string message       = 2;     // 仅用于运维排查，不含敏感信息
  uint32 retry_after_ms= 3;
}
```

### 3.3 字段级约束（服务端按此顺序校验，命中即拒绝）

| 字段 | 约束 | 违反时错误码 |
|---|---|---|
| `HelloRequest.channel_id` | 恰 16 字符 Crockford Base32（禁用 I/L/O/U，大小写均可） | 1000 `CHANNEL_INVALID` |
| `HelloRequest.proto_version` | ∈ {1} | 1004 `VERSION_UNSUPPORTED` |
| `Hello.channel_id` | 归一化（大写）后必须等于本流已绑定值 | 1000 `CHANNEL_INVALID` |
| `Hello.member_id` | 8 B，且 == `BLAKE3(ed25519_pub)[:8]` | 1005 `IDENTITY_MISMATCH` |
| `Hello.device_id` | 16 B（本地随机，不参与身份运算） | 1005 `IDENTITY_MISMATCH` |
| `Hello.ed25519_pub` / `x25519_pub` | 各 32 B | 1005 `IDENTITY_MISMATCH` |
| `Hello.nonce_echo` | 32 B，且等于本流当前有效 Challenge nonce（旧 nonce/空串均拒） | 3005 `CHALLENGE_REQUIRED`；已用过的 nonce → 3004 `CHALLENGE_EXPIRED` |
| `Hello.proof` | 32 B，`HMAC-SHA256(verifier_seed, ctx…)` | 1001 `VERIFIER_REJECT` |
| `Hello.sig` | 64 B Ed25519，覆盖 §10 的 `hello_input`（含 `ClientFrame.seq`） | 1005 `IDENTITY_MISMATCH` |
| `Hello.ts` | 毫秒 Unix 时间，`\|ts-now\| ≤ 5 min` | 1005 `IDENTITY_MISMATCH` |
| `Hello.join_verifier` | 32 B；仅首建信道时提交，已存在信道必须为空 | 1001 `VERIFIER_REJECT` |
| `Data.channel_id` | 归一化后必须等于本连接绑定值 | 3001 `NOT_REGISTERED` |
| `Data.sender_id` | 8 B，必须等于本连接 `member_id` | 3001 `NOT_REGISTERED` |
| `Data.msg_id` | 16 B（UUIDv7） | 丢弃并计数 |
| `Data.kind` | 1..11（§4）；表外值丢弃并计数，**不回错误**（防止放大） | — |
| `Data.target_id` | 8 B；仅 kind ∈ {5 FILE_CTRL, 6 RECALL, 8 READ, 9 ROTATE} 可用 | 2006 `TARGET_FORBIDDEN`（同连接 10 s 内最多一条，不断流） |
| `Data.ciphertext` | 非空且序列化后整帧 ≤ 320 KiB | 空 → 丢弃并计数；超限 → 2001 `FRAME_TOO_LARGE` |
| `ClientFrame.seq` | uint32，单连接内单调递增 | 回退/重复帧丢弃并计数（防重放） |
| 任意帧 | 序列化后 ≤ 320 KiB | 2001 `FRAME_TOO_LARGE` |

> 单位与格式：ID 在客户端与文档一律用字符串（channel 16 字符；member/sender 16 hex；message 16 B UUID）；
> 时间一律 Unix 毫秒 `int64`；`key_id` 为 uint32，展示为 8 hex。

## 4. 业务类型（`Data.kind`）

| 值 | 名称 | 载荷结构（加密后） | 签名 |
|---:|---|---|---|
| 1 | TEXT | UTF-8 文本 + 可选引用 `refMsgID` | 必须 |
| 2 | FILE_OFFER | `fileID(16)‖nameLen(2)‖name‖size(8)‖blake3(32)‖totalChunks(4)‖dekMode(1)‖wrappedDEK(48)` | 必须 |
| 3 | FILE_CHUNK | `fileID(16)‖index(4)‖total(4)‖chunkCipher`；AAD 必含 `channelID‖senderID` | 可空 |
| 4 | FILE_END | `fileID(16)` 触发整体校验 | 必须 |
| 5 | FILE_CTRL | `fileID(16)‖action(1)‖missingRanges`（accept/reject/cancel/bitmap） | 必须 |
| 6 | RECALL | `targetMsgID(16)` | 必须 |
| 7 | TYPING | 空 | 可空 |
| 8 | READ | `targetMsgID(16)‖ts(8)` | 必须 |
| 9 | ROTATE | `newKeyID(4)‖newKey(32)‖effectiveFrom(8)‖reason(1)` 或 SealedBox 单播 | 必须 |
| 10 | PRESENCE_EXT | 扩展状态（自定义状态文本） | 必须 |
| 11 | CHANNEL_META | `nameLen‖name‖avatarHash`（信道信息变更通知） | 必须 |

`kind` 不在表内视为错误：丢弃并计数，不回报错误码（避免放大）。`target_id` 只允许出现在 ROTATE / FILE_CTRL / READ / RECALL，其余 kind 携带 `target_id` 直接 `TARGET_FORBIDDEN`。

## 5. 连接状态机

```
IDLE
 └─ dial(TLS) ─────────────► CONNECTING
      └─ 打开 Session 流 ───► STREAM_OPEN
           └─ HelloRequest ─► CHALLENGE_SENT
                ├─ Challenge ─► HELLO_SENT
                │    └─ Hello ─┬─ Joined ─► ACTIVE
                │              └─ Error ──► CLOSING
                └─ Error ─────► CLOSING
ACTIVE
 ├─ 心跳超时 ──────────────► DRAINING → CLOSING
 ├─ 写队列超限（服务端）──► DRAINING → CLOSING（slow consumer）
 └─ 用户锁定/退出 ─────────► LEAVE → CLOSING
CLOSING → IDLE（客户端指数退避重连）
```

状态约束：

- `STREAM_OPEN` 只接受 `HelloRequest`；重复 HelloRequest 重发新 Challenge（旧 nonce 作废）。
- Challenge 默认 60 s 有效，过期回 `CHALLENGE_EXPIRED`，客户端需重新 HelloRequest。
- 每流只能绑定一个 `channel_id`，`Hello.channel_id` 必须与 `HelloRequest` 一致，否则 `CHANNEL_INVALID` 并断流。
- `ACTIVE` 下再收到 Hello 回 `ALREADY_JOINED`；收到 Leave 立即关流。
- 同一 `(channel_id, member_id, device_id)` 重复连接时，新连接顶掉旧连接（旧连接收 `SESSION_REPLACED`）；同一 member 最多 2 个 device，超出 `TOO_MANY_DEVICES`。

## 6. 错误码

| code | 名称 | 触发 | 客户端行为 |
|---:|---|---|---|
| 1000 | `CHANNEL_INVALID` | channelID 格式错误 | 不重试，提示邀请无效 |
| 1001 | `VERIFIER_REJECT` | verifier 不匹配 | 不重试，提示密钥与信道不匹配 |
| 1002 | `MEMBER_CONFLICT` | 同 memberID 不同公钥 | 不重试，红色告警 |
| 1003 | `SESSION_REPLACED` | 被新连接顶替 | 不自动重连，提示"已在另一窗口登录" |
| 1004 | `VERSION_UNSUPPORTED` | proto_version 不支持 | 不重试，提示升级 |
| 1005 | `IDENTITY_MISMATCH` | `member_id ≠ BLAKE3(pub)[:8]` 或 Hello 签名无效 | 不重试，记录安全事件 |
| 1006 | `CHANNEL_LOCKED` | 信道处于抢占保护/TTL 冻结期 | 退避重试或联系 Owner 重建 |
| 1007 | `TOO_MANY_DEVICES` | 同一 member 设备数 > 2 | 提示踢掉其他设备 |
| 2001 | `FRAME_TOO_LARGE` | 单帧超限 | 拆分或拒绝发送 |
| 2002 | `RATE_LIMITED` | 令牌桶耗尽 | 退避后重试（按 retry_after_ms） |
| 2003 | `QUEUE_FULL` | 慢消费者 | 断开，客户端重连 |
| 2004 | `CHANNEL_FULL` | 成员数超限 | 提示联系运维 |
| 2005 | `EMPTY_BODY` | oneof 为空 | 丢弃并计数，不断流 |
| 2006 | `TARGET_FORBIDDEN` | 非白名单 kind 带 target_id | 丢弃并告警 |
| 3001 | `NOT_REGISTERED` | 未 Hello 就发 Data | 客户端缺陷，记录并断开 |
| 3002 | `INTERNAL` | 服务端内部错误 | 退避重连 |
| 3003 | `ALREADY_JOINED` | ACTIVE 状态下重复 Hello | 忽略或断流，记录缺陷 |
| 3004 | `CHALLENGE_EXPIRED` | nonce 超过 60s 或已使用 | 重新 HelloRequest |
| 3005 | `CHALLENGE_REQUIRED` | 未 HelloRequest 直接发 Hello | 重新握手 |
| 4001 | `SERVER_SHUTDOWN` | 优雅停机 | 退避重连 |

## 7. 文件传输子协议

```
发送方                                    接收方
  │ FILE_OFFER(fileID, meta, wrappedDEK) ──► │
  │ ◄───────────────────── FILE_CTRL(accept) │  （拒绝则结束）
  │ FILE_CHUNK(index=0..n) ─────────────────► │ 逐块解密→本地重加密→写 blob
  │ FILE_END ───────────────────────────────► │ 校验 BLAKE3
  │ ◄──────────────────── FILE_CTRL(bitmap)  │ 缺失块位图
  │ 仅重发缺失块 ───────────────────────────► │
  │ ◄──────────────────── FILE_CTRL(done)    │
```

规则：

- 块大小固定 256 KiB（明文），密文 256 KiB+16B。
- 接收方最多同时接收 4 个文件，每个文件最多 4 个在途块，超过发 `FILE_CTRL(busy)`，发送方暂停（流控）。
- **同一 `(senderID, fileID)` 只允许一个活动传输**；重复 OFFER 回 `FILE_CTRL(busy)`，防止并发覆盖 blob 与位图。
- OFFER 入队前校验 `totalChunks == ceil(size/chunkSize)`，不符直接 `FILE_CTRL(reject)`；超出单文件上限（2 GiB）同样拒绝。
- 接收方磁盘可用空间不足时回 `FILE_CTRL(disk_full)`，不创建 `.part`。
- 接收方 90 秒无新块则标记 `stalled`，保留位图，下次相同 `(senderID, fileID)` 的 OFFER 直接续传；`stalled` 位图 24 小时过期并释放。
- `FILE_END` 后校验失败：清空位图，要求全量重传（`FILE_CTRL(retry_all)`），最多 2 次。
- 发送方 30 秒未收到任何 `FILE_CTRL` 视为失败，标记"未送达"并发 `FILE_CTRL(cancel)`；接收方收到 cancel 后删除 `.part` 与位图。
- 文件名与 MIME 均在加密载荷内，中继不可见。

## 8. 心跳与超时

| 项 | 默认 | 说明 |
|---|---|---|
| 客户端 Ping 间隔 | 25 s | 空闲时也发，保持 NAT 映射 |
| 服务端判定超时 | 60 s | 无任何帧即断开 |
| 握手超时 | 10 s | 连接后未发合法 Hello |
| 写超时 | 15 s | watchdog 取消 stream context 使 `Send` 返回；无 `SetWriteDeadline` 时用 `context.WithTimeout` 包裹单次 Send |
| 重连退避 | 1s, 2s, 4s… 上限 30s | 抖动 ±50% |
| ACK 超时 | 10 s | 未收到 ACK 认为服务端未接收，重发（最多 3 次） |

## 9. 限流与背压参数

| 项 | 默认值 | 位置 |
|---|---|---|
| 单帧上限 | 320 KiB | 客户端预检 + 服务端强制 |
| 每 peer 发送队列 | 32 帧，字节上限 = `min(4 MiB, 全局剩余/在线 peer 数)` | 服务端 |
| 每连接带宽（入/出） | 5 MiB/s，突发 ≤ 4 MiB | 服务端令牌桶 |
| 每信道出向带宽 | 20 MiB/s | 服务端（防内部放大） |
| 每连接消息速率 | 50 帧/s | 服务端 |
| 每 IP 连接数 | 20 | 服务端 |
| 全局连接数 | 1000（默认，配 1.5 GiB 机器） | 服务端 |
| 每信道成员 | 128 | 服务端 |
| 全局内存预算 | 512 MiB | 服务端原子计数 |

> 32 帧 × 320 KiB = 10 MiB 超过字节上限，实现上**以字节为硬约束**：4 MiB 只能容纳约 12 个满帧，帧数上限仅对小帧生效。

## 10. 注册与准入流程

```
客户端                                         服务端 hub
  │ HelloRequest(channel_id, proto, caps) ───────► │
  │                                               │ 1. 校验版本/格式
  │ ◄──── Challenge(nonce, expires_at) ─────────── │ 2. 生成一次性 nonce（60s）
  │ Hello(member_id, pubs, seed?, proof, sig) ───► │
  │                                               │ 3. member_id == BLAKE3(pub)[:8]（必需）
  │                                               │ 4. 验证 Hello 自签名
  │                                               │ 5. 信道不存在：存 verifier_seed（32B）
  │                                               │    已存在：HMAC(seed, ctx||nonce) == proof
  │                                               │ 6. 查 member 设备数 / 公钥冲突
  │ ◄──── Joined(roster, created, caps) ────────── │
  │                                               │ 7. 广播 Presence(online)
```

验证原文（服务端可全部验证，不需要 channelKey）：

```
hello_input = "cryhub/v1/hello" || seq(4B) || channel_id || member_id || device_id
              || ed25519_pub || x25519_pub || nonce(32B) || ts(8B)
proof = HMAC-SHA256(verifier_seed, "cryhub/v1/join" || channel_id || member_id || nonce)
```

为什么用挑战应答：静态 `verifier_seed` 提交是**可重放的 bearer 凭证**，抓到一个合法 HELLO 就能永久入群。改为一次性 nonce 后，旧 proof 无法重放；服务端仍只持单向派生值 `verifier_seed = BLAKE3(channelKey)`，无法反推出 channelKey。

重启语义（零存储的必然后果）：

- 重启后信道表为空，首个连接者提交 `verifier_seed` 重建。
- 合法成员 seed 相同，不会互相拒绝；`channel_created=true` 只用于日志与客户端提示。
- **抢占**：不知道 channelKey 的攻击者若先提交任意 seed，会写入错误 seed，合法成员被 `VERIFIER_REJECT`。缓解：信道 10 分钟无合法流量则释放（TTL），客户端提供"重建信道"（新 channelID + 新密钥），运维可预注册白名单。文档不声称此风险已消除。

## 11. 去重与顺序

- 服务端不保证跨 peer 顺序；同一 peer 单队列 FIFO。客户端按 `ts` 排序，相同 `ts` 按 `msgID` 字典序。
- **重发不固定 ts**：outbox 保留原始 `display_ts`（取 UUIDv7 前 48 位）与已加密载荷；每次重发重新生成 `ts` 并重签，避免"5 分钟窗口"把离线更久的重发全判死。
- 客户端去重表按 `(sender_id, msg_id)` **永久保留 + LRU 上限 20 万条**，不按时间淘汰；淘汰只影响极端库大小，不重新入库。
- `msg_id` 用 UUIDv7，天然时间有序，便于分页与索引；展示时间用 msgID 内嵌时间，不依赖可变的 `ts`。
- 服务端对每成员维护 `last_seq` 高水位，拒绝 `seq` 回退的帧（防重放）；高水位随连接建立重置，仅防单连接内重放。

## 12. 版本与兼容

- `proto_version = 1`，服务端配置 `supported_proto_versions = [1]`。
- Hello/Joined 携带 `capabilities` 位图（bit0=文件断点续传，bit1=消息填充，bit2=独立锁页）；新能力默认关闭，按双方交集启用，不需要升 proto_version。
- proto3 字段只增不删、不改类型；新增字段必须可选且有默认语义。
- 客户端 capability 通过 `Hello.client_version` + 后续 `Data(kind=CHANNEL_META)` 扩展，不求服务端理解。
- 破坏性变更（改 AAD、改帧布局）必须升 `proto_version` 并同时发布服务端与客户端。

## 13. 抓包可见性示例

| 字段 | 中继可见 | 说明 |
|---|---|---|
| channel_id | ✅ | 路由必需 |
| sender_id / member_id | ✅ | 8B 随机指纹 |
| msg_id | ✅ | 随机 UUIDv7（含时间） |
| kind | ✅ | 消息/文件块可区分 |
| ts | ✅ | 毫秒时间 |
| ciphertext | ✅（不可解） | 长度可推断内容规模 |
| 文件名 / MIME / 文本 | ❌ | 在密文内 |
| 成员公钥 | ✅ | 公开信息，用于 TOFU |
| join_verifier | ✅ | 仅首建信道时出现，单向不可逆 |

## 14. 协议测试要求

| 用例 | 期望 |
|---|---|
| 超长 channel_id / member_id | 拒绝，不断连崩溃 |
| verifier 差 1 字节 | `VERIFIER_REJECT` |
| 未 HelloRequest 直接 Hello | `CHALLENGE_REQUIRED` |
| 同一 nonce 重放 Hello | 第二次 `CHALLENGE_EXPIRED` |
| 伪造 memberID（与公钥不匹配） | `IDENTITY_MISMATCH`，不入信道 |
| 非白名单 kind 带 target_id | `TARGET_FORBIDDEN` |
| 未 Hello 直接 Data | `NOT_REGISTERED`，断开 |
| 320 KiB+1 帧 | `FRAME_TOO_LARGE` |
| 队列灌满 | `QUEUE_FULL`，慢消费者被断开，其他 peer 不受影响 |
| 同一 member 双连接 | 旧连接 `SESSION_REPLACED` |
| 跨信道 Data | 服务端按 channel_id 丢弃，不投递给其他信道 |
| 未知 kind | 客户端丢弃并计数，不崩溃 |
| 帧乱序 / 重放 | 客户端去重，不重复入库 |
