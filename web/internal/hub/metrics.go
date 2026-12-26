package hub

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// 本文件实现 docs/05 §8.1 的指标集合：只用 atomic/mutex 手写，
// 不引入 Prometheus 客户端库，也不记录任何消息内容、密钥或文件名。
//
// 标签取值全部来自固定枚举，或 8 hex 的 channel_hash（截断 SHA-256），
// 绝不把 channel_id / member_id 作为标签（docs/05:271）。

// DropReason 是 cryhub_dropped_total{reason} 的固定取值。
type DropReason int

const (
	// DropInvalid 表示字段校验失败后被丢弃的帧（长度/密文为空等）。
	DropInvalid DropReason = iota
	// DropRateLimited 表示命中每连接帧率/字节令牌桶而被丢弃。
	DropRateLimited
	// DropQueueFull 表示目标 peer 发送队列满（慢消费者）。
	DropQueueFull
	// DropSeqReplay 表示 seq 回退/重放被丢弃。
	DropSeqReplay
	// DropUnknownKind 表示未知或不适用的 Data.kind。
	DropUnknownKind
	// DropChannelBandwidth 表示信道出向带宽令牌桶耗尽而丢弃的副本。
	DropChannelBandwidth
	// DropFrameTooLarge 表示超过单帧上限的帧。
	DropFrameTooLarge
	// DropEgressLimited 表示目标 peer 的单连接出向带宽耗尽而丢弃的副本（docs/07 §8）。
	DropEgressLimited
	// DropHandshakeTimeout 表示握手未在 handshake_timeout 内完成。
	DropHandshakeTimeout
	dropReasonCount
)

var dropReasonNames = [dropReasonCount]string{
	"invalid", "rate_limited", "queue_full", "seq_replay",
	"unknown_kind", "channel_bandwidth", "frame_too_large",
	"egress_limited", "handshake_timeout",
}

// ConnRejectReason 是 cryhub_conn_rejects_total{reason} 的固定取值。
type ConnRejectReason int

const (
	// ConnRejectIPLimit 表示每 IP 并发连接上限拒绝。
	ConnRejectIPLimit ConnRejectReason = iota
	// ConnRejectGlobalLimit 表示全局连接数/内存预算拒绝。
	ConnRejectGlobalLimit
	connRejectReasonCount
)

var connRejectReasonNames = [connRejectReasonCount]string{"ip_limit", "global_limit"}

// ControlFrame 是 cryhub_frames_in_total 中控制帧的固定标签。
type ControlFrame int

const (
	// FrameHelloRequest 对应 ClientFrame.hello_request。
	FrameHelloRequest ControlFrame = iota
	// FrameHello 对应 ClientFrame.hello。
	FrameHello
	// FramePing 对应 ClientFrame.ping。
	FramePing
	// FrameLeave 对应 ClientFrame.leave。
	FrameLeave
	// FrameAck 对应 ClientFrame.ack（v1 预留，服务端只丢弃计数）。
	FrameAck
	// FrameRoster 对应 ClientFrame.roster_request（在线成员轮询）。
	FrameRoster
	controlFrameCount
)

var controlFrameNames = [controlFrameCount]string{"hello_request", "hello", "ping", "leave", "ack", "roster_request"}

const (
	// maxFrameKind 是 Data.kind 的最大值（shared/wire 中 1..12，含 DIRECT_TEXT）。
	maxFrameKind = 12
	// maxChannelSeries 限制 channel_hash 标签的序列数，超出后聚合到 otherLabel。
	maxChannelSeries = 1024
	// otherLabel 是越界/溢出标签的兜底值。
	otherLabel = "other"
)

// channelCounters 是每信道的出向聚合计数（只保存哈希，不保存 channel_id）。
type channelCounters struct {
	framesOut atomic.Uint64
	bytesOut  atomic.Uint64
	dropped   atomic.Uint64
	members   atomic.Int64
}

