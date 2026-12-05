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
	if c.ListenAddr != "127.0.0.1:9443" {
		t.Fatalf("listen_addr = %q", c.ListenAddr)
	}
	if c.HealthAddr != "127.0.0.1:9090" {
		t.Fatalf("health_addr = %q", c.HealthAddr)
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
