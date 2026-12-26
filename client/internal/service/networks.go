package service

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"cryhub/client/internal/store"
	"cryhub/shared/ids"
	"cryhub/shared/wire"
)

// NetworkProfile 是一条本地网络连接配置（settings.json 持久化，不含任何密钥）。
// Host/Port 组成桌面端 gRPC 地址；Host/WSPort 组成移动端 WebSocket 网关地址（/ws/relay）；
// ChannelID 必须是本地已加入的信道。
type NetworkProfile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	WSPort     int    `json:"wsPort"`
	ChannelID  string `json:"channelId"`
	Insecure   bool   `json:"insecure"`
	ServerName string `json:"serverName"`
	TLSCAFile  string `json:"tlsCaFile"`
	CreatedAt  int64  `json:"createdAt"`
	UpdatedAt  int64  `json:"updatedAt"`
	// Private 为 true 表示私密连接：仅创建者可查看地址/端口、修改及在其下新建信道。
	Private bool `json:"private,omitempty"`
	// OwnerFingerprint 是连接创建者身份指纹，用于判定是否为本人创建。
	OwnerFingerprint string `json:"ownerFingerprint,omitempty"`
	// Owned 是 DTO 计算字段：当前成员是否可管理该连接（公开连接恒为 true；私密仅创建者）。
	Owned bool `json:"owned,omitempty"`
}

// NetworkProfileInput 是新增/编辑网络时的过桥入参（ID 为空表示新增）。
type NetworkProfileInput struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	WSPort     int    `json:"wsPort"`
	ChannelID  string `json:"channelId"`
	Insecure   bool   `json:"insecure"`
	ServerName string `json:"serverName"`
	TLSCAFile  string `json:"tlsCaFile"`
	Private    bool   `json:"private"`
	// OwnerFingerprint 仅用于导入邀请时保留创建者归属，普通本地编辑时不信任该字段。
	OwnerFingerprint string `json:"ownerFingerprint,omitempty"`
}

// RelaySwitchResult 是切换网络后的完整快照，前端可一次更新信道、成员与连接状态。
type RelaySwitchResult struct {
	Network NetworkProfile `json:"network"`
	Relay   RelayState     `json:"relay"`
	Channel Channel        `json:"channel"`
	Members []Member       `json:"members"`
}

// NetworkTestResult 是一次 TCP/TLS 连通性探测的结果。
// 只检查地址、端口与证书，不登录信道，不改变当前活动网络。
type NetworkTestResult struct {
	OK             bool   `json:"ok"`
	LatencyMs      int64  `json:"latencyMs"`
	Message        string `json:"message"`
	TLSFingerprint string `json:"tlsFingerprint"`
}

// TestNetwork 测试网络配置的连通性（TCP；安全连接额外做 TLS 握手）。
// 不要求本地已有信道密钥，也不改变当前活动网络。
func (r *Relay) TestNetwork(in NetworkProfileInput) (NetworkTestResult, error) {
	profile, appErr := normalizeNetworkProfile(in, r.core.opts.Now())
	if appErr != nil {
		return NetworkTestResult{}, appErr
	}
	addr := profile.address()
	started := time.Now()
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	if profile.Insecure {
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		latency := time.Since(started).Milliseconds()
		if err != nil {
			return NetworkTestResult{LatencyMs: latency, Message: testFailureMessage(err)}, nil
		}
		_ = conn.Close()
		return NetworkTestResult{OK: true, LatencyMs: latency, Message: "连接成功"}, nil
	}

	pem, err := os.ReadFile(profile.TLSCAFile)
	if err != nil {
		return NetworkTestResult{LatencyMs: time.Since(started).Milliseconds(), Message: "CA 文件读取失败"}, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return NetworkTestResult{LatencyMs: time.Since(started).Milliseconds(), Message: "CA 文件格式无效"}, nil
	}
	tlsDialer := &tls.Dialer{
		NetDialer: dialer,
		Config: &tls.Config{
			RootCAs:    pool,
			ServerName: profile.ServerName,
			NextProtos: []string{"h2"},
			MinVersion: tls.VersionTLS13,
		},
	}
	conn, err := tlsDialer.DialContext(ctx, "tcp", addr)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		return NetworkTestResult{LatencyMs: latency, Message: testFailureMessage(err)}, nil
	}
	defer conn.Close()
	fingerprint := ""
	if tlsConn, ok := conn.(*tls.Conn); ok {
		state := tlsConn.ConnectionState()
		if len(state.PeerCertificates) > 0 {
			fingerprint = tlsFingerprint(state.PeerCertificates[0].Raw)
		}
	}
	return NetworkTestResult{OK: true, LatencyMs: latency, Message: "连接成功", TLSFingerprint: fingerprint}, nil
}

