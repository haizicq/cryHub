# 归墟 / CryHub

中继不掌握任何秘密的团队加密消息与文件传输工具。中文产品名为“归墟”，英文产品名为“CryHub”。设计文档见 [docs/](docs/README.md)。

本仓库包含两个独立产品：

| 目录 | 产品 | 技术 |
|---|---|---|
| `web/` | 中继服务端（无持久化、只转发密文） | Go + gRPC |
| `client/` | 桌面客户端（本地全密存储） | Wails v3 + Go + Vue 3 |
| `shared/` | 双端共享的密码学、ID 与帧编解码 | Go |
| `proto/` | 唯一协议契约 `cryhub.v1.Relay` | protobuf |

## 环境

- Go 1.26（`GOTOOLCHAIN=auto` 会自动下载；本机已验证 go1.26.10 可用）
- Node.js 20+ / npm（前端；不使用 pnpm）
- Windows 10/11 + WebView2 Runtime（运行客户端）
- 代码生成工具装在仓库内 `.tools/bin`，不污染系统 PATH

## 快速开始

```powershell
# 1) 安装 proto 生成工具（一次）
powershell -ExecutionPolicy Bypass -File scripts/tools.ps1

# 2) 生成 protobuf 代码到 shared/wire/gen
powershell -ExecutionPolicy Bypass -File scripts/proto.ps1

# 3) 构建与测试
go build ./...
go test -race ./...

# 4) 启动中继（开发证书）
go run ./web/cmd/cryhub-gencert -out ./dev-certs
go run ./web/cmd/cryhub-relay -config ./web/config.dev.yaml

# 5) 客户端前端
cd client/frontend
npm install
npm run build
```

## 开发约定

- 协议改动必须同一次提交修改 `proto/cryhub/v1/relay.proto` 与 `docs/03-protocol.md`。
- 参数以 `docs/07-roadmap.md §8` 为唯一权威值。
- 实现决策与文档冲突裁决见 [docs/08-implementation-decisions.md](docs/08-implementation-decisions.md)。
- 不接受明文落盘：日志、临时文件、SQLite 敏感列均按 `docs/02`、`docs/04` 约束。

## 当前状态

实现进行中；以 `docs/verification-report.md` 的验收结论为准。

## 版本更新配置（Gitee 多环境：Android / Windows / macOS Intel / macOS Apple Silicon）

客户端通过 Gitee Releases 检查更新（每次启动自动检查一次，设置 → 关于可手动检查并下载安装）。
四个环境各自独立配置 Gitee 仓库与只读令牌，运行时自动按当前平台/芯片选择；同一个仓库也可配置给多个环境，推荐按环境拆分仓库。

### 1）移动端 Android（独立一套）
- 配置文件：`app/src/config/update.ts` → `UPDATE_CONFIG.android.repo` / `UPDATE_CONFIG.android.token`（支持 `owner/repo` 或 `https://gitee.com/owner/repo`）。
- 构建环境变量覆盖（优先级高于文件）：`VITE_CRYHUB_UPDATE_ANDROID_REPO` / `VITE_CRYHUB_UPDATE_ANDROID_TOKEN`（兼容旧变量 `VITE_CRYHUB_UPDATE_REPO` / `VITE_CRYHUB_UPDATE_TOKEN`）。
- 构建示例：`cd app` 后设置上述环境变量再执行 `npm run build:apk`。
- Gitee Release 附件：`.apk`（优先选择文件名含 `cryhub` 的包，例如 `CryHub-Mobile-0.1.1.apk`）。

### 2）PC 端（Windows / macOS Intel / macOS Apple Silicon）
- 配置文件：`client/internal/service/update_config.go`：
  - Windows（amd64）：`UpdateWindowsRepo` / `UpdateWindowsToken`（旧 `UpdateGiteeRepo` / `UpdateGiteeToken` 作为 Windows 兼容回退）
  - macOS Intel（x86_64/amd64）：`UpdateMacIntelRepo` / `UpdateMacIntelToken`
  - macOS Apple Silicon（arm64 / M 系列）：`UpdateMacARMRepo` / `UpdateMacARMToken`
- 也可构建时用 `-ldflags` 分别注入（示例）：

```bash
# Windows
go build -ldflags "-X cryhub/client/internal/service.UpdateWindowsRepo=owner/win-repo -X cryhub/client/internal/service.UpdateWindowsToken=xxx" ...
# macOS Intel
GOOS=darwin GOARCH=amd64 go build -ldflags "-X cryhub/client/internal/service.UpdateMacIntelRepo=owner/mac-intel-repo -X cryhub/client/internal/service.UpdateMacIntelToken=xxx" ...
# macOS Apple Silicon
GOOS=darwin GOARCH=arm64 go build -ldflags "-X cryhub/client/internal/service.UpdateMacARMRepo=owner/mac-arm-repo -X cryhub/client/internal/service.UpdateMacARMToken=xxx" ...
```

- 运行时按 `runtime.GOOS/runtime.GOARCH` 自动选择对应仓库与令牌：
  - Windows：下载 `.exe` 安装包（优先含 `Setup`）并静默安装/沿用原安装目录升级；
  - macOS Intel：从 Intel 仓库/附件选择 `.dmg` > `.pkg` > `.zip`（排除 arm64/aarch64/apple 等 ARM 包名；优先含 `x64/amd64/x86_64/intel`）；
  - macOS Apple Silicon：从 ARM 仓库/附件选择 `.dmg` > `.pkg` > `.zip`（排除 x64/intel 包名；优先含 `arm64/aarch64/apple-silicon`）；
  - macOS 下载完成后用系统 `open` 打开安装介质。
- Gitee Release Tag 使用版本号（如 `v0.1.1`）；附件命名示例：`CryHub-Setup-0.1.1.exe`、`CryHub-0.1.1-macos-x64.dmg`、`CryHub-0.1.1-macos-arm64.dmg`。若每个芯片用独立仓库，附件可用通用名如 `CryHub-0.1.1.dmg`（仍会排除明显属于另一架构的包名）。

### 3）Gitee 令牌与发行版约定
- 令牌在 Gitee「设置 → 私人令牌」生成，具备仓库只读权限即可；公开仓库可留空。令牌只在后端/构建期使用，不会下发到前端、不会写日志。
- 先在 Gitee 仓库创建「发行版（Release）」，Tag 写版本号并上传对应平台附件；未找到正式版本/附件缺失会提示明确错误。
