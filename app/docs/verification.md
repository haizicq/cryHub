# CryHub 移动端集成验证报告（verifier）

> 日期：2026-12-19　环境：Windows，Node v24.20.0，Go 1.26.0 windows/amd64　中继：`web/` `/ws/relay`（TLS 自签开发证书）
> 结论：**通过（有条件）**。
> - `app/` type-check、vitest（12 文件 71 用例）、`build:h5` 全部通过；`dist/build/h5/index.html` 与 9 个页面 chunk 存在，无占位页。
> - `web/` `go build ./...` 与 `go test ./...` 全绿（含原有 gRPC 用例与新增 WS 网关用例）；`shared/` `go test` 亦绿。
> - 端到端联调（真实 TLS 中继 + `/ws/relay` + 两个移动端核心实例）：**79/79 项断言通过**，覆盖 建库解锁→建网络→建信道→邀请加入→群聊/单聊文本→附件收发→白名单预览/不支持格式拒绝→信道路由与成员单聊转发→个人文件夹多级目录/转存→版本检查(mock)→密文与不落盘核查→网关守卫；另 A 锁定/解锁重连 3/3 通过。
> - 验证中发现 1 个阻断缺陷 D1（非首建成员/重连被中继 1001 `VERIFIER_REJECT` 拒绝），已回派 dev-core 修复并复验通过（见 §3）。
> - D1 复验的「relay 重启（信道内存态丢失）后双端并发重连」场景发现残留竞态缺陷 **D2**（5 轮中 1 轮一端永久 `disconnected:VERIFIER_REJECT`），已记录黑板 `mobile/verify` 待 dev-core 修复；不影响主链路 79/79 与锁定/解锁重连结果（见 §2.6、§3）。
> - 未发现 dev-ui / dev-relay 需修复缺陷；存在若干已知限制（见 §4，含本机无 Android SDK/HBuilderX，APK 未实际打包）。

---

## 1. 环境与执行方式

- 临时工作目录（**所有脚本/证书/配置均在系统临时目录，未写入仓库**）：`C:\Users\Lenovo\AppData\Local\Temp\cryhub-verify5`。
- 集成源码：dev-ui 页面/组件 + dev-core D1 修复（`app/src/core/net/relaySession.ts`、`app/tests/net.test.ts`）合并复制到 `%TEMP%\cryhub-verify5\integrated`（仅复制 app 源码，`node_modules` 联接自 `app/` 的 `npm ci` 安装结果；仓库内未改源码，唯一新增文件为本报告）。
- 中继：
  - 证书：`go run ./web/cmd/cryhub-gencert -out <temp>/dev-certs`（CA + server.pem/server-key.pem，SAN：localhost/127.0.0.1/::1）。
  - 配置：`listen_addr=127.0.0.1:29443`、`health_addr=127.0.0.1:19091`、`ws_listen_addr=127.0.0.1:29444`、`dev_insecure=false`、`tls_cert_file`/`tls_key_file` 指向上证书；`go build -o <temp>/cryhub-relay.exe ./web/cmd/cryhub-relay` 后以空目录为 cwd 启动。
  - 就绪检查：`GET http://127.0.0.1:19091/readyz` → `status=ok`（listener/memory/tls_certificate 均 ok）。
- 移动端双实例：临时 Node 脚本（`%TEMP%\cryhub-verify5\e2e_fixed.ts`，经 `vite-node --config vitest.config.ts` 运行）内 `createRealBridge` × 2，各自独立的 `fake-indexeddb` `IDBFactory` 与 `dbPrefix`；WebSocket 用 Node 24 全局 WebSocket + `NODE_EXTRA_CA_CERTS=<temp>/dev-certs/ca.pem` 直连 `wss://127.0.0.1:29444/ws/relay`；Argon2 参数仅测试提速为 `1024KiB/1/1`（生产默认 `64MiB/3/2` 未改）。

---

## 2. 逐项验证证据

### 2.1 移动端工程（`app/`）

| 项 | 命令 | 结果 |
|---|---|---|
| 类型检查 | `npm run type-check`（`vue-tsc --noEmit`） | **通过**，EXIT 0，无错误（集成源码含 9 页面/组件 + D1 修复；修复前 UI 快照同样 EXIT 0） |
| 单元/集成测试 | `npx vitest run` | **12 文件 / 71 用例全部通过**（修复前 12 文件 / 68 用例；dev-core 修复新增 `tests/net.test.ts` 3 个用例） |
| H5 构建 | `npm run build:h5` | **DONE Build complete.**；`app/dist/build/h5/index.html` 存在，`assets/` 27 个文件，其中 `pages-*.js` **9 个**（launch/connect/chat/attachments/forward/search/personal/preview/settings），无占位页 |