func testFailureMessage(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "连接超时"
	case strings.Contains(strings.ToLower(err.Error()), "refused"):
		return "连接被拒绝"
	case strings.Contains(strings.ToLower(err.Error()), "no such host"):
		return "地址解析失败"
	case strings.Contains(strings.ToLower(err.Error()), "network is unreachable"):
		return "网络不可达"
	case strings.Contains(strings.ToLower(err.Error()), "certificate") || strings.Contains(strings.ToLower(err.Error()), "tls"):
		return "TLS 握手失败"
	default:
		return "连接失败"
	}
}

func tlsFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	hexStr := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(hexStr)/2)
	for i := 0; i < len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return fmt.Sprintf("%s", strings.Join(parts, ":"))
}

func (p NetworkProfile) address() string {
	return net.JoinHostPort(strings.TrimSpace(p.Host), strconv.Itoa(p.Port))
}

// Networks 返回本地网络配置（非敏感；锁定状态也可查看）。
func (r *Relay) Networks() ([]NetworkProfile, error) {
	r.core.Touch()
	selfFP := r.core.selfFingerprintValue()
	r.core.mu.Lock()
	defer r.core.mu.Unlock()
	out := append([]NetworkProfile(nil), r.core.networks...)
	if out == nil {
		out = []NetworkProfile{}
	}
	for i := range out {
		out[i] = sanitizeNetworkForCaller(out[i], selfFP)
	}
	return out, nil
}

func sanitizeNetworkForCaller(profile NetworkProfile, selfFP string) NetworkProfile {
	owned := !profile.Private || profile.OwnerFingerprint == selfFP
	out := profile
	out.Owned = owned
	out.OwnerFingerprint = ""
	if profile.Private && !owned {
		// 非创建者看不到具体地址/端口/TLS 配置，仅保留名称与私密标记用于展示/连接。
		out.Host = ""
		out.Port = 0
		out.WSPort = 0
		out.ServerName = ""
		out.TLSCAFile = ""
		out.Insecure = false
	}
	if profile.Private {
		out.OwnerFingerprint = profile.OwnerFingerprint
	}
	return out
}

// selfFingerprintValue 返回当前保险库成员身份指纹（用于判定私密连接归属）。
func (c *Core) selfFingerprintValue() string {
	c.mu.Lock()
	v := c.vault
	c.mu.Unlock()
	if v == nil {
		return ""
	}
	return fingerprint(v.Identity.Ed25519Pub)
}

