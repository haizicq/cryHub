package hub

import (
	"bytes"
	"encoding/hex"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"cryhub/shared/crypto"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// 哨兵错误：relay 负责把它们映射成 wire 错误码（见 web/internal/relay/codes.go）。
// hub 自身不产生任何 proto 帧。
var (
	ErrChannelInvalid  = errors.New("hub: channel id invalid")
	ErrVerifierReject  = errors.New("hub: verifier rejected")
	ErrMemberConflict  = errors.New("hub: member public key conflict")
	ErrTooManyDevices  = errors.New("hub: too many devices")
	ErrChannelFull     = errors.New("hub: channel full")
	ErrQueueFull       = errors.New("hub: peer queue full")
	ErrNotRegistered   = errors.New("hub: peer not registered")
	ErrPeerClosed      = errors.New("hub: peer closed")
	ErrRateLimited     = errors.New("hub: rate limited")
	ErrNilFrame        = errors.New("hub: nil frame")
	ErrInvalidArgument = errors.New("hub: invalid argument")
)

// Limits 是本轮的服务端配额（docs/03 §9、docs/05 §3、docs/07 §8）。
type Limits struct {
	MaxMembersPerChannel int           `json:"max_members_per_channel"`
	MaxDevicesPerMember  int           `json:"max_devices_per_member"`
	QueueFrames          int           `json:"queue_frames"`
	QueueBytesPerPeer    int64         `json:"queue_bytes_per_peer"`
	QueueBudget          int64         `json:"queue_budget"`
	MaxConnections       int           `json:"max_connections"`
	MaxConnsPerIP        int           `json:"max_conns_per_ip"`
	MemoryBudget         int64         `json:"memory_budget"`
	FrameRate            float64       `json:"frame_rate"`
	FrameBurst           int           `json:"frame_burst"`
	ByteRate             int64         `json:"byte_rate"`
	ByteBurst            int64         `json:"byte_burst"`
	EgressRate           int64         `json:"egress_rate"`
	EgressBurst          int64         `json:"egress_burst"`
	ChannelByteRate      int64         `json:"channel_byte_rate"`
	ChannelByteBurst     int64         `json:"channel_byte_burst"`
	MemberIdleTimeout    time.Duration `json:"member_idle_timeout"`
	ChannelTTL           time.Duration `json:"channel_ttl"`
	// HandshakeTimeout 是 STREAM_OPEN→CHALLENGE_SENT→ACTIVE 的总时限（docs/07 §8：10s）。
	HandshakeTimeout time.Duration `json:"handshake_timeout"`
	// ChallengeTTL 是挑战 nonce 的一次性有效期（docs/07 §8：60s）。
	ChallengeTTL time.Duration `json:"challenge_ttl"`
}

// DefaultLimits 返回 docs/03 §9、docs/07 §8 的权威默认值。
func DefaultLimits() Limits {
	return Limits{
		MaxMembersPerChannel: wire.MaxMembersPerChannel, // 128
		MaxDevicesPerMember:  wire.MaxDevicesPerMember,  // 2
		QueueFrames:          wire.PeerQueueDepth,       // 32
		QueueBytesPerPeer:    4 << 20,                   // 4 MiB
		QueueBudget:          256 << 20,                 // 所有 peer 队列总额（docs/07 §8）
		MaxConnections:       1000,                      //
		MaxConnsPerIP:        20,                        // 每 IP 连接数（§9）
		MemoryBudget:         512 << 20,                 // 512 MiB（docs/05 §3）
		FrameRate:            50,                        // 帧/s
		FrameBurst:           100,                       //
		ByteRate:             5 << 20,                   // 5 MiB/s（单连接入向）
		ByteBurst:            4 << 20,                   // 4 MiB
		EgressRate:           5 << 20,                   // 5 MiB/s（单连接出向）
		EgressBurst:          4 << 20,                   // 4 MiB（不得大于 peer 队列字节）
		ChannelByteRate:      20 << 20,                  // 20 MiB/s（每信道出向聚合）
		ChannelByteBurst:     20 << 20,                  // 1 秒突发
		MemberIdleTimeout:    60 * time.Second,          //
		ChannelTTL:           10 * time.Minute,          //
		HandshakeTimeout:     10 * time.Second,          //
		ChallengeTTL:         60 * time.Second,          //
	}
}

// Peer 是一个已注册的连接（一条 gRPC 流）。
//
// 并发契约（docs/05:41）：
//   - 只有 relay 的 writer goroutine 读 Frames() 并调用 stream.Send；
//   - 其他任何路径只调用 Enqueue（非阻塞）。
//
// Close 只关闭 Closed()，**绝不关闭 send chan**，否则并发 Enqueue 会 panic。
type Peer struct {
	MemberID     string
	DeviceID     string
	ChannelID    string
	TerminalType string
	// Nickname 是终端 Hello 上报的展示昵称（随 Roster 分发给其他成员）。
	Nickname     string
	ED25519      [32]byte
	X25519       [32]byte
	JoinedAt     time.Time

	limits    Limits
	send      chan *wirepb.ServerFrame
	closed    chan struct{}
	closeOnce sync.Once
	closeCode atomic.Uint32
	lastSeen  atomic.Int64 // UnixNano
	sendBytes atomic.Int64
	queued    atomic.Int64 // 已入队未发送的帧数（仅用于队列深度指标）
	lastSeq   atomic.Uint32
	hasSeq    atomic.Bool
	bucket    *buckets
	egress    *tokenBucket  // 单连接出向令牌桶（docs/07 §8：5 MiB/s，突发 4 MiB）
	stamps    chan int64    // 与 send 对齐的入队时间（UnixNano），用于队列等待延迟
	mem       *atomic.Int64 // 绑定的全局队列字节计数（可为 nil）
	peerCount *atomic.Int32 // 绑定的在线 peer 数（用于 min(4MiB, 全局剩余/在线数)）
	metrics   *Metrics      // 绑定的进程指标（可为 nil）
}

// NewPeer 创建一个尚未注册到任何 channel 的 peer。
func NewPeer(channelID, memberID, deviceID string, edPub, xPub []byte, l Limits) *Peer {
	if l.QueueFrames <= 0 {
		l.QueueFrames = wire.PeerQueueDepth
	}
	if l.QueueBytesPerPeer <= 0 {
		l.QueueBytesPerPeer = 4 << 20
	}
	p := &Peer{
		MemberID:  normalizeID(memberID),
		DeviceID:  normalizeID(deviceID),
		ChannelID: normalizeChannel(channelID),
		JoinedAt:  time.Now(),
		limits:    l,
		send:      make(chan *wirepb.ServerFrame, l.QueueFrames),
		closed:    make(chan struct{}),
		bucket:    newBuckets(l, time.Now),
		egress:    newTokenBucket(l.EgressRate, l.EgressBurst, time.Now()),
		stamps:    make(chan int64, l.QueueFrames),
	}
	copy(p.ED25519[:], edPub)
	copy(p.X25519[:], xPub)
	p.Touch()
	return p
}

// Enqueue 非阻塞入队。队列满返回 ErrQueueFull，peer 已关闭返回 ErrPeerClosed。
func (p *Peer) Enqueue(f *wirepb.ServerFrame) error {
	if f == nil {
		return ErrNilFrame
	}
	select {
	case <-p.closed:
		return ErrPeerClosed
	default:
	}

	size := int64(proto.Size(f))
	if !p.reserveBytes(size) {
		return ErrQueueFull
	}

	select {
	case p.send <- f:
		p.queued.Add(1)
		p.metrics.addQueue(1, size)
		p.stampQueued()
		return nil
	case <-p.closed:
		p.releaseBytes(size)
		return ErrPeerClosed
	default:
		p.releaseBytes(size)
		return ErrQueueFull
	}
}

// Frames 返回只读发送队列。**只允许一个 goroutine 读取**（relay writer）。
func (p *Peer) Frames() <-chan *wirepb.ServerFrame { return p.send }

// Closed 在 Peer 被关闭后关闭。
func (p *Peer) Closed() <-chan struct{} { return p.closed }

// Close 幂等关闭，只关 Closed()。
func (p *Peer) Close() { p.CloseWith(0) }

// CloseWith 记录一个错误码后再关闭，relay 的 writer 会在退出前尽力把它发给客户端
// （SESSION_REPLACED / QUEUE_FULL）。code=0 表示静默关闭。
func (p *Peer) CloseWith(code uint32) {
	p.closeOnce.Do(func() {
		if code != 0 {
			p.closeCode.Store(code)
		}
		close(p.closed)
		p.drainAccounting()
	})
}

// CloseCode 返回关闭原因码（0 表示静默关闭）。
func (p *Peer) CloseCode() uint32 { return p.closeCode.Load() }

// IsClosed 报告 Peer 是否已关闭。
func (p *Peer) IsClosed() bool {
	select {
	case <-p.closed:
		return true
	default:
		return false
	}
}

// Release 由 writer 在 Send 之后调用，归还队列字节额度，并记录队列等待延迟。
func (p *Peer) Release(f *wirepb.ServerFrame) {
	if f == nil {
		return
	}
	size := int64(proto.Size(f))
	p.releaseBytes(size)
	if p.releaseQueued() {
		p.metrics.addQueue(-1, -size)
	}
	p.observeQueuedWait()
}

// stampQueued 记录一帧的入队时间。stamps 与 send 同容量且同生产者/消费者顺序，
// 正常路径必能写入；极端并发下丢弃一条样本，不影响计数正确性。
func (p *Peer) stampQueued() {
	if p.metrics == nil || p.stamps == nil {
		return
	}
	select {
	case p.stamps <- time.Now().UnixNano():
	default:
	}
}

// observeQueuedWait 弹出与当前帧对应的入队时间并记录等待延迟。
func (p *Peer) observeQueuedWait() {
	if p.metrics == nil || p.stamps == nil {
		return
	}
	select {
	case at := <-p.stamps:
		p.metrics.ObserveSendWait(time.Since(time.Unix(0, at)))
	default:
	}
}

// Touch 刷新活跃时间。
func (p *Peer) Touch() { p.lastSeen.Store(time.Now().UnixNano()) }

// IdleFor 返回距最后一次活跃的时长。
func (p *Peer) IdleFor() time.Duration {
	last := p.lastSeen.Load()
	if last == 0 {
		return 0
	}
	return time.Since(time.Unix(0, last))
}

// Allow 消耗一个帧令牌（50 帧/s，突发 100）。
func (p *Peer) Allow() bool { return p.bucket.allowFrame(time.Now()) }

// AllowBytes 消耗 size 个字节令牌（5 MiB/s，突发 4 MiB）。
func (p *Peer) AllowBytes(size int64) bool { return p.bucket.allowBytes(size, time.Now()) }

// AllowEgress 消耗出向字节令牌（docs/07 §8：出向 5 MiB/s、突发 ≤ 4 MiB）。
// 令牌不足时调用方只丢这一份副本，不断流。
func (p *Peer) AllowEgress(size int64) bool { return p.egress.allow(size, time.Now()) }

// AcceptSeq 维护每连接 seq 高水位（docs/03:304，防单连接内重放）。
// seq 回退返回 false，调用方应丢弃该帧且不回报错误。
func (p *Peer) AcceptSeq(seq uint32) bool {
	if seq == 0 {
		return true // seq 未使用：不做回退判定
	}
	for {
		cur := p.lastSeq.Load()
		if p.hasSeq.Load() && seq <= cur {
			return false
		}
		if p.lastSeq.CompareAndSwap(cur, seq) {
			p.hasSeq.Store(true)
			return true
		}
	}
}

// queuedBytes 返回当前已入队未发送的字节数。
func (p *Peer) queuedBytes() int64 { return p.sendBytes.Load() }

// reserveBytes 抢占队列字节额度：先按 min(peer 上限, 全局剩余/在线数) 做逐 peer CAS，
// 再在全局 queue_budget 上做一次 CAS。任一步失败均回滚，保证预算（docs/07 §8）不被击穿。
func (p *Peer) reserveBytes(n int64) bool {
	if n <= 0 {
		return true
	}
	limit := p.limits.QueueBytesPerPeer
	if dyn := p.queueBudgetLimit(); dyn > 0 {
		if limit <= 0 || dyn < limit {
			limit = dyn
		}
	}
	if limit <= 0 {
		if p.limits.QueueBudget <= 0 && p.limits.QueueBytesPerPeer <= 0 {
			return true // 完全未配置队列字节上限
		}
		return false // 全局预算已耗尽
	}
	for {
		cur := p.sendBytes.Load()
		if cur+n > limit {
			return false
		}
		if p.sendBytes.CompareAndSwap(cur, cur+n) {
			if !p.reserveGlobal(n) {
				p.sendBytes.Add(-n)
				return false
			}
			return true
		}
	}
}

// queueBudgetLimit 返回 docs/07 §8 的动态单 peer 上限：min(4 MiB, queue_budget/在线数)。
// 总额由 reserveGlobal 的 CAS 保证；此处只用总额均分做公平性上限，
// 避免“剩余额度随本 peer 占用而缩小”导致的自我双重计数。
// 未配置全局预算时返回 0（表示不参与计算）。
func (p *Peer) queueBudgetLimit() int64 {
	if p.mem == nil || p.limits.QueueBudget <= 0 {
		return 0
	}
	online := int64(1)
	if p.peerCount != nil {
		if n := int64(p.peerCount.Load()); n > 0 {
			online = n
		}
	}
	return p.limits.QueueBudget / online
}

// reserveGlobal 在全局队列预算上占用 n 字节（CAS 循环）。
func (p *Peer) reserveGlobal(n int64) bool {
	if p.mem == nil {
		return true
	}
	if p.limits.QueueBudget <= 0 {
		p.mem.Add(n)
		return true
	}
	for {
		used := p.mem.Load()
		if used+n > p.limits.QueueBudget {
			return false
		}
		if p.mem.CompareAndSwap(used, used+n) {
			return true
		}
	}
}

func (p *Peer) releaseBytes(n int64) {
	if n <= 0 {
		return
	}
	for {
		cur := p.sendBytes.Load()
		if cur <= 0 {
			return
		}
		next := cur - n
		if next < 0 {
			next = 0
		}
		if p.sendBytes.CompareAndSwap(cur, next) {
			if p.mem != nil {
				p.mem.Add(next - cur) // 负增量
			}
			return
		}
	}
}

// releaseQueued 原子递减已入队帧数，下限 0（重复 Release 不得为负）。
func (p *Peer) releaseQueued() bool {
	for {
		cur := p.queued.Load()
		if cur <= 0 {
			return false
		}
		if p.queued.CompareAndSwap(cur, cur-1) {
			return true
		}
	}
}

// drainAccounting 把本 peer 已占用的队列字节/帧额度一次性归还（关闭时调用），
// 与 releaseBytes 共用 CAS + 下限 0，避免全局 memBytes 变成负数。
func (p *Peer) drainAccounting() {
	var frames int64
	for {
		cur := p.queued.Load()
		if cur == 0 {
			break
		}
		if p.queued.CompareAndSwap(cur, 0) {
			frames = cur
			break
		}
	}
	for {
		cur := p.sendBytes.Load()
		if cur == 0 {
			return
		}
		if p.sendBytes.CompareAndSwap(cur, 0) {
			if p.mem != nil {
				p.mem.Add(-cur)
			}
			if frames > 0 {
				p.metrics.addQueue(-frames, -cur)
			}
			return
		}
	}
}

// JoinRequest 是 relay 通过完 §4.2 逐行校验后交给 hub 的准入请求。
// 字段均已归一化：ChannelID 为大写 Crockford，MemberID/DeviceID 为小写 hex。
type JoinRequest struct {
	ChannelID    string
	MemberID     string
	DeviceID     string
	TerminalType string
	Nickname     string
	Ed25519Pub   []byte
	X25519Pub    []byte
	VerifierSeed []byte
	Nonce        []byte
	// Proof 是 HMAC-SHA256(verifier_seed, ctx||channel_id||member_id||nonce)。
	// 信道已存在时必填；信道新建时应为空（§4.2）。
	Proof []byte
}

// JoinResult 描述一次成功准入。
// Peer 是本次连接对应的 peer（契约 §3.1 漏列，relay 需要它读写 Frames()/Closed()）。
type JoinResult struct {
	Created  bool
	Peer     *Peer
	Roster   []*wirepb.RosterMember
	Replaced *Peer
}

type channel struct {
	id         string
	verifier   [32]byte
	createdAt  time.Time
	lastActive time.Time
	peers      map[string]map[string]*Peer // memberID -> deviceID -> peer
	// out 是本信道所有扇出共享的出向字节令牌桶（docs/03 §9：20 MiB/s）。
	out *tokenBucket
	// hash 是 8 hex 的 channel_hash（指标标签，不泄露 channel_id）。
	hash string
}

func (c *channel) size() int {
	n := 0
	for _, devices := range c.peers {
		n += len(devices)
	}
	return n
}

// Hub 是内存态的 channel/peer 注册表。所有扇出都在调用方 goroutine 内同步完成，hub 不启 goroutine。
type Hub struct {
	mu        sync.RWMutex
	limits    Limits
	log       *slog.Logger
	now       func() time.Time
	channels  map[string]*channel
	peers     int
	conns     int
	memBytes  atomic.Int64
	peerCount atomic.Int32 // 当前在线 peer 数，用于 min(4MiB, 全局剩余/在线数)
	metrics   *Metrics
}

// New 创建 Hub。log 为 nil 时使用丢弃日志，便于测试。
func New(l Limits, log *slog.Logger) *Hub {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Hub{
		limits:   l,
		log:      log,
		now:      time.Now,
		channels: make(map[string]*channel),
		metrics:  NewMetrics(),
	}
}

// SetClock 仅供测试注入时钟。
func (h *Hub) SetClock(now func() time.Time) {
	if now == nil {
		return
	}
	h.mu.Lock()
	h.now = now
	h.mu.Unlock()
}

// Limits 返回 hub 使用的配额副本。
func (h *Hub) Limits() Limits { return h.limits }

// OpenConn 尝试占用一个连接额度（全局连接数 + 内存预算）。
// 超限返回 false，调用方应直接返回 codes.ResourceExhausted 且不发任何帧（§4.2）。
func (h *Hub) OpenConn() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.limits.MaxConnections > 0 && h.conns >= h.limits.MaxConnections {
		return false
	}
	if h.limits.MemoryBudget > 0 && h.memBytes.Load() >= h.limits.MemoryBudget {
		return false
	}
	h.conns++
	return true
}