H5 构建产物（`dist/build/h5/assets/`）包含：`pages-attachments-attachments.*.js`、`pages-chat-chat.*.js`、`pages-connect-connect.*.js`、`pages-forward-forward.*.js`、`pages-launch-launch.*.js`、`pages-personal-personal.*.js`、`pages-preview-preview.*.js`、`pages-search-search.*.js`、`pages-settings-settings.*.js`。

### 2.2 中继（`web/`、`shared/`）

| 项 | 命令 | 结果 |
|---|---|---|
| 构建 | `cd web && go build ./...` | 通过（无输出，EXIT 0） |
| 测试 | `cd web && go test ./... -count=1` | 全绿：`cmd/cryhub-relay` 0.519s、`internal/config` 0.360s、`internal/hub` 0.269s、`internal/relay` 6.138s（含原 gRPC 用例 + 新增 WS 用例）、`internal/tlscert` 1.163s |
| 共享库 | 仓库根 `go test ./shared/... -count=1` | 全绿：`shared/crypto` 1.229s、`shared/wire` 0.264s |
| 启动 | `cryhub-relay.exe -config relay.tls.json` | 日志：`relay listening addr=127.0.0.1:29443 ws_addr=127.0.0.1:29444 insecure=false`、`ws relay listening addr=127.0.0.1:29444 tls=true path=/ws/relay`；`/readyz` ok |

### 2.3 端到端联调（真实中继，79 项断言，全部 PASS，EXIT 0）

> 修复 D1 后**未使用任何协议绕过/补丁**（`WORKAROUND_D1=false`）；脚本输出 `{"failures":[],"total":79,"passed":79,"frameCount":293}`（`PASS` 行 76 + 3 个分组小节均成功）。

| 链路 | 证据（关键断言） |
|---|---|
| Vault 建库/解锁/锁定 | A：`uninitialized` → `createWithOptions` 密码+提示词 → `unlocked`（hint 回显）→ `lock` → `locked` → `unlock` → `unlocked`；B 独立实例 `createWithOptions` → `unlocked` |
| 网络与 TLS | `upsertNetwork`（`host=127.0.0.1, port=29444, insecure=false`）→ `testNetwork` **ok=true**（WSS 自签 CA 校验通过，延迟 ~13–25ms） |
| 信道与邀请 | A `channels.create`（16 位 ID，role=owner）；`exportInvite` → `cryhub://invite/...`；B `importInvite` 成功（同 ID，role=member）；B 重复导入 → `ALREADY_JOINED` |
| 握手/准入 | 双端 `relay.status().state === active`；双端 `members` 均 2 人且 `online`，`terminalType=mobile`，成员 ID 交叉一致 |
| 群聊文本 | A→B：返回 `sending`，B `message:new` 收到并写入群历史（mine=false），A 收到 Ack 后状态 `sent`；B→A 亦收到 |
| 单聊文本 | A `sendDirect` → kind=12、targetId=对端；B 收并 `dmHistory` 含该条（senderId=A）；B→A 回复亦入 `dmHistory` |
| 群聊附件 | A `sendUploads` md 附件 → OFFER `offering` → B `accept` → 双端 `done`（bytes 47/47）→ B `previewContent` kind=markdown 且含文件明文标记；附件列表 `previewable=true/openable=false` |
| 常用格式预览（收到的附件） | 批量 10 文件全部传输 done 后逐项预览：`png/jpg/jpeg/gif/bmp/webp` → kind=image 且 dataUrl 以 `data:image/<mime>;base64,` 开头；`txt`→text；`csv`→csv；`md`→markdown（内容含标记） |
| 不支持格式拒绝 | `archive.zip`：`previewContent` 拒绝，message=「该格式暂不支持在线预览」；附件列表 `previewable=false`、`previewKind=unsupported`；`openLocal` 拒绝，message 含「移动端不支持调用本地应用打开文件」（不调外部应用） |
| 转发到另一信道 | A 建第二信道并导出邀请，B 导入加入（双端 2 人在线）；A `forward(doneId, ch2, null)` → 新 transfer（新 ID、channelId=ch2）→ B accept/done → 预览 markdown 内容与原文一致 |
| 转发到成员（单聊） | A `forward(doneId, ch2, peerId)` → 新 transfer `peerId=对端` → B 收单聊 OFFER（peerId=A）→ accept/done → 预览内容一致；`attachments(ch2, A)` 归属单聊会话 |
| 单聊附件 | B `sendUploads(..., peerId)` → A 收单聊 OFFER（peerId=B）→ accept/done → 预览 text 含标记；`dmHistory` 出现文件消息 |
| 全量聊天附件 | B `allAttachments()` 返回 14 条，覆盖 ch1/ch2 且含 `conversation=direct` |
| 个人文件夹 | 三级目录 `library/projectA/archive2026`；上传 2 文件到三级目录（dirId 正确）；`plan.md` 预览 markdown 且 `encryption={atRest:encrypted,preview:memory-only}`；`report.pdf` 预览拒绝「该格式暂不支持在线预览」；`importAttachment` 聊天附件转存到目录（`sourceKind=attachment`、`sourceChannelId=ch1`、名称一致、预览内容一致）；`moveFile`+`renameFile`、`deleteFile` 生效；`moveDir` 防环（移入子孙目录拒绝「不能移动到子目录」）、移入自身拒绝；`moveDir` 到根成功；删除空目录成功；递归删除目录连同文件清零 |
| 版本检查 | `system.checkUpdate()`（mock `fetchImpl` + `VITE_CRYHUB_UPDATE_REPO=cryhub/cryhub`，**不访问外网**）：hasUpdate=true、latestVersion=`v0.2.3`、assetName=`CryHub-Mobile-0.2.3.apk`、canInstall=false（H5）、releaseUrl 指向 `/releases/tag/v0.2.3`；实际请求 URL=`https://gitee.com/api/v5/repos/cryhub/cryhub/releases/latest`；`downloadUpdate()` 在 H5 调用打开 URL=发行页（已捕获） |
| 锁定态 | B `lock` → `locked`；`messages.history` 返回空页 `{items:[],hasMore:false}`（不抛错、无数据泄露）；A `lock` → `locked` |