// Metrics 是进程内指标集合。零值不可用，请用 NewMetrics。
type Metrics struct {
	framesInKind [maxFrameKind + 2]atomic.Uint64 // 下标 1..maxFrameKind = kind，otherLabelIndex = 其它
	framesInCtrl [controlFrameCount]atomic.Uint64
	bytesIn      atomic.Uint64

	framesOut atomic.Uint64
	bytesOut  atomic.Uint64

	drops       [dropReasonCount]atomic.Uint64
	connRejects [connRejectReasonCount]atomic.Uint64

	queueFrames atomic.Int64
	queueBytes  atomic.Int64

	ipConns atomic.Int64
	ipAddrs atomic.Int64

	rejectMu sync.RWMutex
	rejects  map[string]*atomic.Uint64

	chMu     sync.RWMutex
	channels map[string]*channelCounters

	hist      *histogram // 握手耗时
	sendWait  *histogram // 入队到 Send 完成的等待延迟
	startedAt time.Time
}

// histogram 是固定桶直方图（桶计数非累积，导出时按 le 累加）。
type histogram struct {
	mu      sync.Mutex
	buckets []float64
	counts  []uint64 // 末位为 +Inf
	sum     float64
	count   uint64
}

func newHistogram(buckets []float64) *histogram {
	return &histogram{buckets: buckets, counts: make([]uint64, len(buckets)+1)}
}

func (h *histogram) observe(sec float64) {
	if h == nil || sec < 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sum += sec
	h.count++
	for i, b := range h.buckets {
		if sec <= b {
			h.counts[i]++
			return
		}
	}
	h.counts[len(h.buckets)]++
}

// writeProm 按 Prometheus 文本格式写一条 histogram。
func (h *histogram) writeProm(b *bytes.Buffer, name, help string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s histogram\n", name, help, name)
	var cum uint64
	for i, bound := range h.buckets {
		cum += h.counts[i]
		fmt.Fprintf(b, "%s_bucket{le=%q} %d\n", name, strconv.FormatFloat(bound, 'g', -1, 64), cum)
	}
	cum += h.counts[len(h.buckets)]
	fmt.Fprintf(b, "%s_bucket{le=\"+Inf\"} %d\n", name, cum)
	fmt.Fprintf(b, "%s_sum %s\n", name, strconv.FormatFloat(h.sum, 'g', -1, 64))
	fmt.Fprintf(b, "%s_count %d\n", name, h.count)
}

// otherLabelIndex 是 framesInKind 中兜底槽位的下标。
const otherLabelIndex = maxFrameKind + 1

// NewMetrics 创建空的指标集合。延迟直方图用固定桶（秒）。
func NewMetrics() *Metrics {
	buckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	return &Metrics{
		rejects:   make(map[string]*atomic.Uint64),
		channels:  make(map[string]*channelCounters),
		hist:      newHistogram(buckets),
		sendWait:  newHistogram(buckets),
		startedAt: time.Now(),
	}
}

// AddFrameInKind 计入一条 Data 入帧；kind 越界记入 other。
func (m *Metrics) AddFrameInKind(kind uint32) {
	if m == nil {
		return
	}
	switch {
	case kind >= 1 && kind <= maxFrameKind:
		m.framesInKind[kind].Add(1)
	case kind == 0:
		// kind=0 由校验行拦截，仍然计入 other（不进 Data.kind 序列）。
		m.framesInKind[otherLabelIndex].Add(1)
	default:
		m.framesInKind[otherLabelIndex].Add(1)
	}
}

// AddFrameInControl 计入一条控制帧入帧。
func (m *Metrics) AddFrameInControl(kind ControlFrame) {
	if m == nil || kind < 0 || kind >= controlFrameCount {
		return
	}
	m.framesInCtrl[kind].Add(1)
}

// AddBytesIn 计入入向字节（序列化后大小）。
func (m *Metrics) AddBytesIn(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.bytesIn.Add(uint64(n))
}

// AddFrameOut 计入一条出帧。
func (m *Metrics) AddFrameOut() {
	if m == nil {
		return
	}
	m.framesOut.Add(1)
}

// AddBytesOut 计入出向字节（序列化后大小）。
func (m *Metrics) AddBytesOut(n int64) {
	if m == nil || n <= 0 {
		return
	}
	m.bytesOut.Add(uint64(n))
}

// IncDrop 计入一次丢弃。
func (m *Metrics) IncDrop(r DropReason) {
	if m == nil || r < 0 || r >= dropReasonCount {
		return
	}
	m.drops[r].Add(1)
}

// IncConnReject 计入一次连接级拒绝（gRPC ResourceExhausted 路径）。
func (m *Metrics) IncConnReject(r ConnRejectReason) {
	if m == nil || r < 0 || r >= connRejectReasonCount {
		return
	}
	m.connRejects[r].Add(1)
}

