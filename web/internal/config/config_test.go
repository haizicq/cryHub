package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefault(t *testing.T) {
	c := Default()
	if c.ListenAddr != "0.0.0.0:9443" {
		t.Fatalf("listen_addr = %q", c.ListenAddr)
	}
	if c.HealthAddr != "127.0.0.1:9090" {
		t.Fatalf("health_addr = %q", c.HealthAddr)
	}
	if c.WSListenAddr != "0.0.0.0:9444" {
		t.Fatalf("ws_listen_addr = %q", c.WSListenAddr)
	}
	if !c.DevInsecure {
		t.Fatal("dev_insecure should default to true (本轮无 TLS)")
	}
	if c.Limits.MaxMembersPerChannel != 128 || c.Limits.MaxDevicesPerMember != 2 {
		t.Fatalf("limits = %+v", c.Limits)
	}
	if c.Limits.MemberIdleTimeout != 60*time.Second || c.Limits.ChannelTTL != 10*time.Minute {
		t.Fatalf("timeouts = %+v", c.Limits)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("default config must be valid: %v", err)
	}
}

func TestLoadEmptyPathReturnsDefault(t *testing.T) {
	c, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\"): %v", err)
	}
	if c.ListenAddr != Default().ListenAddr || c.Limits.MaxConnections != Default().Limits.MaxConnections {
		t.Fatalf("want defaults, got %+v", c)
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "relay.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

func TestLoadValid(t *testing.T) {
	p := writeConfig(t, `{
		"listen_addr": "127.0.0.1:19443",
		"health_addr": "127.0.0.1:19090",
		"dev_insecure": false,
		"tls_cert_file": "dev-certs/relay.pem",
		"tls_key_file": "dev-certs/relay-key.pem",
		"limits": {"max_connections": 12}
	}`)
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.ListenAddr != "127.0.0.1:19443" || c.HealthAddr != "127.0.0.1:19090" {
		t.Fatalf("addrs = %q / %q", c.ListenAddr, c.HealthAddr)
	}
	if c.DevInsecure {
		t.Fatal("dev_insecure should be false")
	}
	if c.Limits.MaxConnections != 12 {
		t.Fatalf("max_connections = %d", c.Limits.MaxConnections)
	}
	// 未在文件里出现的字段保留默认值
	if c.Limits.MaxMembersPerChannel != Default().Limits.MaxMembersPerChannel {
		t.Fatalf("max_members_per_channel = %d", c.Limits.MaxMembersPerChannel)
	}
}

func TestLoadUnknownField(t *testing.T) {
	p := writeConfig(t, `{"listen_addr":"127.0.0.1:9443","nope":1}`)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v, want unknown field error", err)
	}
}

func TestLoadInvalidPort(t *testing.T) {
	p := writeConfig(t, `{"listen_addr":"127.0.0.1:99999"}`)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "invalid port") {
		t.Fatalf("err = %v, want invalid port error", err)
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"empty listen", func(c *Config) { c.ListenAddr = "" }, "listen_addr must not be empty"},
		{"bad listen", func(c *Config) { c.ListenAddr = "9443" }, "listen_addr"},
		{"empty health", func(c *Config) { c.HealthAddr = " " }, "health_addr must not be empty"},
		{"bad ws", func(c *Config) { c.WSListenAddr = "9444" }, "ws_listen_addr"},
		{"bad ws port", func(c *Config) { c.WSListenAddr = "127.0.0.1:70000" }, "ws_listen_addr"},
		{"zero conns", func(c *Config) { c.Limits.MaxConnections = 0 }, "max_connections"},
		{"zero per-ip conns", func(c *Config) { c.Limits.MaxConnsPerIP = 0 }, "max_conns_per_ip"},
		{"zero queue", func(c *Config) { c.Limits.QueueFrames = 0 }, "queue_frames"},
		{"zero rate", func(c *Config) { c.Limits.FrameRate = 0 }, "frame_rate"},
		{"zero channel byte rate", func(c *Config) { c.Limits.ChannelByteRate = 0 }, "channel_byte_rate"},
		{"zero channel byte burst", func(c *Config) { c.Limits.ChannelByteBurst = 0 }, "channel_byte_burst"},
		{"zero idle", func(c *Config) { c.Limits.MemberIdleTimeout = 0 }, "member_idle_timeout"},
		{"zero ttl", func(c *Config) { c.Limits.ChannelTTL = 0 }, "channel_ttl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Fatal("want error for missing file")
	}
}

