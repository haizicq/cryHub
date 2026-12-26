// cryhub-relay 是中继服务端入口：gRPC（h2c/TLS）+ /healthz /readyz /metrics + 优雅停机。
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"

	"cryhub/server/internal/config"
	"cryhub/server/internal/hub"
	"cryhub/server/internal/relay"
	"cryhub/server/internal/tlscert"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

// version 可由 -ldflags "-X main.version=1.0.0" 注入。
var version = "dev"

// deriveWSListenAddr 由 gRPC 监听地址推导移动 WS 网关地址：主机相同，端口取 gRPC 端口 + 1
// （项目默认 9443 → 9444）；无法解析时退回默认值 127.0.0.1:9444。
func deriveWSListenAddr(listenAddr string) string {
	host, portStr, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return "127.0.0.1:9444"
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port >= 65535 {
		return net.JoinHostPort(host, "9444")
	}
	return net.JoinHostPort(host, strconv.Itoa(port+1))
}

func main() {
	var configPath, listenAddr, healthAddr, wsAddr string
	flag.StringVar(&configPath, "config", "", "JSON 配置文件路径（空 = 使用默认值）")
	flag.StringVar(&listenAddr, "listen", "", "覆盖 gRPC 监听地址")
	flag.StringVar(&healthAddr, "health", "", "覆盖健康检查监听地址")
	flag.StringVar(&wsAddr, "ws", "", "覆盖 WebSocket 移动网关监听地址")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load(configPath)
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}
	if listenAddr != "" {
		cfg.ListenAddr = listenAddr
	}
	if healthAddr != "" {
		cfg.HealthAddr = healthAddr
	}
	if wsAddr != "" {
		cfg.WSListenAddr = wsAddr
	} else if configPath == "" && listenAddr != "" {
		// 未显式指定 -ws 且未使用配置文件时，让移动 WS 网关跟随 -listen 的绑定主机与相邻端口
		// （默认 9443 → 9444），避免 -listen 0.0.0.0:9443 时 WS 网关仍只绑在 127.0.0.1:9444。
		cfg.WSListenAddr = deriveWSListenAddr(cfg.ListenAddr)
	}
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}
	if cfg.AllowOversubscribe {
		logger.Warn("allow_oversubscribe=true: capacity parameters are not self-consistent; " +
			"memory/queue budgets may be exceeded under load")
	}

	if cfg.DevInsecure {
		logger.Warn("dev_insecure=true: relay serves plaintext h2c/ws without TLS; use only in trusted LAN, do not expose to public internet")
	}

	// TLS 证书：启动即校验；之后 SIGHUP 或轮询热重载（docs/05 §11）。
	var certMgr *tlscert.Manager
	if !cfg.DevInsecure {
		certMgr, err = tlscert.Load(cfg.TLSCertFile, cfg.TLSKeyFile, cfg.TLSPins)
		if err != nil {
			logger.Error("load TLS certificate failed", "err", err)
			os.Exit(1)
		}
		logger.Info("tls certificate loaded",
			"fingerprint_sha256", certMgr.Fingerprint(),
			"expires_at", certMgr.ExpiresAt().UTC().Format(time.RFC3339),
			"pinned", certMgr.Pinned())
	}

	h := hub.New(cfg.Limits, logger)
	svc := relay.New(h, logger, cfg.Limits)

	opts := []grpc.ServerOption{
		grpc.MaxConcurrentStreams(cfg.GRPC.MaxConcurrentStreams),
		grpc.MaxRecvMsgSize(cfg.GRPC.MaxRecvMsgBytes),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    cfg.GRPC.KeepaliveTime,
			Timeout: cfg.GRPC.KeepaliveTimeout,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             cfg.GRPC.KeepaliveEnforcementMinTime,
			PermitWithoutStream: false,
		}),
	}
	if certMgr != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(certMgr.TLSConfig())))
	}
	gs := grpc.NewServer(opts...)
	relay.Register(gs, svc)

	lis, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		logger.Error("listen failed", "addr", cfg.ListenAddr, "err", err)
		os.Exit(1)
	}
	logger.Warn("relay listening", "addr", cfg.ListenAddr, "ws_addr", cfg.WSListenAddr,
		"insecure", cfg.DevInsecure, "version", version)

	// WebSocket 移动网关：与 gRPC 共用同一个 hub/relay 会话状态机（relay.serve）。
	// dev_insecure 下为明文 ws://，否则用同一证书的 WSS（TLS 1.3，ALPN http/1.1）。
	wsSrv := &http.Server{Addr: cfg.WSListenAddr, Handler: svc.WSHandler()}
	wsServeErr := make(chan error, 1)
	if cfg.WSListenAddr != "" {
		wsLis, err := net.Listen("tcp", cfg.WSListenAddr)
		if err != nil {
			logger.Error("ws listen failed", "addr", cfg.WSListenAddr, "err", err)
			os.Exit(1)
		}
		if certMgr != nil {
			wsSrv.TLSConfig = wsTLSConfig(certMgr)
			logger.Warn("ws relay listening", "addr", cfg.WSListenAddr, "tls", true, "path", relay.WSPath)
			go func() {
				if err := wsSrv.ServeTLS(wsLis, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
					wsServeErr <- err
				}
			}()
		} else {
			logger.Warn("ws relay listening", "addr", cfg.WSListenAddr, "tls", false, "path", relay.WSPath)
			go func() {
				if err := wsSrv.Serve(wsLis); err != nil && !errors.Is(err, http.ErrServerClosed) {
					wsServeErr <- err
				}
			}()
		}
	} else {
		logger.Warn("ws relay disabled (ws_listen_addr empty)")
	}

	started := time.Now()
	healthSrv := &http.Server{Addr: cfg.HealthAddr, Handler: healthMux(healthOptions{
		Hub:             h,
		Cert:            certMgr,
		Version:         version,
		MinCertValidity: cfg.ReadyMinCertValidity,
		MemoryHighWater: cfg.ReadyMemoryHighWater,
		Started:         started,
	})}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health server failed", "addr", cfg.HealthAddr, "err", err)
		}
	}()

	// 空闲 peer 驱逐与信道 TTL 释放
	stopMaintenance := make(chan struct{})
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				h.Maintenance(time.Now())
			case <-stopMaintenance:
				return
			}
		}
	}()

	// 证书热重载：SIGHUP 立即重载；tls_reload_interval > 0 时轮询 mtime（ACME 场景）。
	stopReload := make(chan struct{})
	if certMgr != nil {
		go watchCertificateReload(certMgr, cfg.TLSReloadInterval, logger, stopReload)
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- gs.Serve(lis) }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		logger.Warn("shutdown signal received", "signal", sig.String())
	case err := <-serveErr:
		logger.Error("grpc serve stopped", "err", err)
	case err := <-wsServeErr:
		logger.Error("ws serve stopped", "err", err)
	}

	close(stopReload)
	close(stopMaintenance)

	// 停机前广播 SERVER_SHUTDOWN（4001），给 writer 一点时间写出
	n := h.BroadcastAll(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Error{Error: &wirepb.Error{
		Code:    wire.CodeServerShutdown,
		Message: "server shutting down",
	}}})
	logger.Warn("broadcasting shutdown", "queued_peers", n)
	time.Sleep(200 * time.Millisecond)

	// 停止 WS 网关：wsSrv.Close 只关监听与普通 HTTP 连接；已 Hijack 的 WS 连接由
	// relay.CloseWS 强制关闭（net/http 不跟踪 Hijack 后的连接）。
	if cfg.WSListenAddr != "" {
		_ = wsSrv.Close()
	}
	svc.CloseWS()

	stopped := make(chan struct{})
	go func() {
		gs.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		logger.Warn("graceful stop timeout, forcing stop")
		gs.Stop()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = healthSrv.Shutdown(ctx)
	logger.Warn("relay stopped")
}

