// cryhub-relay 是中继服务端入口：h2c gRPC + /healthz + 优雅停机。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"cryhub/server/internal/config"
	"cryhub/server/internal/hub"
	"cryhub/server/internal/relay"
	"cryhub/shared/wire"
	wirepb "cryhub/shared/wire/gen"
)

func main() {
	var configPath, listenAddr, healthAddr string
	flag.StringVar(&configPath, "config", "", "JSON 配置文件路径（空 = 使用默认值）")
	flag.StringVar(&listenAddr, "listen", "", "覆盖 gRPC 监听地址")
	flag.StringVar(&healthAddr, "health", "", "覆盖 /healthz 监听地址")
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
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid config", "err", err)
		os.Exit(1)
	}

	if cfg.DevInsecure {
		logger.Warn("dev_insecure=true: relay serves plaintext h2c without TLS; bind to loopback only")
	}

	h := hub.New(cfg.Limits, logger)
	svc := relay.New(h, logger, cfg.Limits)

	var opts []grpc.ServerOption
	if !cfg.DevInsecure {
		creds, err := credentials.NewServerTLSFromFile(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			logger.Error("load TLS credentials failed", "err", err)
			os.Exit(1)
		}
		opts = append(opts, grpc.Creds(creds))
	}
	gs := grpc.NewServer(opts...)
	relay.Register(gs, svc)

	lis, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		logger.Error("listen failed", "addr", cfg.ListenAddr, "err", err)
		os.Exit(1)
	}
	logger.Warn("relay listening", "addr", cfg.ListenAddr, "insecure", cfg.DevInsecure)

	healthSrv := &http.Server{Addr: cfg.HealthAddr, Handler: healthMux(h)}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health server failed", "addr", cfg.HealthAddr, "err", err)
		}
	}()

	// 空闲 peer 驱逐与信道 TTL 释放
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for range t.C {
			h.Maintenance(time.Now())
		}
	}()

	serveErr := make(chan error, 1)
	go func() { serveErr <- gs.Serve(lis) }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		logger.Warn("shutdown signal received", "signal", sig.String())
	case err := <-serveErr:
		logger.Error("grpc serve stopped", "err", err)
	}

	// 停机前广播 SERVER_SHUTDOWN（4001），给 writer 一点时间写出
	n := h.BroadcastAll(&wirepb.ServerFrame{Body: &wirepb.ServerFrame_Error{Error: &wirepb.Error{
		Code:    wire.CodeServerShutdown,
		Message: "server shutting down",
	}}})
	logger.Warn("broadcasting shutdown", "queued_peers", n)
	time.Sleep(200 * time.Millisecond)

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

// healthMux 暴露 /healthz 与 Prometheus 文本格式的 /metrics（不含内容/密钥/文件名）。
func healthMux(h *hub.Hub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		conns, _ := h.Counts()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok","connections":%d}`, conns)
	})
	mux.HandleFunc("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if err := h.WriteMetrics(w); err != nil {
			slog.Default().Warn("write metrics failed", "err", err)
		}
	})
	return mux
}
