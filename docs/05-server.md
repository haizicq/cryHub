# CryHub 中继服务端设计

> 关联：[协议](03-protocol.md) · [密码学](02-crypto.md) · [架构](01-architecture.md) · [路线图](07-roadmap.md)

## 1. 职责与非目标

**只做三件事**：终止 TLS、按 `channel_id` 分组、把密文帧转发给同组在线连接。

明确不做：

| 非目标 | 原因 |
|---|---|
| 存储任何业务数据 | 零存储是产品承诺；落盘即扩大取证面 |
| 持有 channelKey / 解密 | 中继被控也读不到内容 |
| 账号体系、好友关系 | 信道即边界，不做全局目录 |
| 离线消息、文件暂存 | 内存排队只存在于在线期间 |
| 消息检索、审计内容 | 无密钥，且不应记录 |
| 多实例集群 | 内存态无法共享，横向扩容靠多次部署 |

## 2. 进程与并发模型

```
main
 ├─ 配置加载/校验
 ├─ TLS 监听 (tcp :9443)
 │   └─ grpc.Server（每连接 2 goroutine：读 / 写）
 ├─ hub（全局单例，RWMutex + 原子计数）
 ├─ 定时器（心跳检查、内存回收）
 ├─ /healthz + /metrics（:9090，可绑定内网）
 └─ admin gRPC（:9444，仅 localhost）
```

每连接 goroutine：

1. **reader**：`stream.Recv()` → 帧校验（大小、版本、状态）→ 交给 hub。
2. **writer**：从 `peer.send chan []byte` 取帧 → `stream.Send()`；写失败即关闭。
3. **watchdog**：超时与慢消费者判定（可用 `time.AfterFunc` 代替独立 goroutine）。

hub 不启动 goroutine，所有扇出在 reader 协程中同步完成（非阻塞投递），避免 goroutine 爆炸。

**硬规则：除 writer 外任何 goroutine 不得调用 `Stream.Send`**（gRPC 同一流只允许一个写者）。Joined / Pong / Presence / Error 全部走 `enqueue`，由 writer 统一写出。

## 3. 内存数据结构

```go
type Hub struct {
    mu        sync.RWMutex
    channels  map[string]*Channel         // channelID -> state
    conns     atomic.Int64                // 当前连接数
    memBytes  atomic.Int64                // 估算内存占用（见 §9）
    cfg       Config
}

type Channel struct {
    mu         sync.RWMutex                 // 保护 Members
    ID         string
    Verifier   [32]byte                    // verifier_seed，单向承诺，非密钥
    CreatedAt  time.Time
    LastActive atomic.Int64                // 用于无流量 TTL
    Members    map[string]*Peer            // memberID(hex) -> peer
}

type Peer struct {
    MemberID  string
    ChannelID string
    ED25519   [32]byte
    X25519    [32]byte
    Stream    grpc.BidiStreamingServer[wirepb.ClientFrame, wirepb.ServerFrame]

    send      chan []byte                 // 容量 32
    sendBytes atomic.Int64                // 已入队未发出的字节（CAS 维护）
    closed    chan struct{}
    closeOnce sync.Once
    lastSeen  atomic.Int64                // unix ms
    bucket    *rate.Limiter               // 5 MiB/s
}
```

内存预算：每 peer 固定开销约 4 KiB；**队列字节不是每 peer 固定 4 MiB**，而是 `min(4 MiB, 全局剩余/在线 peer)`——否则 1000 连接 × 4 MiB = 4 GiB，预算形同虚设。`memBytes` 统计范围：队列字节 + goroutine 栈（约 8 KiB×3/连接）+ gRPC 流缓冲（约 64 KiB/连接）+ 反序列化瞬时分配（按 2×帧大小估）。

超预算行为（必须有滞回，不能只“拒新”）：

1. `memBytes ≥ memory_budget`：拒新连接（`RESOURCE_EXHAUSTED`）并计数。
2. `memBytes ≥ 0.9 × budget` 且持续 5 s：按 `sendBytes` 降序驱逐 5% 连接；降到 0.8 倍停手。
3. 每次驱逐与拒新都计入指标，便于容量规划。

## 4. 连接生命周期

```
accept → TLS 握手（10s 超时）
 → 建 Peer（未注册）→ reader 循环
 → 收到 Hello：校验 → 注册 → 回 Joined → 广播 Presence
 → 收 Data：校验 channel/长度/速率 → 扇出（含 target 定向）
 → 收 Ping：回 Pong，刷新 lastSeen
 → 超时/写失败/慢消费者/Leave：
      从 Channel.Members 删除 → 广播 Presence(offline) → 关闭 stream → 释放预算
```

关键校验（全部在 reader 里做，失败即断，不进入 hub）：

