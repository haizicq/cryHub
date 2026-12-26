// Package config 解析中继服务端配置（JSON）。
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"cryhub/server/internal/hub"
	"cryhub/server/internal/tlscert"
	"cryhub/shared/wire"
)

// GRPCConfig 是传输层参数（docs/05 §7 的 `grpc:` 段），与业务 limits 分开。
type GRPCConfig struct {
	MaxConcurrentStreams        uint32        `json:"max_concurrent_streams"`
	MaxRecvMsgBytes             int           `json:"max_recv_msg_bytes"`
	KeepaliveTime               time.Duration `json:"keepalive_time"`
	KeepaliveEnforcementMinTime time.Duration `json:"keepalive_enforcement_min_time"`
	KeepaliveTimeout            time.Duration `json:"keepalive_timeout"`
}

// Config 是中继的可调参数。默认监听所有网卡（方便局域网/移动端直接接入）；如仅需本机使用，可在配置或命令行显式改为 127.0.0.1。
type Config struct {
	ListenAddr string `json:"listen_addr"`
	HealthAddr string `json:"health_addr"`
	// WSListenAddr 是移动 WebSocket 网关（/ws/relay）的监听地址。
	// 空串表示禁用 WS 网关；非 dev_insecure 时同一 TLS 证书承载 WSS（TLS 1.3）。
	WSListenAddr string     `json:"ws_listen_addr"`
	DevInsecure  bool       `json:"dev_insecure"`
	TLSCertFile  string     `json:"tls_cert_file"`
	TLSKeyFile   string     `json:"tls_key_file"`
	Limits       hub.Limits `json:"limits"`
	GRPC         GRPCConfig `json:"grpc"`

	// TLSPins 是允许的服务端证书 SPKI SHA-256 白名单（证书固定的服务端侧校验）。
	// 为空表示不固定；支持 "sha256:AA:BB..." 或 64 hex。
	TLSPins []string `json:"tls_pins"`
	// TLSReloadInterval 是证书文件轮询间隔；0 表示只在 SIGHUP 时重载。
	TLSReloadInterval time.Duration `json:"tls_reload_interval"`
	// ReadyMinCertValidity 是 /readyz 要求的最小剩余有效期（docs/05 §8.3：7 天）。
	ReadyMinCertValidity time.Duration `json:"ready_min_cert_validity"`
	// ReadyMemoryHighWater 是 /readyz 的内存高水位比例（docs/05 §8.3：< 90%）。
	ReadyMemoryHighWater float64 `json:"ready_memory_high_water"`
	// AllowOversubscribe 允许容量参数不自洽（仅告警），见 docs/05 §7。
	AllowOversubscribe bool `json:"allow_oversubscribe"`
}

// Default 返回默认配置：0.0.0.0:9443 / 127.0.0.1:9090 / WS 0.0.0.0:9444 / h2c 明文（dev_insecure=true，仅建议在可信局域网使用）。
func Default() Config {
	return Config{
		ListenAddr:           "0.0.0.0:9443",
		HealthAddr:           "127.0.0.1:9090",
		WSListenAddr:         "0.0.0.0:9444",
		DevInsecure:          true, // 开发默认 h2c；生产必须配 tls_cert_file/tls_key_file 并置 false
		Limits:               hub.DefaultLimits(),
		GRPC:                 DefaultGRPC(),
		TLSReloadInterval:    5 * time.Minute,
		ReadyMinCertValidity: 7 * 24 * time.Hour,
		ReadyMemoryHighWater: 0.9,
	}
}

// DefaultGRPC 返回 docs/05 §7 的 grpc 段默认值。
func DefaultGRPC() GRPCConfig {
	return GRPCConfig{
		MaxConcurrentStreams:        1,         // 一连接一流，max_conns 才真实
		MaxRecvMsgBytes:             384 << 10, // 384 KiB，卡住 320 KiB 帧
		KeepaliveTime:               60 * time.Second,
		KeepaliveEnforcementMinTime: 20 * time.Second,
		KeepaliveTimeout:            20 * time.Second,
	}
}