### 2.4 中继仅转发密文、不落盘

- **WS 帧密文核查**：脚本在 `socketFactory` 包装 `send/onmessage`，捕获 293 条 WS 二进制帧（~53 KB），按 UTF-8 解码扫描 19 个明文标记（群聊/单聊文本标记、文件名、附件内容标记、信道名、密码、提示词、昵称、个人文件名等）→ **0 命中**。
- **IndexedDB 原始扫描**（A/B 各自空间库，8 个对象仓库）：A 88 条记录、B 104 条记录，扫描同一批明文标记 → **0 命中**（消息/附件块/个人文件元数据与块均为密文）。
- **中继不落盘**：中继进程 cwd 为空目录，运行全程后目录内文件数 **0**；中继 stdout/stderr 日志（4.4 KB）扫描明文标记 **0 命中**（仅通道 ID/成员 ID 等元数据）。
- 备注：移动端元数据库中的**密码提示词按设计为明文**（≤120 字符，契约允许）；未计入明文泄漏。

### 2.5 WS 网关守卫（原始 WS 直连 `wss://127.0.0.1:29444/ws/relay`）

- 文本帧 → 关闭码 **1003**，reason=`binary protobuf messages required`。
- 空二进制帧 → 返回 Error 帧 `{code:2001, message:"frame too large"}`（与 gRPC 空帧经共享 `checkSize` 同路径；`docs/03 §15` 已注明；架构契约草稿写 2005，见 §4 差异说明）。
- >320 KiB 合法 protobuf 帧（320 KiB+200B，含未知字段填充）→ Error 帧 `{code:2001, message:"frame too large"}`。
- 384 KiB+ → 1009、每 IP 限制 1013、gRPC↔WS 同 hub 互通等由 `web/internal/relay/ws_test.go` 覆盖并通过。

### 2.6 重连复验（D1 修复路径）

- **锁定/解锁重连（diag2，3/3 PASS，EXIT 0）**：A、B 加入信道并互通文本后，A `lock` 400ms → `unlock`；A 对已存在信道自动走「1001 → 空 join_verifier」兜底握手 → `active`；B 成员表恢复 2 人在线；A 再发群聊文本，B 收到。
- **单次 relay 重启（diag3b，PASS）**：A、B 在线互通 → 杀中继并重启（hub 内存信道丢失）→ A 状态 `backoff → connecting(空) → handshaking → 1001 回退 → connecting(seed) → active`（重建信道），B 以空 `join_verifier` 直接 `active`；双端 2 人在线，A→B 文本送达。
- **relay 重启并发竞态压测（diag4，5 轮）**：4 轮 OK、**1 轮失败**（`A=disconnected:VERIFIER_REJECT`、`B=active`）——两端同时以空 verifier 遇 1001 后都回退 seed，先到者创建信道，后到者以 seed 命中已存在信道再收 1001 并因回退次数用尽而致命终止；见 §3 D2。

