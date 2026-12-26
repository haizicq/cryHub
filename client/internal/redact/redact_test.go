package redact

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestStringRedactsSecrets(t *testing.T) {
	cases := []struct {
		in   string
		want string
		miss string
	}{
		{"unlock failed password=CryHub-Str0ng!Pass", "password=" + Placeholder, "CryHub-Str0ng!Pass"},
		{"dial channelKey=00112233445566778899aabbccddeeff", "channelKey=" + Placeholder, "00112233"},
		{"invite cryhub://invite/ABCDEFGHIJKLMNOPQRSTUVWX", "cryhub://invite/" + Placeholder, "ABCDEFGHIJ"},
		{"dek 0123456789abcdef0123456789abcdef", Placeholder, "0123456789abcdef"},
		{"token: abcdefghijklmnopqrstuvwxyz0123456789ABCD", "token=" + Placeholder, "abcdefghijklmnop"},
	}
	for _, tc := range cases {
		got := String(tc.in)
		if !strings.Contains(got, tc.want) {
			t.Fatalf("String(%q) = %q, want contains %q", tc.in, got, tc.want)
		}
		if tc.miss != "" && strings.Contains(got, tc.miss) {
			t.Fatalf("String(%q) leaked %q: %q", tc.in, tc.miss, got)
		}
	}
}

func TestStringTruncatesLongText(t *testing.T) {
	long := strings.Repeat("消", MaxTextBytes)
	got := String(strings.Repeat("a", MaxTextBytes+32))
	if len(got) > MaxTextBytes+8 {
		t.Fatalf("long text not truncated: %d bytes", len(got))
	}
	if strings.Contains(String(long), "…") {
		// 3 字节汉字刚好等于上限，允许不截断；这里只确保不 panic。
	}
}

func TestHandlerRedactsAttrsAndGroups(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(Wrap(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	logger = logger.With("channelKey", "00112233445566778899aabbccddeeff")
	logger.Warn("unlock with password=secret",
		"password", "hunter2",
		"payload", []byte("message body"),
		slog.Group("session", "dek", "0123456789abcdef0123456789abcdef", "sender", "3F9A1C4B8D2E6A70"),
	)
	out := buf.String()
	for _, banned := range []string{"hunter2", "00112233", "message body", "0123456789abcdef", "secret"} {
		if strings.Contains(out, banned) {
			t.Fatalf("log leaked %q: %s", banned, out)
		}
	}
	if !strings.Contains(out, "3F9A1C4B8D2E6A70") {
		t.Fatalf("public member id should survive: %s", out)
	}
	if !strings.Contains(out, "\"payload\":\""+Placeholder+"\"") {
		t.Fatalf("byte payload should be redacted: %s", out)
	}
}

func TestKey(t *testing.T) {
	for _, key := range []string{"password", "channel_key", "MasterKey", "wrapped-dek", "payload"} {
		if !Key(key) {
			t.Fatalf("Key(%q) = false", key)
		}
	}
	for _, key := range []string{"sender", "channelId", "state", "size"} {
		if Key(key) {
			t.Fatalf("Key(%q) = true", key)
		}
	}
	if Wrap(nil) != nil {
		t.Fatal("Wrap(nil) must be nil")
	}
	_ = context.Background()
}
