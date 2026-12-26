// /healthz、/readyz 与 /metrics 的 HTTP 入口（docs/05 §8.3、§8.1）。
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"cryhub/server/internal/hub"
	"cryhub/server/internal/tlscert"
)

// healthOptions 是健康检查需要的只读依赖；Cert 为 nil 表示 dev_insecure（无 TLS）。
type healthOptions struct {
	Hub             *hub.Hub
	Cert            *tlscert.Manager
	Version         string
	MinCertValidity time.Duration
	MemoryHighWater float64
	Started         time.Time
	Now             func() time.Time
}

type readyResponse struct {
	Status             string            `json:"status"`
	Checks             map[string]string `json:"checks"`
	Reasons            []string          `json:"reasons,omitempty"`
	Connections        int               `json:"connections"`
	MemoryBytes        int64             `json:"memory_bytes"`
	MemoryBudget       int64             `json:"memory_budget"`
	MemoryRatio        float64           `json:"memory_ratio"`
	TLSCertExpiresAt   string            `json:"tls_cert_expires_at,omitempty"`
	TLSFingerprintSHA2 string            `json:"tls_cert_fingerprint_sha256,omitempty"`
}

// healthMux 暴露 /healthz（存活）、/readyz（就绪）与 Prometheus 文本 /metrics。
// 不输出任何消息内容、密钥、channel_id 或 member_id。
func healthMux(opts healthOptions) http.Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MemoryHighWater <= 0 || opts.MemoryHighWater > 1 {
		opts.MemoryHighWater = 0.9
	}
	if opts.MinCertValidity <= 0 {
		opts.MinCertValidity = 7 * 24 * time.Hour
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		conns, peers := opts.Hub.Counts()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","connections":%d,"peers":%d,"uptime_seconds":%d,"version":%q}`,
			conns, peers, int64(opts.Now().Sub(opts.Started).Seconds()), opts.Version)
	})

	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		res := opts.evaluateReadiness()
		w.Header().Set("Content-Type", "application/json")
		code := http.StatusOK
		if res.Status != "ok" {
			code = http.StatusServiceUnavailable
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(res)
	})

	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if err := opts.Hub.WriteMetrics(w); err != nil {
			return
		}
		if opts.Cert != nil {
			// 证书到期时间戳：运维按 docs/05 §11 在过期前告警。
			fmt.Fprintf(w, "# HELP cryhub_tls_cert_expiry_timestamp_seconds TLS leaf certificate NotAfter as Unix time.\n")
			fmt.Fprintf(w, "# TYPE cryhub_tls_cert_expiry_timestamp_seconds gauge\n")
			fmt.Fprintf(w, "cryhub_tls_cert_expiry_timestamp_seconds %d\n", opts.Cert.ExpiresAt().Unix())
			fmt.Fprintf(w, "# HELP cryhub_tls_cert_pinned Whether a TLS leaf fingerprint is pinned (1) or not (0).\n")
			fmt.Fprintf(w, "# TYPE cryhub_tls_cert_pinned gauge\n")
			fmt.Fprintf(w, "cryhub_tls_cert_pinned %d\n", boolGauge(opts.Cert.Pinned()))
		}
	})
	return mux
}

// boolGauge 把布尔值转为 Prometheus 0/1。
func boolGauge(v bool) int {
	if v {
		return 1
	}
	return 0
}

// evaluateReadiness 实现 docs/05 §8.3：TLS 证书剩余有效期 > 7 天、内存 < 90%。
func (o healthOptions) evaluateReadiness() readyResponse {
	now := o.Now()
	st := o.Hub.Stats()
	limits := o.Hub.Limits()

	res := readyResponse{
		Status:       "ok",
		Checks:       map[string]string{},
		Connections:  st.Connections,
		MemoryBytes:  st.MemoryBytes,
		MemoryBudget: limits.MemoryBudget,
	}
	res.Checks["listener"] = "ok"

	// TLS：dev_insecure 下无证书，标记为跳过（不计入失败）。
	if o.Cert == nil {
		res.Checks["tls_certificate"] = "skipped:dev_insecure"
	} else if err := o.Cert.Check(now, o.MinCertValidity); err != nil {
		res.Checks["tls_certificate"] = "fail"
		res.Reasons = append(res.Reasons, err.Error())
	} else {
		res.Checks["tls_certificate"] = "ok"
		res.TLSCertExpiresAt = o.Cert.ExpiresAt().UTC().Format(time.RFC3339)
		res.TLSFingerprintSHA2 = o.Cert.Fingerprint()
	}

	// 内存：以队列字节估算 / memory_budget，超过高水位即不就绪。
	if limits.MemoryBudget > 0 {
		res.MemoryRatio = float64(st.MemoryBytes) / float64(limits.MemoryBudget)
		if res.MemoryRatio >= o.MemoryHighWater {
			res.Checks["memory"] = "fail"
			res.Reasons = append(res.Reasons, fmt.Sprintf(
				"memory %.1f%% >= high water %.1f%%", res.MemoryRatio*100, o.MemoryHighWater*100))
		} else {
			res.Checks["memory"] = "ok"
		}
	} else {
		res.Checks["memory"] = "skipped:no_budget"
	}

	if len(res.Reasons) > 0 {
		res.Status = "not_ready"
	}
	return res
}