// wsTLSConfig 返回 WSS 监听使用的 TLS 配置：复用 gRPC 同一证书与热重载（TLS 1.3），
// 但 ALPN 只声明 http/1.1（WebSocket Upgrade 需要 HTTP/1.1，不走 h2）。
func wsTLSConfig(m *tlscert.Manager) *tls.Config {
	cfg := m.TLSConfig()
	cfg.NextProtos = []string{"http/1.1"}
	return cfg
}

// watchCertificateReload 监听 SIGHUP 与（可选的）文件轮询。
// 重载失败时保留旧证书并持续告警，不影响在途连接。
func watchCertificateReload(m *tlscert.Manager, interval time.Duration, log *slog.Logger, stop <-chan struct{}) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	var tick <-chan time.Time
	if interval > 0 {
		t := time.NewTicker(interval)
		defer t.Stop()
		tick = t.C
	}

	reload := func(trigger string) {
		if err := m.Reload(); err != nil {
			log.Error("tls certificate reload failed (keeping previous certificate)", "trigger", trigger, "err", err)
			return
		}
		log.Warn("tls certificate reloaded",
			"trigger", trigger,
			"fingerprint_sha256", m.Fingerprint(),
			"expires_at", m.ExpiresAt().UTC().Format(time.RFC3339))
	}

	for {
		select {
		case <-hup:
			reload("sighup")
		case <-tick:
			changed, err := m.ReloadIfChanged()
			if err != nil {
				log.Error("tls certificate reload failed (keeping previous certificate)", "trigger", "poll", "err", err)
				continue
			}
			if changed {
				log.Warn("tls certificate reloaded",
					"trigger", "poll",
					"fingerprint_sha256", m.Fingerprint(),
					"expires_at", m.ExpiresAt().UTC().Format(time.RFC3339))
			}
		case <-stop:
			return
		}
	}
}