// CloseConn 释放一个连接额度，幂等（不会为负）。
func (h *Hub) CloseConn() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns > 0 {
		h.conns--
	}
}

// Counts 返回 (当前连接数, 当前在线 peer 数)。
func (h *Hub) Counts() (conns, peers int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.conns, h.peers
}

// Join 执行准入。校验顺序与 §4.2 一致：verifier（1001）→ 公钥冲突（1002）→ 设备数（1007）→ 信道满（2004）→ 替换。
func (h *Hub) Join(req JoinRequest) (*JoinResult, error) {
	channelID := normalizeChannel(req.ChannelID)
	if !wire.ValidChannelID(channelID) {
		return nil, ErrChannelInvalid
	}
	memberID := normalizeID(req.MemberID)
	deviceID := normalizeID(req.DeviceID)
	memberBytes, err := hex.DecodeString(memberID)
	if err != nil || len(memberBytes) != 8 {
		return nil, ErrInvalidArgument
	}
	if len(req.Ed25519Pub) != 32 || len(req.X25519Pub) != 32 {
		return nil, ErrInvalidArgument
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now()
	created := false
	ch := h.channels[channelID]
	if ch == nil {
		if len(req.VerifierSeed) != 32 {
			return nil, ErrVerifierReject
		}
		chash := channelHash(channelID)
		ch = &channel{
			id:         channelID,
			createdAt:  now,
			lastActive: now,
			peers:      make(map[string]map[string]*Peer),
			out:        newTokenBucket(h.limits.ChannelByteRate, h.limits.ChannelByteBurst, now),
			hash:       chash,
		}
		copy(ch.verifier[:], req.VerifierSeed)
		h.channels[channelID] = ch
		h.metrics.channelCounters(chash) // 先建立序列，便零值也可观测
		created = true
	} else {
		if len(req.VerifierSeed) != 0 {
			return nil, ErrVerifierReject
		}
		if !crypto.VerifyJoinProof(ch.verifier[:], channelID, memberBytes, req.Nonce, req.Proof) {
			return nil, ErrVerifierReject
		}
	}

	devices := ch.peers[memberID]
	for _, existing := range devices {
		if !bytes.Equal(existing.ED25519[:], req.Ed25519Pub) {
			return nil, ErrMemberConflict
		}
	}

	var replaced *Peer
	if old, ok := devices[deviceID]; ok && old != nil {
		replaced = old
	} else {
		if h.limits.MaxDevicesPerMember > 0 && len(devices) >= h.limits.MaxDevicesPerMember {
			return nil, ErrTooManyDevices
		}
		if devices == nil && h.limits.MaxMembersPerChannel > 0 && len(ch.peers) >= h.limits.MaxMembersPerChannel {
			return nil, ErrChannelFull
		}
	}

	p := NewPeer(channelID, memberID, deviceID, req.Ed25519Pub, req.X25519Pub, h.limits)
	p.TerminalType = wire.NormalizeTerminalType(req.TerminalType)
	p.Nickname = normalizeNickname(req.Nickname)
	p.mem = &h.memBytes
	p.peerCount = &h.peerCount
	p.metrics = h.metrics
	p.JoinedAt = now

	if devices == nil {
		devices = make(map[string]*Peer, 1)
		ch.peers[memberID] = devices
	}
	if replaced != nil {
		h.peers--
		replaced.CloseWith(wire.CodeSessionReplaced)
	}
	devices[deviceID] = p
	h.peers++
	h.peerCount.Store(int32(h.peers))
	ch.lastActive = now
	h.metrics.SetChannelMembers(ch.hash, ch.size())

	h.log.Info("peer joined",
		"channel", channelID, "member", memberID, "device", deviceID,
		"created", created, "replaced", replaced != nil)

	return &JoinResult{Created: created, Peer: p, Roster: ch.roster(), Replaced: replaced}, nil
}

// Leave 注销 peer：幂等，重复调用不会重复减计数。
func (h *Hub) Leave(p *Peer) {
	if p == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removeLocked(p)
}

func (h *Hub) removeLocked(p *Peer) {
	ch := h.channels[p.ChannelID]
	if ch != nil {
		if devices, ok := ch.peers[p.MemberID]; ok {
			if cur, ok := devices[p.DeviceID]; ok && cur == p {
				delete(devices, p.DeviceID)
				h.peers--
			}
			if len(devices) == 0 {
				delete(ch.peers, p.MemberID)
			}
		}
		ch.lastActive = h.now()
		h.peerCount.Store(int32(h.peers))
		h.metrics.SetChannelMembers(ch.hash, ch.size())
	}
	p.Close()
}

// Fanout 把一条 Data 扇出给信道内其他 peer。
// 每份副本（= 扇出到同信道某个 peer）都要消耗该信道共享的出向带宽令牌桶
// （docs/03 §9：每信道出向 20 MiB/s，防内部放大）；令牌不足时丢弃该副本，
// 不断流，Ack 回 RATE_LIMITED（既有的 2002 语义）。
// 返回入队成功数与 Ack 状态（wire.Ack*）。入队成功 ≠ 已送达（§4.2）。
func (h *Hub) Fanout(p *Peer, d *wirepb.Data) (delivered int, status uint32) {
	delivered, _, status = h.FanoutWithRecipients(p, d)
	return delivered, status
}

// FanoutWithRecipients 与 Fanout 相同，并额外返回实际入队成功的接收成员 ID（hex，去重且排除发送者自身，升序）。
// relay 把这些成员 ID 写入 Ack.detail，供发送端展示“哪些成员已接收”（仅在线成员）。
func (h *Hub) FanoutWithRecipients(p *Peer, d *wirepb.Data) (delivered int, recipients []string, status uint32) {
	if p == nil || d == nil {
		return 0, nil, wire.AckRejected
	}
	if normalizeChannel(d.GetChannelId()) != p.ChannelID {
		return 0, nil, wire.AckRejected
	}
	if len(d.GetCiphertext()) == 0 || len(d.GetCiphertext()) > wire.MaxFrameBytes {
		return 0, nil, wire.AckRejected
	}
	// 防御性校验：未知 kind 或 target_id 违反白名单/单聊必填/非己约束一律拒绝，
	// 避免 DIRECT_TEXT 缺 target 被当作广播扇出。
	if d.GetKind() < wire.KindText || d.GetKind() > wire.KindMax {
		return 0, nil, wire.AckRejected
	}
	if err := wire.ValidateTarget(d.GetKind(), d.GetSenderId(), d.GetTargetId()); err != nil {
		return 0, nil, wire.AckRejected
	}

	h.mu.RLock()
	ch := h.channels[p.ChannelID]
	if ch == nil {
		h.mu.RUnlock()
		return 0, nil, wire.AckRejected
	}
	bucket := ch.out
	chash := ch.hash
	targets := make([]*Peer, 0, 8)
	if tid := d.GetTargetId(); len(tid) > 0 {
		devices := ch.peers[normalizeID(hex.EncodeToString(tid))]
		if len(devices) == 0 {
			h.mu.RUnlock()
			return 0, nil, wire.AckNoPeer
		}
		for _, tp := range devices {
			if tp != p {
				targets = append(targets, tp)
			}
		}
		if len(targets) == 0 {
			// 只命中自己：没有对端需要投递。
			h.mu.RUnlock()
			return 0, nil, wire.AckNoPeer
		}
	} else {
		for _, devices := range ch.peers {
			for _, tp := range devices {
				if tp != p {
					targets = append(targets, tp)
				}
			}
		}
	}
	h.mu.RUnlock()

	frame := &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Data{Data: d}}
	size := int64(proto.Size(frame))
	now := h.now()
	var slow []*Peer
	throttled := 0
	recipientSet := make(map[string]struct{}, len(targets))
	for _, tp := range targets {
		if !bucket.allow(size, now) {
			// 信道出向带宽耗尽：只丢这份副本，连接保持可用。
			throttled++
			h.metrics.addChannelDrop(chash)
			h.metrics.IncDrop(DropChannelBandwidth)
			continue
		}
		if !tp.AllowEgress(size) {
			// 单连接出向带宽（docs/07 §8：5 MiB/s）耗尽：同样只丢副本。
			throttled++
			h.metrics.IncDrop(DropEgressLimited)
			continue
		}
		err := tp.Enqueue(frame)
		switch {
		case err == nil:
			delivered++
			h.metrics.addChannelOut(chash, size)
			if tp.MemberID != p.MemberID {
				recipientSet[tp.MemberID] = struct{}{}
			}
		case errors.Is(err, ErrQueueFull):
			slow = append(slow, tp)
		case errors.Is(err, ErrPeerClosed):
			// peer 正在退出，忽略。
		}
	}

	// 慢消费者：只断该 peer（§4.2）与文档 §9。
	for _, tp := range slow {
		h.metrics.IncDrop(DropQueueFull)
		h.log.Warn("peer queue full, disconnecting slow consumer",
			"channel", tp.ChannelID, "member", tp.MemberID, "device", tp.DeviceID)
		tp.CloseWith(wire.CodeQueueFull)
	}

	if len(recipientSet) > 0 {
		recipients = make([]string, 0, len(recipientSet))
		for id := range recipientSet {
			recipients = append(recipients, id)
		}
		sort.Strings(recipients)
	}
	if throttled > 0 {
		return delivered, recipients, wire.AckRateLimited
	}
	return delivered, recipients, wire.AckAccepted
}