### 2.7 H5 构建产物浏览器冒烟（Chromium 内置浏览器，移动视口 390×844）

- 本地静态服务 `dist/build/h5`，访问 `http://127.0.0.1:18080/?mock=1`：
  - 启动页正常渲染（归墟 / 设置保险库密码 / 数据空间 / 密码 / 确认密码 / 提示词 / 昵称 / 从加密备份恢复）。
  - 填密码+提示词 → 点击「创建并进入」→ 跳转 `#/pages/connect/index`（连接与信道：网络/信道/新增网络/加入邀请/新建信道/底部 Tab）。
  - 底部 Tab 进入 `#/pages/personal/index`（个人文件：新建文件夹/上传文件/从聊天附件转存/空态）与 `#/pages/settings/index`（昵称/语言/自动锁定/修改密码/通知/密屏防护不支持说明/密文调试/数据空间/加密备份/立即锁定/版本更新/关于）。
  - 全程浏览器控制台 **0 条**错误/警告。

### 2.8 静态核查

- 移动端代码全部位于 `app/`（`src/pages` 9、`src/components` 30+、`src/core`、`src/stores`、`src/api`、`tests` 14 文件）；`web/` 仅新增移动网关相关（`internal/relay/ws.go`、`ws_test.go`、`relay.go` 流抽象抽取、`config` 的 `ws_listen_addr`、`cmd/cryhub-relay` 监听/TLS/停机、`go.mod/sum`）与 `docs/03 §15`；`proto/` 无改动。
- `app/src` 中 `console.*` 调用数 **0**；`localStorage/sessionStorage` 仅 `api/mock.ts` 注释 1 处（无实际读写）；直接 `new WebSocket/indexedDB` 仅在 `core/net/wsClient.ts`、`core/storage`、`api/bridge.ts`（及 `net/platform.ts` 注释），页面/组件零直接使用（`tests/ui/sfc-compile.test.ts` 亦静态断言）。
- 预览白名单：核心仅 `png/jpg/jpeg/gif/bmp/webp/txt/csv/md(.markdown)`；拒绝文案内核为「该格式暂不支持在线预览」，UI 层统一为「该格式暂不支持在线查看」；无明文临时文件（`cleanupPreviewCache` 恒 0）。

---

## 3. 缺陷与复验

### D1（已修复并复验通过）— 责任人 dev-core

- **现象**：非首建成员（及首建者重连）在真实中继上握手被拒：`relay:state lastError={code:"VERIFIER_REJECT", message:"hub: verifier rejected"}` → `disconnected`，中继无该成员 `peer joined`。
- **复现**：TLS 中继 + `/ws/relay`；A `channels.create` 并在线；B `channels.importInvite(inv.link)`。
- **原因**：`docs/03 §3.1` 规定 `Hello.join_verifier` 仅首建信道时提交、已存在信道必须为空（`web/internal/hub/hub.go:585-591`）；桌面端 `client/internal/relayclient/client.go:165-181` 先带 seed、遇 1001 再以空 `join_verifier` 重试；移动端 `relaySession.ts` 恒定携带 `join_verifier=seed` 且将 `VERIFIER_REJECT` 视为致命。
- **修复（dev-core，#3）**：`app/src/core/net/relaySession.ts`（`attemptWithSeed` / `verifierFallbackTried` / `initialWithSeed=!joinedOnce`；握手阶段收到 1001 时重建连接并以相反 `join_verifier` 模式重试一次，proof 恒定必填；重连对已存在信道自动置空）+ `app/tests/net.test.ts` 新增 3 个用例。
- **复验**：type-check EXIT 0；vitest 12 文件 **71** 用例全过（68→71）；§2.3 端到端 **79/79** 通过（无任何绕过）；§2.6 重连 3/3 通过。

### D2（待 dev-core 修复）— relay 重启后双端并发重连竞态 — 责任人 dev-core