| 校验 | 失败返回 |
|---|---|
| `len(frame) > 320 KiB` | `FRAME_TOO_LARGE` |
| `proto_version ∉ supported` | `VERSION_UNSUPPORTED` |
| Hello 字段长度/字符集非法 | `CHANNEL_INVALID` |
| `channel_id` 与连接绑定不一致 | `NOT_REGISTERED`（防跨信道注入） |
| `kind` 未知 | 丢弃并计数 `unknown_kind_total`，不回报错误（避免放大） |
| 速率超限 | `RATE_LIMITED`，不清空队列 |

## 5. 准入与信道语义

### 5.1 准入承诺与挑战应答

- 客户端首次建信道时提交 `verifier_seed = BLAKE3(channelKey, "cryhub/v1/join-verifier")`（32B）。
- 信道已存在时，服务端下发一次性 `nonce`，客户端回 `proof = HMAC-SHA256(verifier_seed, ctx‖channel_id‖member_id‖nonce)`；服务端用存储的 seed 验算，常量时间比较。
- 抓包得到的旧 proof 因 nonce 过期无法重放；服务端仍只有单向值，无法反推 `channelKey`（32B 随机输入）。
- **服务端必须校验** `member_id == BLAKE3(ed25519_pub)[:8]` 并验 Hello 自签名——这两项不需要密钥，但不做就能伪造离线成员身份。

### 5.2 成员冲突

同一 `member_id` 对应不同 `ed25519_pub` 时拒绝（`MEMBER_CONFLICT`），防止公钥替换。
同一 `(member_id, device_id)` 重复连接时顶替旧连接（`SESSION_REPLACED`），支持客户端崩溃后快速重连。

### 5.3 信道上限

`max_members_per_channel` 默认 128，超限 `CHANNEL_FULL`。

### 5.4 信道抢占与重启语义

服务端无持久化，重启后信道表清空。已知风险与应对：

| 风险 | 说明 | 应对 |
|---|---|---|
| 首个连接者定义 verifier_seed | 合法成员 seed 一致，正常情况无感 | `channel_created=true` 时记审计日志 |
| 攻击者先占位 | 需先知道 channelID，且写入错误 seed 才能阻断 | 空信道 10 分钟无流量释放（TTL）；`channel_allowlist_file` 预注册；客户端“重建信道” |
| 重启后成员列表为空 | 在线成员逐个重连恢复 | 客户端重连退避 + 保留本地成员表 |

运维建议：对高价值团队使用 `channel_allowlist_file`，启动时加载 `channelID:verifierB64` 列表（配置文件本身不含密钥，只是哈希）。

## 6. 扇出算法

```go
func (h *Hub) fanout(from *Peer, frame *wirepb.Data) {
    ch := h.channel(from.ChannelID)
    if ch == nil { return }

    // 快照成员，不持锁做序列化/网络
    ch.mu.RLock()
    peers := make([]*Peer, 0, len(ch.Members))
    if len(frame.TargetId) > 0 {
        if p := ch.Members[hex.EncodeToString(frame.TargetId)]; p != nil && p != from {
            peers = append(peers, p)
        }
    } else {
        for id, p := range ch.Members {
            if id != from.MemberID { peers = append(peers, p) }
        }
    }
    ch.mu.RUnlock()

    buf := marshalServerFrame(frame)       // 只序列化一次，多 peer 共享只读切片
    limit := h.peerQueueLimit(len(peers))  // min(4MiB, 全局剩余/在线数)
    for _, p := range peers {
        if !p.enqueue(buf, limit) {
            p.closeSlow()                  // 同步置位，writer 退出时清理；不起 goroutine
        }
    }
}

// CAS：多个 reader 可并发扇出到同一 peer，不能 Load 后再 Add
func (p *Peer) enqueue(b []byte, limit int64) bool {
    n := int64(len(b))
    for {
        cur := p.sendBytes.Load()
        if cur+n > limit { return false }
        if p.sendBytes.CompareAndSwap(cur, cur+n) { break }
    }
    select {
    case p.send <- b:
        return true
    default:
        p.sendBytes.Add(-n)
        return false
    }
}

// 唯一写者：出队后扣减，Send 失败或 closed 则退出
func (p *Peer) writer() {
    for {
        select {
        case b := <-p.send:
            p.sendBytes.Add(-int64(len(b)))
            if err := p.Stream.Send(b); err != nil { p.closeSlow(); return }
        case <-p.closed:
            return
        }
    }
}
```

- 序列化只做一次，多 peer 共享只读切片（Go 的 `[]byte` 不可变约定）。
- 慢消费者断开是**保护性设计**：宁可断开一个客户端，也不能让全局内存被拖垮。
- **扇出循环内禁止 `go`**：慢 peer 每帧起一个 goroutine，1000×50fps 就是 5 万 goroutine。`closeSlow()` 只置 `closed` 并取消 context。
- 不保证跨 peer 顺序；同一 peer 单队列 FIFO（由唯一 writer 保证）。

