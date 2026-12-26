# CryHub 中继（web）

## 启动（同时支持 gRPC 9443 与移动端 WS 9444，局域网可访问）

在仓库根目录执行：

```bash
go run ./web/cmd/cryhub-relay -listen 0.0.0.0:9443 -ws 0.0.0.0:9444 -health 127.0.0.1:9090
```

等价写法（在 `web/` 目录下）：

```bash
go run ./cmd/cryhub-relay -listen 0.0.0.0:9443 -ws 0.0.0.0:9444 -health 127.0.0.1:9090
```

- `-listen 0.0.0.0:9443`：桌面端 gRPC 监听（`dev_insecure` 默认 `true`，为明文 h2c）。
- `-ws 0.0.0.0:9444`：移动端 WebSocket 网关（`/ws/relay`）；内置默认值即为 `0.0.0.0:9444`（支持局域网），仅本机使用可显式改为 `127.0.0.1:9444` 或置空禁用。
- `-health 127.0.0.1:9090`：健康检查 `/healthz`、`/readyz` 与 `/metrics`。
- 未使用配置文件（`-config` 为空）时采用内置默认参数：`listen_addr=0.0.0.0:9443`、`ws_listen_addr=0.0.0.0:9444`、`health_addr=127.0.0.1:9090`、`dev_insecure=true`；生产环境请配置 `tls_cert_file` / `tls_key_file` 并将 `dev_insecure` 置为 `false`（此时 9443 为 TLS gRPC、9444 为 WSS）。

就绪检查：

```bash
curl http://127.0.0.1:9090/healthz
```