- **现象**：真实 TLS 中继（`/ws/relay`）下 A、B 同信道均 `active` → 终止并立即重启中继（hub 内存信道丢失）→ A、B 同时自动重连。5 轮复现 **1 轮失败**：`A=disconnected:VERIFIER_REJECT`、`B=active`（失败端永久离线，不再重连）。
- **根因**：A、B 的 `joinedOnce=true` → 首轮均先发空 `join_verifier`；信道尚未重建，两端均收 `1001` → 各自回退为 seed；先到者（B）以 seed 创建信道成功（`created=true`）；后到者（A）以 seed 到达已存在信道 → 再收 `1001`；此时 `verifierFallbackTried=true` 且 `VERIFIER_REJECT ∈ FATAL_WIRE_CODES` → 致命终止。实际上下一步（空 verifier）即可成功。
- **期望**：仅握手阶段（未 joined）第二次 `1001` 不应永久致命：可每轮做有界交替（如最多 3 次 `空→seed→空`），或回退后再 `1001` 时按退避重连（下一轮因 `joinedOnce=true` 先发空 verifier 可成功）；`ACTIVE` 后的 `1001` 仍按致命处理。
- **复现材料**：`%TEMP%\cryhub-verify5\diag4.ts` / `diag4.out.log`（`ITER 4 :: iter4 ready=true FAIL timeout A active | A=disconnected:VERIFIER_REJECT B=active:null`，`SUMMARY ok=4/5`）。
- **状态**：已写入黑板 `mobile/verify` 待 dev-core 修复；修复后需复跑 diag4×5 + 主 E2E 79 项 + diag2。

### 观察差异（非缺陷，已记录）

- WS 空二进制帧返回 `2001 FRAME_TOO_LARGE`（而非架构契约草稿所述 2005）：与 gRPC 空帧共用 `session.checkSize` 路径，`docs/03 §15` 已明确记录，行为一致，不要求修改。
- 入站附件 DTO 的 `encryption.preview` 字段仍为桌面兼容字面值 `plaintext-temp`，实际实现为纯内存、无明文临时文件；建议后续在契约层统一为 `memory-only`（不影响功能与安全验证）。

---

## 4. 已知限制

1. **APK/App 壳未实际打包**：本机无 Android SDK / HBuilderX，仅提供 `manifest.json`（Android 权限：INTERNET / READ_EXTERNAL_STORAGE / WRITE_EXTERNAL_STORAGE / READ_MEDIA_IMAGES / POST_NOTIFICATIONS / REQUEST_INSTALL_PACKAGES；iOS 隐私说明）、`pages.json` 与 `npm run dev:app` / `build:app` 脚本；`plus.io`/`plus.downloader`/`plus.runtime.install` 原生分支需在 HBuilderX 打包后真机复核；本次仅实测 H5 构建与浏览器冒烟。
2. **RSA/加密互通测试范围**：移动端密码学与 `shared/crypto` 对齐以仓库内 Go golden 向量（`app/tests/fixtures/golden.json`，含 Argon2id/BLAKE3/HKDF/XChaCha20/Ed25519/X25519/RSA 信封/CRYR1/joinProof/verifierSeed/邀请封包）与 `protocol.test.ts`（Go wire 字节）锁定；端到端为 移动端×2 经真实中继。**未执行**「桌面 Wails 客户端 ↔ 移动端」同信道实机联调（桌面 gRPC 与 WS 移动网关共用 hub 的互通由 `web/internal/relay/ws_test.go` 的 Go 测试覆盖）。
3. **版本更新**：`checkUpdate/downloadUpdate` 使用 mock Gitee 响应 + `VITE_CRYHUB_UPDATE_REPO=cryhub/cryhub` 验证（未访问外网）；默认仓库留空时的友好报错由 `tests/update.test.ts` 覆盖。H5 不自动安装（打开发行页）；Android 下载+安装与 `.apk` 选择逻辑需真机复核。
4. **备份格式**：移动端为 `CRYHUB-BACKUP-1` 文本格式，**与桌面 `.crybak` 不互通**；导入需锁定并还原到原 spaceId（由单测覆盖）。
5. **Argon2 参数**：E2E 双实例为提速使用 `1024KiB/1/1`；生产默认 `64MiB/3/2` 未改，低端机解锁耗时需真机评估。
6. **H5 存储**：IndexedDB 随 origin 变化/清理会丢失本地库，需提示导出加密备份；2 GiB 文件与长会话内存/配额上限未在真机压测。
7. **未实现/受限项**：截屏防护 `supported=false`；邀请未生成二维码；`removeMember/rotateKey` 未广播 ROTATE/DELTA 帧（本地换钥+重连）；搜索无分页游标；H5 冒烟为 mock 模式（真实中继链路由 §2.3 核心层 E2E 覆盖，未做浏览器端全程点击自动化）。
8. **集成说明**：本次在临时目录合并 dev-ui 页面与 dev-core D1 修复后验证；仓库内未改动源码，仅新增本报告（`app/docs/verification.md`）。