## 7. 配置

`config.yaml`（支持环境变量覆盖，前缀 `CRYHUB_`）：

```yaml
listen: "0.0.0.0:9443"
metrics_listen: "127.0.0.1:9090"
admin_listen: "127.0.0.1:9444"

limits:
  max_frame_bytes: 327680           # 320 KiB
  max_conns: 1000                   # 配 1.5 GiB 机器；2000 连接需同步上调 queue_budget 与 memory_budget
  max_conns_per_ip: 20
  max_members_per_channel: 128
  peer_queue_frames: 32
  peer_queue_bytes: 4194304         # 4 MiB 上限，实际按全局剩余/在线数缩放
  queue_budget: "256MiB"            # 所有 peer 队列的总额
  bandwidth_per_conn: "5MiB"        # 入向
  bandwidth_burst: "4MiB"           # 不得大于 peer 队列字节
  egress_per_conn: "5MiB"           # 出向
  channel_egress: "20MiB"           # 单信道出向总上限
  msg_rate_per_conn: 50
  handshake_timeout: "10s"
  challenge_ttl: "60s"
  idle_timeout: "60s"
  write_timeout: "15s"
  memory_budget: "512MiB"
  channel_ttl: "10m"                 # 无流量信道释放

```

`grpc:` 段（与上面的 limits 分开，避免被误解为业务参数）：

```yaml
grpc:
  max_concurrent_streams: 1           # 一连接一流，max_conns 才真实
  max_recv_msg_bytes: 393216          # 384 KiB，卡住 320 KiB 帧
  keepalive_time: "60s"
  keepalive_enforcement_min_time: "20s"
  keepalive_timeout: "20s"
```

校验规则（启动时硬校验，不自洽就拒绝启动）：

1. `memory_budget ≥ queue_budget + max_conns × 72KiB + 128MiB`（72KiB = 3 goroutine 栈 + 流缓冲估算；128MiB = 运行时/GC 余量）。
2. `bandwidth_burst ≤ peer_queue_bytes`；`channel_egress ≥ egress_per_conn`。
3. 不满足时除非显式 `allow_oversubscribe: true`（启动日志高亮告警）。

## 8. 可观测性与限流

### 8.1 指标（Prometheus，无内容）

| 指标 | 类型 | 说明 |
|---|---|---|
| `cryhub_connections` | Gauge | 当前连接数 |
| `cryhub_channels` | Gauge | 当前信道数 |
| `cryhub_members{channel_hash}` | Gauge | 可选，信道哈希后聚合 |
| `cryhub_frames_in_total{kind}` | Counter | 入帧计数 |
| `cryhub_frames_out_total` | Counter | 出帧计数 |
| `cryhub_bytes_in_total` | Counter | 入字节 |
| `cryhub_dropped_slow_total` | Counter | 慢消费者断开数 |
| `cryhub_rejects_total{code}` | Counter | 拒绝原因 |
| `cryhub_memory_bytes` | Gauge | 估算内存 |
| `cryhub_handshake_seconds` | Histogram | 握手耗时 |

禁止把 `channel_id`、`member_id` 作为标签（基数爆炸 + 元数据泄露）。

### 8.2 日志

- 结构化 JSON 到 stderr，字段限定：时间、级别、事件、错误码、连接序号（自增，不关联真实身份）。
- 不含 `channel_id` 全文（可记前 4 字符 + 哈希前缀），不含 IP（可配开关）。
- 不写文件；容器/服务管理器负责收集，且建议不持久化。

### 8.3 健康检查

- `GET /healthz`：进程存活 + 监听正常 → `200 {"status":"ok"}`。
- `GET /readyz`：TLS 证书有效期 > 7 天、内存占用 < 90% → 否则 503。

### 8.4 admin（仅本地口）

| 方法 | 作用 |
|---|---|
| `Stats()` | 信道数、连接数、内存、版本 |
| `DropMember(channelID, memberID)` | 踢出指定连接 |
| `BlockIP(ip, duration)` | 临时封禁 |
| `ReloadAllowlist()` | 重载白名单 |

admin 默认只绑 `127.0.0.1` 并**要求** `admin.token`（启动生成、`0600`、仅当前用户可读）；Windows 用命名管道替代 TCP 端口更佳。无 token 的本地口等于同一台机器的任何进程都能踢人。

## 9. 容量与内存预算