// UpsertNetwork 新增或编辑网络配置（网络独立存在，信道在新增时从已有网络中选择）。
// 为兼容旧调用：若显式传入已存在的信道 ID，则同时把该信道绑定到本次网络。
func (r *Relay) UpsertNetwork(in NetworkProfileInput) (NetworkProfile, error) {
	c := r.core
	c.Touch()
	profile, appErr := normalizeNetworkProfile(in, c.opts.Now())
	if appErr != nil {
		return NetworkProfile{}, appErr
	}

	selfFP := c.selfFingerprintValue()
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NetworkProfile{}, NewAppError(CodeInternal, "请先解锁保险库再配置网络")
	}
	existing, hasExisting := c.findNetworkLocked(profile.ID)
	if hasExisting && existing.Private && existing.OwnerFingerprint != "" && existing.OwnerFingerprint != selfFP {
		c.mu.Unlock()
		return NetworkProfile{}, NewAppError(CodeInternal, "私密连接仅创建者可修改")
	}
	if hasExisting {
		profile.CreatedAt = existing.CreatedAt
		// 归属不可被编辑改动；旧网络没有归属时补记为创建者。
		if existing.OwnerFingerprint != "" {
			profile.OwnerFingerprint = existing.OwnerFingerprint
		} else {
			profile.OwnerFingerprint = selfFP
		}
	} else {
		profile.CreatedAt = c.opts.Now().UnixMilli()
		profile.OwnerFingerprint = selfFP
	}
	profile.Owned = false
	profile.UpdatedAt = c.opts.Now().UnixMilli()
	st := c.st
	c.mu.Unlock()

	// 兼容旧行为：传入信道 ID 时同时建立信道→网络绑定。
	if profile.ChannelID != "" {
		if ch, err := st.GetChannel(profile.ChannelID); err == nil {
			ch.NetworkID = profile.ID
			_, _ = st.PutChannel(*ch)
		}
	}

	c.mu.Lock()
	next := make([]NetworkProfile, 0, len(c.networks)+1)
	replaced := false
	for _, item := range c.networks {
		if item.ID == profile.ID {
			next = append(next, profile)
			replaced = true
			continue
		}
		next = append(next, item)
	}
	if !replaced {
		next = append(next, profile)
	}
	if err := c.saveNetworksLocked(next, c.activeNetwork); err != nil {
		c.mu.Unlock()
		return NetworkProfile{}, WrapError(err)
	}
	c.networks = next
	c.mu.Unlock()
	return sanitizeNetworkForCaller(profile, selfFP), nil
}

// RemoveNetwork 删除网络配置；若删除的是当前活动网络，同时断开连接并把成员置为离线。
func (r *Relay) RemoveNetwork(id string) error {
	c := r.core
	c.Touch()
	id = strings.TrimSpace(id)
	if id == "" {
		return NewAppError(CodeInternal, "网络 ID 为空")
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "请先解锁保险库再修改网络")
	}
	profile, exists := c.findNetworkLocked(id)
	if !exists {
		c.mu.Unlock()
		return NewAppError(CodeInternal, "网络配置不存在")
	}
	// 每个信道必须依赖一个网络：已被信道绑定的网络不得删除。
	if c.st != nil {
		if list, err := c.st.ListChannels(); err == nil {
			for _, ch := range list {
				if ch.NetworkID == profile.ID {
					c.mu.Unlock()
					return NewAppError(CodeInternal, "该网络已绑定信道，请先为信道切换其他网络")
				}
			}
		}
	}
	next := make([]NetworkProfile, 0, len(c.networks))
	for _, item := range c.networks {
		if item.ID != id {
			next = append(next, item)
		}
	}
	active := c.activeNetwork
	if active == id {
		active = ""
	}
	if err := c.saveNetworksLocked(next, active); err != nil {
		c.mu.Unlock()
		return WrapError(err)
	}
	wasActive := c.activeNetwork == id
	c.networks = next
	c.activeNetwork = active
	c.mu.Unlock()

	if wasActive {
		c.disconnectAllSessions()
	}
	return nil
}