// IncReject 计入一次 wire 错误码回包（cryhub_rejects_total{code}）。
func (m *Metrics) IncReject(code uint32) {
	if m == nil {
		return
	}
	label := strconv.FormatUint(uint64(code), 10)
	m.rejectMu.RLock()
	c := m.rejects[label]
	m.rejectMu.RUnlock()
	if c == nil {
		m.rejectMu.Lock()
		if c = m.rejects[label]; c == nil {
			c = new(atomic.Uint64)
			m.rejects[label] = c
		}
		m.rejectMu.Unlock()
	}
	c.Add(1)
}

// SetIPUsage 更新每 IP 限额的当前占用（连接总数、不同 IP 数）。
func (m *Metrics) SetIPUsage(conns, addrs int) {
	if m == nil {
		return
	}
	m.ipConns.Store(int64(conns))
	m.ipAddrs.Store(int64(addrs))
}

// ObserveHandshake 记录一次握手耗时（秒）。
func (m *Metrics) ObserveHandshake(d time.Duration) {
	if m == nil || d < 0 {
		return
	}
	m.hist.observe(d.Seconds())
}

// ObserveSendWait 记录一帧从入队到 Send 完成的等待延迟（秒）。
func (m *Metrics) ObserveSendWait(d time.Duration) {
	if m == nil || d < 0 {
		return
	}
	m.sendWait.observe(d.Seconds())
}

// SetChannelMembers 更新某信道的在线成员数（标签只用 8 hex channel_hash）。
func (m *Metrics) SetChannelMembers(hash string, n int) {
	if m == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	m.channelCounters(hash).members.Store(int64(n))
}

// addQueue 更新全局队列深度（入队为正、出队为负）。
func (m *Metrics) addQueue(frames, bytes int64) {
	if m == nil {
		return
	}
	if frames != 0 {
		m.queueFrames.Add(frames)
	}
	if bytes != 0 {
		m.queueBytes.Add(bytes)
	}
}

// channelCounters 返回（必要时创建）某信道的计数器；序列数超限时聚合到 other。
func (m *Metrics) channelCounters(hash string) *channelCounters {
	m.chMu.RLock()
	cc := m.channels[hash]
	m.chMu.RUnlock()
	if cc != nil {
		return cc
	}
	m.chMu.Lock()
	defer m.chMu.Unlock()
	if cc = m.channels[hash]; cc != nil {
		return cc
	}
	if len(m.channels) >= maxChannelSeries {
		hash = otherLabel
		if cc = m.channels[hash]; cc != nil {
			return cc
		}
	}
	cc = &channelCounters{}
	m.channels[hash] = cc
	return cc
}

// addChannelOut 计入某信道成功入队的出向帧与字节。
func (m *Metrics) addChannelOut(hash string, size int64) {
	if m == nil {
		return
	}
	cc := m.channelCounters(hash)
	cc.framesOut.Add(1)
	if size > 0 {
		cc.bytesOut.Add(uint64(size))
	}
}

// addChannelDrop 计入某信道因出向带宽被丢弃的副本。
func (m *Metrics) addChannelDrop(hash string) {
	if m == nil {
		return
	}
	m.channelCounters(hash).dropped.Add(1)
}

// dropChannel 在信道 TTL 释放时回收标签序列（避免基数只增不减）。
func (m *Metrics) dropChannel(hash string) {
	if m == nil {
		return
	}
	m.chMu.Lock()
	delete(m.channels, hash)
	m.chMu.Unlock()
}

// Stats 是 /metrics 需要的 hub 快照。
type Stats struct {
	// Connections 是当前 gRPC 流数。
	Connections int
	// Peers 是当前已注册 peer 数。
	Peers int
	// Channels 是当前存活信道数。
	Channels int
	// MemoryBytes 是队列字节的原子计数（估算内存）。
	MemoryBytes int64
}

// Stats 返回当前计数快照。
func (h *Hub) Stats() Stats {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return Stats{
		Connections: h.conns,
		Peers:       h.peers,
		Channels:    len(h.channels),
		MemoryBytes: h.memBytes.Load(),
	}
}

// Metrics 返回指标集合（只读用途：计数由 hub/relay 内部维护）。
func (h *Hub) Metrics() *Metrics { return h.metrics }