| 项 | 单价 | 1000 连接 |
|---|---|---|
| Peer 结构 | ~4 KiB | 4 MiB |
| 发送队列（均值 32 KiB） | 32 KiB | 32 MiB |
| 发送队列（硬上限 `queue_budget`） | — | 256 MiB |
| goroutine 栈（3 条/连接 × 8 KiB） | 24 KiB | 24 MiB |
| gRPC 流缓冲 | ~64 KiB | 64 MiB |
| TLS 会话 | ~16 KiB | 16 MiB |
| 反序列化瞬时分配（2×帧） | — | ~32 MiB |
| 运行时 / GC 余量 | — | 128 MiB |
| **合计上限** | — | **≈ 540–560 MiB** |
| **建议配置** | — | **2 vCPU / 1.5 GiB，max_conns=1000，memory_budget=512 MiB，GOMEMLIMIT=800MiB** |

结论：**内存是硬约束**，且 `memBytes` 必须把这些项算进去，否则“512 MiB 预算”只在记账上成立。生产必须设置 `GOMEMLIMIT` 与 `MemorySwapMax=0`（避免换页把密钥/帧写到磁盘），并压测验证。

带宽估算：单信道 20 人同时传 10 MiB 文件，扇出放大 20 倍 → 出向 200 MiB。中继带宽应按“入向 × 平均成员数”规划；这也是 `channel_egress` 存在的理由（防内部成员放大）。

## 10. 部署

### 10.1 二进制

```bash
go build -trimpath -ldflags "-s -w -X main.version=1.0.0" -o cryhub-relay ./cmd/cryhub-relay
```

### 10.2 systemd（Linux）

```ini
[Unit]
Description=CryHub Relay
After=network-online.target

[Service]
ExecStart=/usr/local/bin/cryhub-relay --config /etc/cryhub/config.yaml
DynamicUser=yes
StateDirectory=          # 明确不分配状态目录
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
NoNewPrivileges=yes
MemoryMax=1G
MemorySwapMax=0
Environment=GOMEMLIMIT=800MiB
Restart=on-failure
RestartSec=3s
LimitCORE=0

[Install]
WantedBy=multi-user.target
```

### 10.3 Docker

```yaml
services:
  relay:
    image: cryhub/relay:1.0.0
    read_only: true
    tmpfs: ["/tmp:size=16m"]
    cap_drop: ["ALL"]
    mem_limit: 1g
    memswap_limit: 1g            # 禁止 swap，避免帧/密钥落盘
    environment:
      GOMEMLIMIT: 800MiB
    pids_limit: 256
    ports: ["9443:9443"]
    volumes: ["./config.yaml:/etc/cryhub/config.yaml:ro","./tls:/etc/cryhub/tls:ro"]
```

镜像基于 `gcr.io/distroless/static`，无 shell、无包管理器。

### 10.4 Windows 服务

用 `sc create` 或 `winsw` 注册；服务账户对安装目录只读；关闭 Windows 错误报告本地转储（运维手册说明）。

### 10.5 TLS

| 方式 | 适用 | 说明 |
|---|---|---|
| 公网 CA（Let's Encrypt） | 有域名的公网部署 | 推荐 ACME 自动续期；证书过期前 `/readyz` 报警 |
| 自签 + 指纹固定 | 内网/小团队 | 邀请包内附带证书指纹，客户端首次连接比对 |
| 企业 mTLS | 内网高安全 | 额外客户端证书，增加分发成本 |

证书私钥不得与中继二进制同目录；建议只读挂载。

## 11. 运维手册（要点）

| 场景 | 动作 |
|---|---|
| 升级版本 | 无灰度能力（内存态）；选低峰重启，客户端自动重连，信道由首个连接重建，预期 1–3 分钟抖动 |
| 证书续期 | 替换文件后 `SIGHUP` 重载，不重启进程 |
| 疑似被扫描 | 查 `cryhub_rejects_total{code="VERIFIER_REJECT"}`，封 IP，评估是否重建信道 |
| 内存告警 | 降 `max_conns`、缩短 `idle_timeout`、检查是否有超大信道 |
| DDoS | 前置 CDN/L4 清洗；开启 per-IP 连接上限；必要时换端口并重发邀请 |
| 执法/审计要求 | 明确回答：服务端无数据可交，只有在线连接与元数据 |

## 12. 服务端测试

| 层级 | 用例 |
|---|---|
| 单元 | verifier 比较、帧校验、队列预算、配置校验 |
| 集成（bufconn） | 注册→广播 Presence→双端收发→断开；跨信道隔离；慢消费者断开；重复连接顶替 |
| 混沌 | 随机 kill 连接、随机丢帧、时钟跳变；客户端重连后状态一致 |
| 压测 | 1000 连接、每连接 50 msg/s、1 KiB；观察 RSS 与 P99，确认不超 `memory_budget`；另测 1 慢消费者下同信道其他成员 P99 < 50 ms |
| 安全 | 超大帧、非法字段、未注册帧、伪造 memberID、verifier 爆破尝试（限流生效） |