// BroadcastPresence 向信道内除 except 之外的 peer 广播 Presence（由 relay 提供 member_id 字节）。
func (h *Hub) BroadcastPresence(channelID string, memberID []byte, status uint32, except *Peer) int {
	frame := &wirepb.ServerFrame{Body: &wirepb.ServerFrame_Presence{Presence: &wirepb.Presence{
		MemberId: memberID,
		Status:   status,
		Ts:       h.now().UnixMilli(),
	}}}
	return h.broadcast(channelID, frame, except)
}

// BroadcastAll 把同一帧入队给全部在线 peer（用于优雅停机广播 SERVER_SHUTDOWN）。
func (h *Hub) BroadcastAll(frame *wirepb.ServerFrame) int {
	if frame == nil {
		return 0
	}
	h.mu.RLock()
	targets := make([]*Peer, 0, h.peers)
	for _, ch := range h.channels {
		for _, devices := range ch.peers {
			for _, p := range devices {
				targets = append(targets, p)
			}
		}
	}
	h.mu.RUnlock()

	n := 0
	for _, p := range targets {
		if err := p.Enqueue(frame); err == nil {
			n++
		}
	}
	return n
}

func (h *Hub) broadcast(channelID string, frame *wirepb.ServerFrame, except *Peer) int {
	channelID = normalizeChannel(channelID)
	h.mu.RLock()
	ch := h.channels[channelID]
	targets := make([]*Peer, 0, 8)
	if ch != nil {
		for _, devices := range ch.peers {
			for _, tp := range devices {
				if tp != except {
					targets = append(targets, tp)
				}
			}
		}
	}
	h.mu.RUnlock()

	n := 0
	for _, tp := range targets {
		if err := tp.Enqueue(frame); err == nil {
			n++
		}
	}
	return n
}