// WriteMetrics 以 Prometheus 文本格式（version=0.0.4）写出全部指标。
func (h *Hub) WriteMetrics(w io.Writer) error {
	st := h.Stats()
	m := h.metrics
	var b bytes.Buffer

	gauge := func(name, help string, v int64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, v)
	}
	counter := func(name, help string, v uint64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", name, help, name, name, v)
	}

	gauge("cryhub_connections", "Current transport connections.", int64(st.Connections))
	gauge("cryhub_peers", "Current registered peers.", int64(st.Peers))
	gauge("cryhub_channels", "Current live channels.", int64(st.Channels))
	gauge("cryhub_memory_bytes", "Estimated memory held by queued frames.", st.MemoryBytes)

	qf, qb := m.queueFrames.Load(), m.queueBytes.Load()
	if qf < 0 {
		qf = 0
	}
	if qb < 0 {
		qb = 0
	}
	gauge("cryhub_send_queue_frames", "Frames currently queued across all peers.", qf)
	gauge("cryhub_send_queue_bytes", "Bytes currently queued across all peers.", qb)
	gauge("cryhub_ip_connections", "Live sessions tracked by the per-IP limiter.", m.ipConns.Load())
	gauge("cryhub_ip_sources", "Distinct source addresses tracked by the per-IP limiter.", m.ipAddrs.Load())

	// 容量/限流参数快照（与 docs/07 §8 对齐，便于梯子式告警与扩容比对）。
	gauge("cryhub_limit_connections", "Configured global connection limit.", int64(h.limits.MaxConnections))
	gauge("cryhub_limit_conns_per_ip", "Configured per-IP connection limit.", int64(h.limits.MaxConnsPerIP))
	gauge("cryhub_limit_queue_frames_per_peer", "Configured send queue depth per peer.", int64(h.limits.QueueFrames))
	gauge("cryhub_limit_queue_bytes_per_peer", "Configured send queue byte cap per peer.", h.limits.QueueBytesPerPeer)
	gauge("cryhub_limit_queue_budget_bytes", "Configured total send queue byte budget.", h.limits.QueueBudget)
	gauge("cryhub_limit_memory_budget_bytes", "Configured estimated memory budget.", h.limits.MemoryBudget)
	gauge("cryhub_limit_egress_bytes_per_second", "Configured per-connection outbound byte rate.", h.limits.EgressRate)
	gauge("cryhub_limit_channel_bytes_per_second", "Configured per-channel outbound byte rate.", h.limits.ChannelByteRate)

	// cryhub_frames_in_total{kind}：kind 为 Data.kind 数值或控制帧类型名。
	b.WriteString("# HELP cryhub_frames_in_total Client frames received, by kind.\n# TYPE cryhub_frames_in_total counter\n")
	for kind := uint32(1); kind <= maxFrameKind; kind++ {
		if v := m.framesInKind[kind].Load(); v > 0 {
			fmt.Fprintf(&b, "cryhub_frames_in_total{kind=%q} %d\n", strconv.FormatUint(uint64(kind), 10), v)
		}
	}
	for i := 0; i < int(controlFrameCount); i++ {
		if v := m.framesInCtrl[i].Load(); v > 0 {
			fmt.Fprintf(&b, "cryhub_frames_in_total{kind=%q} %d\n", controlFrameNames[i], v)
		}
	}
	if v := m.framesInKind[otherLabelIndex].Load(); v > 0 {
		fmt.Fprintf(&b, "cryhub_frames_in_total{kind=%q} %d\n", otherLabel, v)
	}

	counter("cryhub_frames_out_total", "Server frames sent.", m.framesOut.Load())
	counter("cryhub_bytes_in_total", "Client frame bytes received.", m.bytesIn.Load())
	counter("cryhub_bytes_out_total", "Server frame bytes sent.", m.bytesOut.Load())

	// 每信道出向聚合（标签只用 8 hex channel_hash）。
	if chans := m.channelSnapshot(); len(chans) > 0 {
		b.WriteString("# HELP cryhub_channel_frames_out_total Frames queued per channel (hash-labeled).\n# TYPE cryhub_channel_frames_out_total counter\n")
		for _, c := range chans {
			fmt.Fprintf(&b, "cryhub_channel_frames_out_total{channel_hash=%q} %d\n", c.hash, c.frames)
		}
		b.WriteString("# HELP cryhub_channel_bytes_out_total Bytes queued per channel (hash-labeled).\n# TYPE cryhub_channel_bytes_out_total counter\n")
		for _, c := range chans {
			fmt.Fprintf(&b, "cryhub_channel_bytes_out_total{channel_hash=%q} %d\n", c.hash, c.bytes)
		}
		b.WriteString("# HELP cryhub_channel_dropped_total Copies dropped by channel outbound bandwidth.\n# TYPE cryhub_channel_dropped_total counter\n")
		for _, c := range chans {
			fmt.Fprintf(&b, "cryhub_channel_dropped_total{channel_hash=%q} %d\n", c.hash, c.dropped)
		}
	}

	// cryhub_members 即使没有存活信道也输出 HELP/TYPE，便于告警规则先上线。
	b.WriteString("# HELP cryhub_members Online members per channel (hash-labeled, docs/05 §8.1).\n# TYPE cryhub_members gauge\n")
	for _, c := range m.channelSnapshot() {
		fmt.Fprintf(&b, "cryhub_members{channel_hash=%q} %d\n", c.hash, c.members)
	}

	b.WriteString("# HELP cryhub_dropped_total Frames dropped, by reason.\n# TYPE cryhub_dropped_total counter\n")
	for i := DropReason(0); i < dropReasonCount; i++ {
		if v := m.drops[i].Load(); v > 0 {
			fmt.Fprintf(&b, "cryhub_dropped_total{reason=%q} %d\n", dropReasonNames[i], v)
		}
	}
	counter("cryhub_dropped_slow_total", "Peers disconnected as slow consumers.",
		m.drops[DropQueueFull].Load())

	b.WriteString("# HELP cryhub_rejects_total Protocol rejections, by wire error code.\n# TYPE cryhub_rejects_total counter\n")
	for _, r := range m.rejectSnapshot() {
		fmt.Fprintf(&b, "cryhub_rejects_total{code=%q} %d\n", r.label, r.value)
	}

	b.WriteString("# HELP cryhub_conn_rejects_total Connection-level rejections (gRPC ResourceExhausted).\n# TYPE cryhub_conn_rejects_total counter\n")
	for i := ConnRejectReason(0); i < connRejectReasonCount; i++ {
		if v := m.connRejects[i].Load(); v > 0 {
			fmt.Fprintf(&b, "cryhub_conn_rejects_total{reason=%q} %d\n", connRejectReasonNames[i], v)
		}
	}

	m.hist.writeProm(&b, "cryhub_handshake_seconds", "Handshake duration in seconds.")
	m.sendWait.writeProm(&b, "cryhub_send_wait_seconds", "Time a frame waited from enqueue to send completion, in seconds.")

	_, err := w.Write(b.Bytes())
	return err
}

