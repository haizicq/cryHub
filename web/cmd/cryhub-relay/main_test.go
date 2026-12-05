package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"cryhub/server/internal/hub"
)

// TestHealthMuxMetrics 验证 /metrics 已接入 Prometheus 文本（docs/05 §8.1），
// 且不包含 channel_id / member_id 等元数据标签。
func TestHealthMuxMetrics(t *testing.T) {
	mux := healthMux(hub.New(hub.DefaultLimits(), nil))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 {
		t.Fatalf("/metrics status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("/metrics content-type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"cryhub_connections",
		"cryhub_peers",
		"cryhub_channels",
		"cryhub_frames_in_total",
		"cryhub_frames_out_total",
		"cryhub_dropped_slow_total",
		"cryhub_rejects_total",
		"cryhub_send_queue_frames",
		"cryhub_handshake_seconds_count",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("/metrics missing %q\n%s", want, body)
		}
	}
	for _, bad := range []string{"channel_id", "member_id"} {
		if strings.Contains(body, bad) {
			t.Fatalf("/metrics must not label %q", bad)
		}
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("/healthz = %d %q", rec.Code, rec.Body.String())
	}
}