// SwitchNetwork 校验信道可用后切换网络：断开旧会话、建立新连接、同步在线成员。
func (r *Relay) SwitchNetwork(id string) (RelaySwitchResult, error) {
	c := r.core
	c.Touch()
	id = strings.TrimSpace(id)
	if id == "" {
		return RelaySwitchResult{}, NewAppError(CodeInternal, "请选择网络")
	}

	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil || c.vault == nil {
		c.mu.Unlock()
		return RelaySwitchResult{}, NewAppError(CodeInternal, "请先解锁保险库")
	}
	profile, ok := c.findNetworkLocked(id)
	if !ok {
		c.mu.Unlock()
		return RelaySwitchResult{}, NewAppError(CodeInternal, "网络配置不存在")
	}
	st := c.st
	previous := c.activeNetwork
	previousRelay := c.relay
	c.mu.Unlock()

	// 选择绑定到该网络的信道：优先当前活动信道，其次首个绑定该网络的信道。
	channelID, err := c.channelForNetwork(st, profile)
	if err != nil {
		c.mu.Lock()
		c.activeNetwork = previous
		c.mu.Unlock()
		return RelaySwitchResult{}, err
	}
	c.mu.Lock()
	c.activeNetwork = id
	c.mu.Unlock()

	// 先做本地校验：信道和密钥都必须存在，避免把错误配置带到网络层。
	ch, err := st.GetChannel(channelID)
	if err != nil {
		c.mu.Lock()
		c.activeNetwork = previous
		c.mu.Unlock()
		return RelaySwitchResult{}, NewAppError(CodeChannelInvalid, "本地没有该信道，请先导入邀请")
	}
	key, err := st.GetChannelKey(ch.PK, ch.KeyID)
	if err != nil || len(key) != 32 {
		c.mu.Lock()
		c.activeNetwork = previous
		c.mu.Unlock()
		return RelaySwitchResult{}, NewAppError(CodeChannelLocked, "信道密钥缺失，需重新加入")
	}

	// 切换语义：保留其它信道/网络会话在线；确保切换目标会话已建立，失败时保持原活动网络不变。
	sess, err := c.dialChannelWithProfile(channelID, &profile)
	if err != nil {
		c.mu.Lock()
		c.activeNetwork = previous
		c.relay = previousRelay
		failed := c.relay
		c.mu.Unlock()
		c.bus.Emit(EventRelayState, failed)
		return RelaySwitchResult{}, WrapError(err)
	}
	if sess == nil {
		c.mu.Lock()
		c.activeNetwork = previous
		c.relay = previousRelay
		c.mu.Unlock()
		return RelaySwitchResult{}, NewAppError(CodeInternal, "切换网络失败")
	}

	c.mu.Lock()
	_ = c.saveNetworksLocked(c.networks, id)
	relay := c.relay
	c.mu.Unlock()

	members, _ := NewChannels(c).Members(channelID)
	ch, err = st.GetChannel(channelID)
	if err != nil {
		return RelaySwitchResult{}, WrapError(err)
	}
	return RelaySwitchResult{
		Network: sanitizeNetworkForCaller(profile, c.selfFingerprintValue()),
		Relay:   relay,
		Channel: c.channelDTO(st, *ch),
		Members: members,
	}, nil
}

// channelForNetwork 找出绑定到指定网络的信道（活动信道优先）。
func (c *Core) channelForNetwork(st *store.Store, profile NetworkProfile) (string, error) {
	list, err := st.ListChannels()
	if err != nil {
		return "", WrapError(err)
	}
	c.mu.Lock()
	activeChannel := c.relay.ChannelID
	c.mu.Unlock()
	for _, ch := range list {
		if ch.NetworkID == profile.ID && ch.ID == activeChannel {
			return ch.ID, nil
		}
	}
	// 切换到该网络时优先选择有新消息的信道；无未读时回退首个绑定信道。
	for _, ch := range list {
		if ch.NetworkID == profile.ID && (ch.Unread > 0 || st.TotalDMUnread(ch.PK) > 0) {
			return ch.ID, nil
		}
	}
	for _, ch := range list {
		if ch.NetworkID == profile.ID {
			return ch.ID, nil
		}
	}
	// 兼容旧数据：网络上的 legacy ChannelID。
	if profile.ChannelID != "" {
		if _, err := st.GetChannel(profile.ChannelID); err == nil {
			return profile.ChannelID, nil
		}
	}
	return "", NewAppError(CodeChannelInvalid, "该网络未绑定任何信道，请先为信道绑定该网络")
}