// Roster 返回信道内当前在线成员（v1 无持久化，只含在线 peer）。
func (h *Hub) Roster(channelID string) []*wirepb.RosterMember {
	channelID = normalizeChannel(channelID)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if ch := h.channels[channelID]; ch != nil {
		return ch.roster()
	}
	return nil
}

func (c *channel) roster() []*wirepb.RosterMember {
	out := make([]*wirepb.RosterMember, 0, c.size())
	for _, devices := range c.peers {
		for _, p := range devices {
			out = append(out, &wirepb.RosterMember{
				MemberId:     mustHex(p.MemberID),
				Ed25519Pub:   append([]byte(nil), p.ED25519[:]...),
				X25519Pub:    append([]byte(nil), p.X25519[:]...),
				Status:       wire.PresenceOnline,
				JoinedAt:     p.JoinedAt.UnixMilli(),
				TerminalType: p.TerminalType,
				DisplayName:  p.Nickname,
			})
		}
	}
	return out
}

// Maintenance 做两件事（§3.1）：僵死 peer 驱逐、空信道 TTL 释放。
// 被驱逐的 peer 只被关闭，Presence(offline) 广播由 relay 的退出路径统一发。
func (h *Hub) Maintenance(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, ch := range h.channels {
		for _, devices := range ch.peers {
			for _, p := range devices {
				if h.limits.MemberIdleTimeout <= 0 {
					continue
				}
				last := time.Unix(0, p.lastSeen.Load())
				if now.Sub(last) > h.limits.MemberIdleTimeout {
					p.Close()
				}
			}
		}
		if ch.size() == 0 && h.limits.ChannelTTL > 0 && now.Sub(ch.lastActive) > h.limits.ChannelTTL {
			delete(h.channels, id)
			h.metrics.dropChannel(ch.hash)
		}
	}
}

func normalizeChannel(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// normalizeNickname 清洗 Hello 上报的昵称：去首尾空白与控制字符，最长 32 个字符。
func normalizeNickname(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 32 {
		s = string(r[:32])
	}
	return strings.TrimSpace(s)
}

func normalizeID(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}
