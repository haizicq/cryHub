// Package config 解析中继服务端配置（JSON）。
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"cryhub/server/internal/hub"
)

// Config 是中继的可调参数。默认值只绑本地回环（生产门禁未过，见 docs/05 §7）。
type Config struct {
	ListenAddr  string     `json:"listen_addr"`
	HealthAddr  string     `json:"health_addr"`
	DevInsecure bool       `json:"dev_insecure"`
	TLSCertFile string     `json:"tls_cert_file"`
	TLSKeyFile  string     `json:"tls_key_file"`
	Limits      hub.Limits `json:"limits"`
}

// Default 返回默认配置：127.0.0.1:9443 / 127.0.0.1:9090 / h2c 明文。
func Default() Config {
	return Config{
		ListenAddr:  "127.0.0.1:9443",
		HealthAddr:  "127.0.0.1:9090",
		DevInsecure: true, // 开发默认 h2c；生产必须配 tls_cert_file/tls_key_file 并置 false
		Limits:      hub.DefaultLimits(),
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

// Validate 校验地址与配额。
func (c *Config) Validate() error {
	if err := validateAddr("listen_addr", c.ListenAddr); err != nil {
		return err
	}
	if err := validateAddr("health_addr", c.HealthAddr); err != nil {
		return err
	}
	if !c.DevInsecure {
		if strings.TrimSpace(c.TLSCertFile) == "" || strings.TrimSpace(c.TLSKeyFile) == "" {
			return fmt.Errorf("config: tls_cert_file and tls_key_file are required when dev_insecure=false")
		}
	}
	l := c.Limits
	switch {
	case l.MaxMembersPerChannel <= 0:
		return fmt.Errorf("config: limits.max_members_per_channel must be > 0")
	case l.MaxDevicesPerMember <= 0:
		return fmt.Errorf("config: limits.max_devices_per_member must be > 0")
	case l.QueueFrames <= 0:
		return fmt.Errorf("config: limits.queue_frames must be > 0")
	case l.QueueBytesPerPeer <= 0:
		return fmt.Errorf("config: limits.queue_bytes_per_peer must be > 0")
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
	case l.ChannelByteRate <= 0:
		return fmt.Errorf("config: limits.channel_byte_rate must be > 0")
	case l.ChannelByteBurst <= 0:
		return fmt.Errorf("config: limits.channel_byte_burst must be > 0")
	case l.MemberIdleTimeout <= 0:
		return fmt.Errorf("config: limits.member_idle_timeout must be > 0")
	case l.ChannelTTL <= 0:
		return fmt.Errorf("config: limits.channel_ttl must be > 0")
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