// boundNetworkForChannelLocked 返回信道当前绑定的网络（优先按 NetworkID，兼容旧数据 ChannelID）。
func (c *Core) boundNetworkForChannelLocked(channelID string, networkID string) (NetworkProfile, bool) {
	if networkID != "" {
		if profile, ok := c.findNetworkLocked(networkID); ok {
			return profile, true
		}
	}
	if profile, ok := c.activeNetworkProfileLocked(); ok && profile.ChannelID == channelID {
		return profile, true
	}
	for _, profile := range c.networks {
		if profile.ChannelID == channelID {
			return profile, true
		}
	}
	return NetworkProfile{}, false
}

func parseRelayHostPort(addr string) (string, int) {
	addr = strings.TrimSpace(addr)
	if host, portStr, err := net.SplitHostPort(addr); err == nil {
		if port, perr := strconv.Atoi(portStr); perr == nil && port >= 1 && port <= 65535 {
			return host, port
		}
	}
	return "127.0.0.1", 9443
}

// fallbackNetworkInput 用启动参数构造默认网络配置（用于旧数据迁移或无可用配置时）。
func (c *Core) fallbackNetworkInput(channelID string) NetworkProfileInput {
	host, port := parseRelayHostPort(c.opts.RelayAddr)
	insecure := c.opts.Insecure
	ca := strings.TrimSpace(c.opts.TLSCAFile)
	if !insecure && ca == "" {
		insecure = true
	}
	return NetworkProfileInput{
		Name:       "默认网络",
		Host:       host,
		Port:       port,
		ChannelID:  "",
		Insecure:   insecure,
		ServerName: strings.TrimSpace(c.opts.ServerName),
		TLSCAFile:  ca,
	}
}