// TestDefaultCapacityAligned 锁定 docs/07 §8 的权威参数，防止默认值悄悄漂移。
func TestDefaultCapacityAligned(t *testing.T) {
	c := Default()
	checks := []struct {
		name string
		got  int64
		want int64
	}{
		{"queue_budget", c.Limits.QueueBudget, 256 << 20},
		{"memory_budget", c.Limits.MemoryBudget, 512 << 20},
		{"max_connections", int64(c.Limits.MaxConnections), 1000},
		{"max_conns_per_ip", int64(c.Limits.MaxConnsPerIP), 20},
		{"queue_frames", int64(c.Limits.QueueFrames), 32},
		{"queue_bytes_per_peer", c.Limits.QueueBytesPerPeer, 4 << 20},
		{"byte_rate", c.Limits.ByteRate, 5 << 20},
		{"byte_burst", c.Limits.ByteBurst, 4 << 20},
		{"egress_rate", c.Limits.EgressRate, 5 << 20},
		{"egress_burst", c.Limits.EgressBurst, 4 << 20},
		{"channel_byte_rate", c.Limits.ChannelByteRate, 20 << 20},
		{"handshake_timeout", int64(c.Limits.HandshakeTimeout), int64(10 * time.Second)},
		{"challenge_ttl", int64(c.Limits.ChallengeTTL), int64(60 * time.Second)},
	}
	for _, tc := range checks {
		if tc.got != tc.want {
			t.Fatalf("%s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
	if c.GRPC.MaxConcurrentStreams != 1 || c.GRPC.MaxRecvMsgBytes != 384<<10 {
		t.Fatalf("grpc defaults = %+v", c.GRPC)
	}
	if c.GRPC.KeepaliveTime != 60*time.Second || c.GRPC.KeepaliveTimeout != 20*time.Second ||
		c.GRPC.KeepaliveEnforcementMinTime != 20*time.Second {
		t.Fatalf("grpc keepalive defaults = %+v", c.GRPC)
	}
	if c.ReadyMinCertValidity != 7*24*time.Hour || c.ReadyMemoryHighWater != 0.9 {
		t.Fatalf("ready defaults = %v / %v", c.ReadyMinCertValidity, c.ReadyMemoryHighWater)
	}
}

// TestCapacityRules 验证 docs/05 §7 的启动硬校验。
func TestCapacityRules(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"memory too small", func(c *Config) { c.Limits.MemoryBudget = 300 << 20 }, "memory_budget"},
		{"queue above memory", func(c *Config) { c.Limits.QueueBudget = 600 << 20 }, "queue_budget"},
		{"egress burst above peer queue", func(c *Config) { c.Limits.EgressBurst = 8 << 20 }, "egress_burst"},
		{"channel rate below egress", func(c *Config) { c.Limits.ChannelByteRate = 1 << 20 }, "channel_byte_rate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
			// allow_oversubscribe 可显式绕过容量自洽校验（仅告警）。
			c.AllowOversubscribe = true
			if err := c.Validate(); err != nil {
				t.Fatalf("allow_oversubscribe should bypass capacity check: %v", err)
			}
		})
	}
}

// TestValidateTLSAndTimers 验证证书固定、重载与超时参数。
func TestValidateTLSAndTimers(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"bad pin", func(c *Config) {
			c.DevInsecure = false
			c.TLSCertFile, c.TLSKeyFile = "cert.pem", "key.pem"
			c.TLSPins = []string{"not-a-pin"}
		}, "tls_pins"},
		{"pin without tls", func(c *Config) {
			c.TLSPins = []string{strings.Repeat("ab", 32)}
		}, "tls_pins requires dev_insecure=false"},
		{"reload too frequent", func(c *Config) { c.TLSReloadInterval = 500 * time.Millisecond }, "tls_reload_interval"},
		{"zero cert validity", func(c *Config) { c.ReadyMinCertValidity = 0 }, "ready_min_cert_validity"},
		{"bad high water", func(c *Config) { c.ReadyMemoryHighWater = 0 }, "ready_memory_high_water"},
		{"zero handshake timeout", func(c *Config) { c.Limits.HandshakeTimeout = 0 }, "handshake_timeout"},
		{"zero challenge ttl", func(c *Config) { c.Limits.ChallengeTTL = 0 }, "challenge_ttl"},
		{"small recv msg", func(c *Config) { c.GRPC.MaxRecvMsgBytes = 1024 }, "max_recv_msg_bytes"},
		{"zero keepalive", func(c *Config) { c.GRPC.KeepaliveTime = 0 }, "keepalive_time"},
		{"zero queue budget", func(c *Config) { c.Limits.QueueBudget = 0 }, "queue_budget"},
		{"zero egress rate", func(c *Config) { c.Limits.EgressRate = 0 }, "egress_rate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}

	// 合法固定：dev_insecure=false + 证书路径 + 64 hex 指纹。
	c := Default()
	c.DevInsecure = false
	c.TLSCertFile, c.TLSKeyFile = "cert.pem", "key.pem"
	c.TLSPins = []string{"sha256:" + strings.Repeat("AB", 32)}
	if err := c.Validate(); err != nil {
		t.Fatalf("valid pinned config: %v", err)
	}
}

// TestLoadNewFields 验证新配置项可被 JSON 解码（未知字段仍然报错）。
func TestLoadNewFields(t *testing.T) {
	p := writeConfig(t, `{
		"listen_addr": "127.0.0.1:9443",
		"health_addr": "127.0.0.1:9090",
		"dev_insecure": false,
		"tls_cert_file": "c.pem",
		"tls_key_file": "k.pem",
		"tls_pins": ["sha256:AB:CD:EF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC"],
		"tls_reload_interval": 60000000000,
		"ready_memory_high_water": 0.8,
		"limits": {"queue_budget": 268435456, "egress_rate": 5242880, "egress_burst": 4194304},
		"grpc": {"max_recv_msg_bytes": 393216}
	}`)
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.TLSPins) != 1 || c.ReadyMemoryHighWater != 0.8 || c.TLSReloadInterval != time.Minute {
		t.Fatalf("decoded = %+v", c)
	}
	if c.Limits.QueueBudget != 256<<20 || c.Limits.EgressRate != 5<<20 {
		t.Fatalf("limits = %+v", c.Limits)
	}
	if c.GRPC.MaxRecvMsgBytes != 384<<10 || c.GRPC.MaxConcurrentStreams != 1 {
		t.Fatalf("grpc = %+v", c.GRPC)
	}
}