// channelSample 是单个信道标签的渲染快照。
type channelSample struct {
	hash                   string
	frames, bytes, dropped uint64
	members                int64
}

// channelSnapshot 返回当前信道标签的稳定排序副本（持锁读取，避免与新建序列竞争）。
func (m *Metrics) channelSnapshot() []channelSample {
	m.chMu.RLock()
	out := make([]channelSample, 0, len(m.channels))
	for h, cc := range m.channels {
		out = append(out, channelSample{
			hash:    h,
			frames:  cc.framesOut.Load(),
			bytes:   cc.bytesOut.Load(),
			dropped: cc.dropped.Load(),
			members: cc.members.Load(),
		})
	}
	m.chMu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].hash < out[j].hash })
	return out
}

// rejectSample 是单个错误码计数的渲染快照。
type rejectSample struct {
	label string
	value uint64
}

// rejectSnapshot 返回已出现的错误码（字典序，输出稳定）。
func (m *Metrics) rejectSnapshot() []rejectSample {
	m.rejectMu.RLock()
	out := make([]rejectSample, 0, len(m.rejects))
	for l, c := range m.rejects {
		out = append(out, rejectSample{label: l, value: c.Load()})
	}
	m.rejectMu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].label < out[j].label })
	return out
}

// channelHash 把 channel_id 归一化为 8 hex 标签（截断 SHA-256），
// 满足 docs/05:271 的"不得把 channel_id 作为标签"。
func channelHash(channelID string) string {
	sum := sha256.Sum256([]byte(channelID))
	return hex.EncodeToString(sum[:4])
}