// defaultNetworkForNewChannel 为旧调用兼容选择现有活动/最近网络；没有网络时创建一个默认网络。
func (c *Core) defaultNetworkForNewChannel() (NetworkProfile, error) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NetworkProfile{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if profile, ok := c.activeNetworkProfileLocked(); ok {
		c.mu.Unlock()
		return profile, nil
	}
	if len(c.networks) > 0 {
		profile := c.networks[0]
		for _, item := range c.networks[1:] {
			if item.UpdatedAt >= profile.UpdatedAt {
				profile = item
			}
		}
		c.mu.Unlock()
		return profile, nil
	}
	c.mu.Unlock()
	profile, appErr := normalizeNetworkProfile(c.fallbackNetworkInput(""), c.opts.Now())
	if appErr != nil {
		return NetworkProfile{}, appErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateUnlocked || c.st == nil {
		return NetworkProfile{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	next := append(append([]NetworkProfile(nil), c.networks...), profile)
	active := c.activeNetwork
	if active == "" {
		active = profile.ID
	}
	if err := c.saveNetworksLocked(next, active); err != nil {
		return NetworkProfile{}, WrapError(err)
	}
	c.networks = next
	c.activeNetwork = active
	return profile, nil
}

// ensureChannelNetwork 确保信道绑定到一个存在的网络；旧数据按 legacy ChannelID 迁移，否则补默认网络。
func (c *Core) ensureChannelNetwork(channelID string) (NetworkProfile, error) {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return NetworkProfile{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	st := c.st
	c.mu.Unlock()
	ch, err := st.GetChannel(channelID)
	if err != nil {
		return NetworkProfile{}, errorf("信道不存在")
	}
	c.mu.Lock()
	if profile, ok := c.boundNetworkForChannelLocked(ch.ID, ch.NetworkID); ok {
		if ch.NetworkID != profile.ID {
			ch.NetworkID = profile.ID
			_, _ = st.PutChannel(*ch)
		}
		c.mu.Unlock()
		return profile, nil
	}
	c.mu.Unlock()

	profile, appErr := normalizeNetworkProfile(c.fallbackNetworkInput(""), c.opts.Now())
	if appErr != nil {
		return NetworkProfile{}, appErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateUnlocked || c.st == nil {
		return NetworkProfile{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if existing, ok := c.boundNetworkForChannelLocked(ch.ID, ch.NetworkID); ok {
		return existing, nil
	}
	ch.NetworkID = profile.ID
	if _, err := st.PutChannel(*ch); err != nil {
		return NetworkProfile{}, WrapError(err)
	}
	next := append(append([]NetworkProfile(nil), c.networks...), profile)
	active := c.activeNetwork
	if active == "" {
		active = profile.ID
	}
	if err := c.saveNetworksLocked(next, active); err != nil {
		return NetworkProfile{}, WrapError(err)
	}
	c.networks = next
	c.activeNetwork = active
	return profile, nil
}

// importChannelNetwork 在导入信道时判断网络是否存在：按 ID 或端点匹配复用，否则新增。
func (c *Core) importChannelNetwork(fromInvite NetworkProfile) (NetworkProfile, error) {
	input := NetworkProfileInput{
		ID: fromInvite.ID, Name: fromInvite.Name, Host: fromInvite.Host, Port: fromInvite.Port, WSPort: fromInvite.WSPort,
		ChannelID: "", Insecure: fromInvite.Insecure, ServerName: fromInvite.ServerName, TLSCAFile: fromInvite.TLSCAFile,
		Private: fromInvite.Private, OwnerFingerprint: fromInvite.OwnerFingerprint,
	}
	profile, appErr := normalizeNetworkProfile(input, c.opts.Now())
	if appErr != nil {
		return NetworkProfile{}, appErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != StateUnlocked || c.st == nil {
		return NetworkProfile{}, NewAppError(CodeInternal, "保险库已锁定")
	}
	if fromInvite.ID != "" {
		if existing, ok := c.findNetworkLocked(strings.TrimSpace(fromInvite.ID)); ok {
			return existing, nil
		}
	}
	for _, item := range c.networks {
		if item.Host == profile.Host && item.Port == profile.Port && item.WSPort == profile.WSPort && item.Insecure == profile.Insecure &&
			item.ServerName == profile.ServerName && item.TLSCAFile == profile.TLSCAFile {
			return item, nil
		}
	}
	next := append(append([]NetworkProfile(nil), c.networks...), profile)
	if err := c.saveNetworksLocked(next, profile.ID); err != nil {
		return NetworkProfile{}, WrapError(err)
	}
	c.networks = next
	c.activeNetwork = profile.ID
	return profile, nil
}

// ensureChannelNetworks 为升级后缺少网络绑定的既有信道补齐网络并绑定。
func (c *Core) ensureChannelNetworks() {
	c.mu.Lock()
	if c.state != StateUnlocked || c.st == nil {
		c.mu.Unlock()
		return
	}
	st := c.st
	c.mu.Unlock()
	list, err := st.ListChannels()
	if err != nil {
		return
	}
	for _, ch := range list {
		_, _ = c.ensureChannelNetwork(ch.ID)
	}
	// 迁移旧网络中绑定在 ChannelID 上的关系，避免更新/切换歧义。
	c.mu.Lock()
	changed := false
	for i := range c.networks {
		if c.networks[i].ChannelID != "" {
			c.networks[i].ChannelID = ""
			changed = true
		}
	}
	if changed {
		_ = c.saveNetworksLocked(c.networks, c.activeNetwork)
	}
	c.mu.Unlock()
}

func normalizeNetworkProfile(in NetworkProfileInput, now time.Time) (NetworkProfile, *AppError) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return NetworkProfile{}, NewAppError(CodeInternal, "网络名称不能为空")
	}
	if len([]rune(name)) > 64 {
		return NetworkProfile{}, NewAppError(CodeInternal, "网络名称最多 64 个字符")
	}
	host := strings.TrimSpace(in.Host)
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimPrefix(host, "https://")
	if host == "" {
		return NetworkProfile{}, NewAppError(CodeInternal, "IP / 主机不能为空")
	}
	if strings.ContainsAny(host, " /\\") {
		return NetworkProfile{}, NewAppError(CodeInternal, "IP / 主机格式无效")
	}
	if in.Port < 1 || in.Port > 65535 {
		return NetworkProfile{}, NewAppError(CodeInternal, "端口必须在 1-65535 之间")
	}
	wsPort := in.WSPort
	if wsPort == 0 {
		// 旧配置/旧接口未提供 WS 端口时按约定取相邻端口（默认 9443 → 9444）。
		if in.Port == 9443 {
			wsPort = 9444
		} else if in.Port < 65535 {
			wsPort = in.Port + 1
		} else {
			wsPort = 9444
		}
	}
	if wsPort < 1 || wsPort > 65535 {
		return NetworkProfile{}, NewAppError(CodeInternal, "WebSocket 端口必须在 1-65535 之间")
	}
	channelID := strings.ToUpper(strings.TrimSpace(in.ChannelID))
	if channelID != "" && !wire.ValidChannelID(channelID) {
		return NetworkProfile{}, NewAppError(CodeChannelInvalid, "信道 ID 必须是 16 位 Crockford Base32")
	}
	caFile := strings.TrimSpace(in.TLSCAFile)
	if !in.Insecure && caFile == "" {
		return NetworkProfile{}, NewAppError(CodeInternal, "安全连接需要 CA 文件；本地开发可开启不安全连接")
	}

	id := strings.TrimSpace(in.ID)
	if id == "" {
		raw, err := ids.UUIDv7()
		if err != nil {
			return NetworkProfile{}, WrapError(err)
		}
		id = "net-" + hex.EncodeToString(raw[:])
	}
	ts := now.UnixMilli()
	return NetworkProfile{
		ID:               id,
		Name:             name,
		Host:             host,
		Port:             in.Port,
		WSPort:           wsPort,
		ChannelID:        channelID,
		Insecure:         in.Insecure,
		ServerName:       strings.TrimSpace(in.ServerName),
		TLSCAFile:        caFile,
		Private:          in.Private,
		OwnerFingerprint: strings.TrimSpace(in.OwnerFingerprint),
		CreatedAt:        ts,
		UpdatedAt:        ts,
	}, nil
}

func (c *Core) findNetworkLocked(id string) (NetworkProfile, bool) {
	for _, item := range c.networks {
		if item.ID == id {
			return item, true
		}
	}
	return NetworkProfile{}, false
}

func (c *Core) activeNetworkProfileLocked() (NetworkProfile, bool) {
	if c.activeNetwork == "" {
		return NetworkProfile{}, false
	}
	return c.findNetworkLocked(c.activeNetwork)
}

// networkProfileForChannelLocked 选择当前活动网络；若未设置活动网络，则退回到该信道的首个配置。
// 若该信道尚未绑定任何网络配置（例如先保存远程中继再新建信道），退回活动网络或最近更新的网络配置，
// 用其中继地址建连，而不是回落到内置 127.0.0.1 默认值。
func (c *Core) networkProfileForChannelLocked(channelID string) (NetworkProfile, bool) {
	if profile, ok := c.activeNetworkProfileLocked(); ok && profile.ChannelID == channelID {
		return profile, true
	}
	for _, profile := range c.networks {
		if profile.ChannelID == channelID {
			return profile, true
		}
	}
	if profile, ok := c.activeNetworkProfileLocked(); ok {
		return profile, true
	}
	if len(c.networks) > 0 {
		latest := c.networks[0]
		for _, profile := range c.networks[1:] {
			if profile.UpdatedAt >= latest.UpdatedAt {
				latest = profile
			}
		}
		return latest, true
	}
	return NetworkProfile{}, false
}

func (c *Core) saveNetworksLocked(networks []NetworkProfile, activeID string) error {
	return c.writeSettings(func(s *settingsFile) {
		s.Networks = append([]NetworkProfile(nil), networks...)
		s.ActiveNetworkID = activeID
	})
}

func (c *Core) networkRelayMetaLocked() (id, name, channelID, addr string) {
	if profile, ok := c.activeNetworkProfileLocked(); ok {
		return profile.ID, profile.Name, profile.ChannelID, profile.address()
	}
	return "", "", "", c.opts.RelayAddr
}