// Load 读取配置文件。path=="" 直接返回 Default()；JSON 未知字段视为错误。
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: open %s: %w", path, err)
	}
	defer f.Close()

	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("config: decode %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate 校验地址、TLS 指纹与容量参数（docs/05 §7 的启动硬校验）。
func (c *Config) Validate() error {
	if err := validateAddr("listen_addr", c.ListenAddr); err != nil {
		return err
	}
	if err := validateAddr("health_addr", c.HealthAddr); err != nil {
		return err
	}
	if strings.TrimSpace(c.WSListenAddr) != "" {
		if err := validateAddr("ws_listen_addr", c.WSListenAddr); err != nil {
			return err
		}
	}
	if !c.DevInsecure {
		if strings.TrimSpace(c.TLSCertFile) == "" || strings.TrimSpace(c.TLSKeyFile) == "" {
			return fmt.Errorf("config: tls_cert_file and tls_key_file are required when dev_insecure=false")
		}
	}
	for _, pin := range c.TLSPins {
		if _, err := tlscert.NormalizePin(pin); err != nil {
			return fmt.Errorf("config: tls_pins: %w", err)
		}
	}
	if len(c.TLSPins) > 0 && c.DevInsecure {
		return fmt.Errorf("config: tls_pins requires dev_insecure=false")
	}
	if c.TLSReloadInterval < 0 {
		return fmt.Errorf("config: tls_reload_interval must be >= 0")
	}
	if c.TLSReloadInterval > 0 && c.TLSReloadInterval < time.Second {
		return fmt.Errorf("config: tls_reload_interval must be >= 1s")
	}
	if c.ReadyMinCertValidity <= 0 {
		return fmt.Errorf("config: ready_min_cert_validity must be > 0")
	}
	if c.ReadyMemoryHighWater <= 0 || c.ReadyMemoryHighWater > 1 {
		return fmt.Errorf("config: ready_memory_high_water must be in (0, 1]")
	}
	if err := c.GRPC.validate(); err != nil {
		return err
	}
	if err := validateLimits(c.Limits); err != nil {
		return err
	}
	if !c.AllowOversubscribe {
		if err := c.checkCapacity(); err != nil {
			return err
		}
	}
	return nil
}

// validateLimits 校验 limits 的每一项（保持原有错误文案）。
func validateLimits(l hub.Limits) error {
	switch {
	case l.MaxMembersPerChannel <= 0:
		return fmt.Errorf("config: limits.max_members_per_channel must be > 0")
	case l.MaxDevicesPerMember <= 0:
		return fmt.Errorf("config: limits.max_devices_per_member must be > 0")
	case l.QueueFrames <= 0:
		return fmt.Errorf("config: limits.queue_frames must be > 0")
	case l.QueueBytesPerPeer <= 0:
		return fmt.Errorf("config: limits.queue_bytes_per_peer must be > 0")
	case l.QueueBudget <= 0:
		return fmt.Errorf("config: limits.queue_budget must be > 0")
	case l.MaxConnections <= 0:
		return fmt.Errorf("config: limits.max_connections must be > 0")
	case l.MaxConnsPerIP <= 0:
		return fmt.Errorf("config: limits.max_conns_per_ip must be > 0")
	case l.MemoryBudget <= 0:
		return fmt.Errorf("config: limits.memory_budget must be > 0")
	case l.FrameRate <= 0:
		return fmt.Errorf("config: limits.frame_rate must be > 0")
	case l.FrameBurst <= 0:
		return fmt.Errorf("config: limits.frame_burst must be > 0")
	case l.ByteRate <= 0:
		return fmt.Errorf("config: limits.byte_rate must be > 0")
	case l.ByteBurst <= 0:
		return fmt.Errorf("config: limits.byte_burst must be > 0")
	case l.EgressRate <= 0:
		return fmt.Errorf("config: limits.egress_rate must be > 0")
	case l.EgressBurst <= 0:
		return fmt.Errorf("config: limits.egress_burst must be > 0")
	case l.ChannelByteRate <= 0:
		return fmt.Errorf("config: limits.channel_byte_rate must be > 0")
	case l.ChannelByteBurst <= 0:
		return fmt.Errorf("config: limits.channel_byte_burst must be > 0")
	case l.MemberIdleTimeout <= 0:
		return fmt.Errorf("config: limits.member_idle_timeout must be > 0")
	case l.ChannelTTL <= 0:
		return fmt.Errorf("config: limits.channel_ttl must be > 0")
	case l.HandshakeTimeout <= 0:
		return fmt.Errorf("config: limits.handshake_timeout must be > 0")
	case l.ChallengeTTL <= 0:
		return fmt.Errorf("config: limits.challenge_ttl must be > 0")
	}
	return nil
}

// checkCapacity 实现 docs/05 §7 的三条自洽规则。
func (c *Config) checkCapacity() error {
	l := c.Limits
	if l.EgressBurst > l.QueueBytesPerPeer {
		return fmt.Errorf("config: limits.egress_burst (%d) must be <= limits.queue_bytes_per_peer (%d)",
			l.EgressBurst, l.QueueBytesPerPeer)
	}
	if l.ChannelByteRate < l.EgressRate {
		return fmt.Errorf("config: limits.channel_byte_rate (%d) must be >= limits.egress_rate (%d)",
			l.ChannelByteRate, l.EgressRate)
	}
	if l.QueueBudget > l.MemoryBudget {
		return fmt.Errorf("config: limits.queue_budget (%d) must be <= limits.memory_budget (%d)",
			l.QueueBudget, l.MemoryBudget)
	}
	// memory_budget ≥ queue_budget + max_conns × 72KiB + 128MiB
	const perConnEstimate = 72 << 10
	const runtimeReserve = 128 << 20
	need := l.QueueBudget + int64(l.MaxConnections)*perConnEstimate + runtimeReserve
	if l.MemoryBudget < need {
		return fmt.Errorf("config: limits.memory_budget (%d) must be >= queue_budget + max_connections*72KiB + 128MiB (%d)",
			l.MemoryBudget, need)
	}
	return nil
}

func (g *GRPCConfig) validate() error {
	switch {
	case g.MaxConcurrentStreams == 0:
		return fmt.Errorf("config: grpc.max_concurrent_streams must be > 0")
	case g.MaxRecvMsgBytes < wire.MaxFrameBytes:
		return fmt.Errorf("config: grpc.max_recv_msg_bytes must be >= wire.MaxFrameBytes (%d)", wire.MaxFrameBytes)
	case g.KeepaliveTime <= 0:
		return fmt.Errorf("config: grpc.keepalive_time must be > 0")
	case g.KeepaliveEnforcementMinTime <= 0:
		return fmt.Errorf("config: grpc.keepalive_enforcement_min_time must be > 0")
	case g.KeepaliveTimeout <= 0:
		return fmt.Errorf("config: grpc.keepalive_timeout must be > 0")
	}
	return nil
}

func validateAddr(name, addr string) error {
	if strings.TrimSpace(addr) == "" {
		return fmt.Errorf("config: %s must not be empty", name)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("config: %s = %q: %w", name, addr, err)
	}
	if host == "" {
		return fmt.Errorf("config: %s = %q: host must not be empty", name, addr)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 {
		return fmt.Errorf("config: %s = %q: invalid port", name, addr)
	}
	return nil
}
