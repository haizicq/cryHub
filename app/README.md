# CryHub Mobile（归墟移动端）— 核心与工程层交付说明（#3）

> uni-app 3 + Vue 3.4 + TypeScript + Vite 5 + Pinia + Vitest。核心密码学/存储/协议/WS/传输/个人文件/更新/备份全部在 `src/core` 以纯 TS/WASM 实现，**不依赖 Wails/Go 内核**；中继走 `web/` 的 `/ws/relay` 移动网关（单条二进制 WS 消息 = 一个序列化帧，无 gRPC 5 字节前缀）。
>
> 页面/组件（`src/pages/**`、`src/components/**`、`src/styles/**`、`src/static/**`）由 **dev-ui（#4）** 负责；本文档是 #3 交付的工程骨架、API 门面、Pinia stores、i18n、utils 与页面/组件对接契约。

## 1. 快速命令（在 `app/` 下）

```bash
npm install
npm run type-check   # vue-tsc --noEmit
npm run test         # vitest run（10 个测试文件 / 56 个用例）
npm run build:h5     # 先 sync 根 manifest.json/pages.json 到 src/，再 uni build（需要 9 个页面文件存在）
npm run build:apk    # H5 构建 + android/ WebView 壳 Gradle 打包，产物 dist/installer/CryHub-Mobile-<version>.apk
npm run dev:h5       # 本地 H5 开发（VITE_CRYHUB_MOCK=1 可强制 mock 模式）
```

- `manifest.json`、`pages.json` 放在 **app 根目录**（量油宝同构）；`scripts/sync-uni-config.mjs` 在 `dev:h5`/`build:h5` 前把它们复制到 `src/` 供 `@dcloudio/vite-plugin-uni` 读取。**只改根目录两份**，`src/manifest.json`、`src/pages.json` 是生成物（已 gitignore）。
- 依赖版本：`@dcloudio/*` = `3.0.0-alpha-5040120261218001`（`uni-app-vue` 在该版本线只到 1218001）、`vue@3.4.21`、`vite@5.2.8`、`pinia@2.1.7`、`libsodium-wrappers-sumo@0.7.15`、`hash-wasm@4.12.0`、`@noble/hashes@1.8.0`、`protobufjs@7.4.0`、`vitest@2.1.9`、`vue-tsc@2.0.29`。
- **App 壳/APK**：`npm run build:apk`（需 Android SDK platform 34、JDK 17、Gradle 8.x）用 `android/` 下的原生 WebView 壳工程打包 APK，产物在 `dist/installer/CryHub-Mobile-<version>.apk`；壳工程用本机静态服务 `http://127.0.0.1:17890`（固定端口保证 IndexedDB 来源稳定；回环地址属安全上下文，IndexedDB/WASM 可用且可用 ws:// 连接局域网中继）加载 assets/www 下的 H5 资源，支持文件选择、Blob 下载保存到 `下载/CryHub`、外部链接跳系统浏览器，底部导航含聊天/连接/个人文件/设置。`manifest.json` 已预置 Android 权限（INTERNET/READ_EXTERNAL_STORAGE/WRITE_EXTERNAL_STORAGE/READ_MEDIA_IMAGES/POST_NOTIFICATIONS/REQUEST_INSTALL_PACKAGES）与 iOS 隐私说明。未使用 HBuilderX/DCloud 离线 SDK，`plus.*` 分支（自动下载安装 APK 等）在该壳中不生效，Android 版本更新走浏览器发行页。
- **H5 构建页面要求**：`pages.json` 已预留全部 9 条路由，dev-ui 必须提供对应 `src/pages/<name>/index.vue`，否则 `uni build` 会报 `pages/<name>/index not found`：
  `pages/launch/index`、`pages/connect/index`、`pages/chat/index`、`pages/attachments/index`、`pages/forward/index`、`pages/search/index`、`pages/personal/index`、`pages/preview/index`、`pages/settings/index`。

## 2. 运行模式与初始化

```ts
import { getBridge, createBridge, setBridge, resetBridge, getBridgeMode, onEvent } from '@/api';
import { setupStoreListeners, useVaultStore, useSettingsStore } from '@/stores';
```

- 模式：`real`（默认；本地加密 IndexedDB + WS 中继）与 `mock`（无中继纯内存演示/测试）。
- **中继 WS 网关地址（#86 交付）**：中继 `/ws/relay` 默认独立监听 `0.0.0.0:9444`（配置 `ws_listen_addr`，`-ws` 可覆盖，空串禁用；仅本机使用可显式改为 `127.0.0.1:9444`），不复用 gRPC 端口。开发：`ws://127.0.0.1:9444/ws/relay`；生产（`dev_insecure=false`）：`wss://<host>:9444/ws/relay`（复用 gRPC 同证书 TLS1.3，WS 侧 ALPN http/1.1）。网络配置里的 `host`/`port` 直接填 WS 网关（如 `127.0.0.1` / `9444`），`insecure=true` 生成 `ws://`、`false` 生成 `wss://`，`relayWsUrl()` 自动补 `/ws/relay`。
- 自动判定（`detectBridgeMode`）：`import.meta.env.VITE_CRYHUB_MOCK === '1'` 或 `globalThis.__CRYHUB_MOCK__ === true` 或 URL 带 `?mock=1` → mock；否则 real。也可 `createBridge('mock', options)` / `setBridge(instance, mode)`（测试或页面切换后需 `resetBridge`/刷新 Pinia）。
- `src/App.vue` 的 `onLaunch` 已自动执行：`setupStoreListeners()` → `useVaultStore().init()` → `useSettingsStore().load()`（已解锁时）。页面 `onLoad` 仍建议 `await vaultStore.init()`（幂等）或读取 store 状态。
- `setupStoreListeners()` 把 `bridge.events` 接到全部 stores（幂等），锁定/切换空间时自动清空内存中的 channels/messages/transfers/personal/preview/search 并重置 settings/relay。
- 真实模式建库/解锁使用 Argon2id（默认 64 MiB / t=3 / p=2，参数从 Vault 头读取；**生产不可调低**；`createRealBridge({argon})` 仅供单测提速）。`vault.unlock` 在 `state='unlocking'` 时界面应展示忙碌态。

## 3. Bridge API 契约（`src/api/types.ts`）

与桌面 `CryHubBridge` v2.7 同形，页面/组件只 import `@/api`（禁止直接 `uni.request` / `WebSocket` / IndexedDB / localStorage 存消息）。以下为移动端差异/增补（其余与 `client/frontend/src/bridge/types.ts` 一致）：

| 域 | 方法 | 说明 |
|---|---|---|
| `vault` | `create(password, hint)` / `createWithOptions(password, hint, {nickname, chatDir, filesDir})` | `hint` 必填（trim 非空 ≤120 字符），明文存元数据库、不参与派生，锁定可读。`createWithOptions` 返回 unlocked 状态。 |
| `vault` | `exportBackupText(): Promise<string>` | **移动端增补**：返回 `CRYHUB-BACKUP-1\n{...}` 备份文本（需解锁；内嵌 Vault 头，dump 用 `HKDF(MasterKey,"cryhub/v1/backup")` 整体加密）。 |
| `vault` | `importBackupText(password, text): Promise<VaultState>` | **移动端增补**：需锁定；成功后返回 `state='locked'`（可能切到备份的原 spaceId），提示用户重新解锁。 |
| `vault` | `exportBackup(destPath)` / `importBackup(path, password)` | 保留桌面签名；`exportBackup` 走平台下载/保存文本；`importBackup` 在移动端仅支持已 `pickFiles` 暂存的 path（H5 请直接用 `importBackupText`）。 |
| `vault` | `setupDefaults()` / `storageSettings()` / `migrateStorage()` | 移动端无文件系统目录：返回虚拟目录 `app://spaces/<id>/{data,files}`，`migrateStorage` 为 no-op + 警告文案。 |
| `vault` | `listSpaces()` / `createSpace(name)` / `switchSpace(id)` | 仅 `locked`/`uninitialized` 可调用；`createSpace` 自动切到新空间（uninitialized）；`switchSpace` 失败保持原空间。 |
| `relay` | `networks/upsertNetwork/removeNetwork/switchNetwork/testNetwork/reconnect/status` | `upsertNetwork` 允许 `id=''`（自动生成），仅校验信道 ID 格式（16 位 Crockford），允许先保存未导入信道；有信道绑定的网络不可删。`testNetwork` 用 WS 建连测连通性（5s 超时），不切换当前网络。`switchNetwork` 失败回滚原网络。 |
| `channels` | `create(name, networkId)` | 生成真实 channelKey/chat RSA（2048）；`networkId` 必须是已有网络。 |
| `channels` | `exportInvite(channelId)` / `importInvite(invite)` | 真实 `channelExportBundle`（固定软件 RSA 封包，24h 过期）；`link` = `cryhub://invite/<sealed>`，`file` = `<sealed>`（.cryhub 内容）；`network.channelId=''`。导入同信道同密钥 → `ALREADY_JOINED`，不同密钥/坏包/过期 → `CHANNEL_INVALID`。 |
| `channels` | `sas(channelId)` / `verifySas(channelId, code)` | 需会话已 active 且成员 ≥2 且成员公钥齐全；未收敛返回 `state='waiting', ready=false, code=''`，`verifySas` 抛 `SAS_NOT_READY`；不一致返回 `state='conflict'` 且发 `error:toast`（`MEMBER_CONFLICT`）。 |
| `messages` | `send(channelId, text, replyTo)` / `sendDirect(channelId, targetId, text, replyTo)` | 文本 ≤64 KiB；发送前确保 WS 已连接且**有其他成员在线**，否则 `NOT_REGISTERED`（服务端不存储）；返回消息 `state='sending'`，收到中继 Ack 后通过 `message:state` 推进 `sent`/`failed`。单聊目标须在线且公钥已同步，否则 `TARGET_OFFLINE`。 |
| `messages` | `history(channelId, before, limit)` / `dmHistory(channelId, peerId, before, limit)` | `items` 时间正序；`nextCursor` 为更早一页游标（最旧一条 id）；`hasMore`。`limit` 1..200。 |
| `messages` | `recall` / `markRead` / `search` / `searchInConversation` | 撤回仅自己消息；`search` 内存解密模糊搜索（多关键词 AND，按时间倒序，`limit` 1..100）；`searchInConversation(channelId, peerId|null, query, limit)`，`peerId=null` 搜群聊。 |
| `transfers` | `sendUploads(channelId, files, peerId?)` | **移动端增补**：`files: {name, mime?, bytes: Uint8Array}[]`；`peerId` 省略/null 群聊，16 hex 单聊。 |
| `transfers` | `send(channelId, paths)` / `sendDirect(channelId, peerId, paths)` | 桌面兼容：`paths` 来自 `system.pickFiles()` 返回的 `path`（暂存在内存）。 |
| `transfers` | `pickFiles` → 待发 → `sendUploads` | 推荐流程：`transferStore.pickFiles()`（内部 `system.pickFiles`）→ `transferStore.pendingAttachments` → `transferStore.sendPending(channelId, peerId)`。 |
| `transfers` | `forward(transferId, targetChannelId, targetPeerId?)` | **移动端增补可选 `targetPeerId`**（单聊转发；群聊传 null/省略）。仅 `state='done'` 可转发；内存解密→目标信道重加密发送（新 fileId），无明文临时文件；目标单聊成员离线 → `TARGET_OFFLINE`。 |
| `transfers` | `accept/reject/cancel/list/attachments/allAttachments/saveAs/previewContent/cleanupPreviewCache/openLocal` | `attachments(channelId, peerId|null)`、`allAttachments()` 字段同桌面；`previewContent` 仅白名单且 `state='done'`，白名单外抛 `INTERNAL` 且 message 为「该格式暂不支持在线预览」；`openLocal` 恒抛「移动端不支持调用本地应用打开文件，请使用在线预览」；`cleanupPreviewCache` 移动端无临时文件恒返回 0。 |
| `personalFiles` | 同桌面 + `uploadBytes(dirId, files)` | **移动端增补**：直接以内存字节上传（`pickAndUpload` 内部调用）；`dirs/listFiles/createDir/...` 与桌面 DTO 同形；`previewFile` 仅白名单且 ≤20 MiB，仅内存（不写临时文件）。 |
| `system` | `pickFiles()` | 返回 `PickedFile {path, name, size, bytes?, mime?}`；**移动端带内存 `bytes`**；`path` 用于 `transfers.send`/`personalFiles.uploadFiles` 的暂存映射。取消返回 `[]`。 |
| `system` | `clipboardCopy/clipboardCancel/clipboardState` | 普通 30s / 敏感 60s 自动清空（仅内容摘要未变才清）；事件 `clipboard:cleared`。 |
| `system` | `notify/notifications/setNotificationsEnabled` | 原生通知不可用降级：返回 `transport='in-app'` 并触发 `notify:show`。 |
| `system` | `screenshotProtection/setScreenshotProtection` | H5/App webview 当前 `supported=false`（不报错；文案不要写「防截屏」）。 |
| `system` | `checkUpdate()/downloadUpdate()` | Gitee Releases 最新正式版；`UpdateInfo` 字段同桌面并增补可选 `releaseUrl`（H5 手动跳转）。Android 下载 `.apk` 并 `plus.runtime.install`；H5 打开发行页/下载链接、不自动安装；未配置仓库/网络/401/404/429 映射明确错误。`update:progress` 事件给出下载/安装进度。 |
| `system` | `language/setLanguage`、`profile/setProfile/setChannelNickname`、`debugCiphertext/setDebugCiphertext` | 语言 `'zh-CN' | 'en'`；昵称 trim ≤32 且无控制字符；`setChannelNickname(channelId,'')` 清除覆盖；调试密文开启时发送/接收触发 `message:debug`（Base64 密文）。 |

**错误**：所有失败 reject `BridgeError`（实现 `AppError`：`{code, message, retryable, retryAfterMs}`）；`ERROR_CODES` 20 个线上码 + 本地 `SAS_NOT_READY` / `TARGET_OFFLINE` 与桌面 `bridge/errors.ts` 逐条一致。展示错误用 `errorText(err)`（`@/i18n`）或 `toast.pushError(err)`。

**事件**（`bridge.events` 或 `onEvent(name, handler)`）：`vault:state`、`channel:update`、`channel:removed`、`message:new`、`message:state`、`transfer:progress`、`transfer:state`、`relay:state`、`member:presence`、`error:toast`、`clipboard:cleared`、`notify:show`、`key:rotated`、`read:update`、`member:removed`、`sas:state`、`files:dropped`、`storage:changed`、`update:progress`、`message:debug`。payload 形状同 `EventMap`。

## 4. Pinia Stores 契约（`@/stores`）

每个 store 都是 setup store；**页面通过 store 操作，不直接调用 bridge 方法**（除只读工具外）。动作失败会抛出 `AppError`（可 `try/catch` 并 `toast.pushError(e)`；部分列表动作已更新 store 内 `error` 字段）。锁定/切换空间由 `setupStoreListeners` 自动清理敏感状态。

### 4.1 `useVaultStore`（`vault.ts`）
- state：`vault`（VaultState|null）、`spaces: SpaceInfo[]`、`busy`、`unlocking`、`setupDefaults`、`storageSettings`
- getters：`state`（uninitialized/locked/unlocking/unlocked/error）、`unlocked`、`locked`、`uninitialized`、`autoLockMinutes`、`passwordHint`、`spaceId`、`spaceName`
- actions：`init()`、`refresh()`、`setup()`、`create(password,hint,options?)`、`unlock(password)`、`lock()`、`changePassword(old,new)`、`setAutoLock(minutes)`、`listSpaces()`、`createSpace(name)`、`switchSpace(id)`、`exportBackup(destPath?)`、`exportBackupText()`、`importBackupText(password,text)`、`loadStorageSettings()`

### 4.2 `useSettingsStore`（`settings.ts`）
- state：`language`、`locale`（i18n ref）、`profile {nickname, channelNicknames}`、`notifications {enabled}`、`screenshot {enabled,supported}`、`debugCiphertext {enabled}`、`loaded`
- getters：`nickname`、`channelNicknames`
- actions：`load()`、`setLanguage(lang)`（同步 i18n）、`setProfile(nickname)`、`setChannelNickname(channelId,nickname)`、`setNotificationsEnabled(bool)`、`setScreenshotProtection(bool)`、`setDebugCiphertext(bool)`、`onLocked()`

### 4.3 `useRelayStore`（`relay.ts`）
- state：`relayState: RelayState`、`networks: NetworkProfile[]`、`activeNetworkId`、`testing`、`switching`、`lastTest: NetworkTestResult|null`
- getters：`connected`（`relayState.state==='active'`）、`activeNetwork`
- actions：`load()`、`refreshStatus()`、`upsertNetwork(input)`、`removeNetwork(id)`、`switchNetwork(id)`（返回 `{network, relay, channel, members}`）、`testNetwork(input)`、`reconnect()`、`clear()`

### 4.4 `useChannelStore`（`channels.ts`）
- state：`channels: Channel[]`、`membersByChannel: Record<channelId, Member[]>`、`sasByChannel: Record<channelId, ChannelSAS>`、`activeChannelId`、`loading`
- getters：`activeChannel`、`sortedChannels`
- actions：`setActiveChannel(id)`、`load()`、`create(name,networkId)`、`importInvite(invite)`、`leave(id)`、`rename(id,name)`、`rotateKey(id)`、`loadMembers(id)`、`removeMember(id,memberId)`、`loadSas(id)`、`verifySas(id,code)`、`exportInvite(id)`、`exportInviteFile(id,destPath)`、`clear()`

### 4.5 `useChatStore`（`chat.ts`）
- key 约定：`conversationKey(channelId, peerId)` = `` `${CHANNEL}:${peerId??''}` ``（导出函数）
- state：`messagesByConversation`、`cursors`、`hasMore`、`loading`、`drafts`、`replyTo`、`sending`、`activeConversation`
- getters：`activeMessages`（按时间正序）
- actions：`setActiveConversation(channelId, peerId?)`、`setDraft(channelId,peerId,text)`、`setReplyTo(channelId,peerId,msgId|null)`、`loadHistory(channelId, peerId=null, limit=50)`、`loadMore(channelId, peerId=null, limit=50)`、`send(channelId,text,replyTo?)`、`sendDirect(channelId,peerId,text,replyTo?)`、`recall(channelId,msgId)`、`markRead(channelId,msgId)`、`clear()`。`message:new` / `message:state` 由事件自动合并。

### 4.6 `useTransferStore`（`transfers.ts`）
- state：`transfersByChannel`、`attachmentsByChannel`（key=channelId，按当前 peerId 加载）、`allAttachments: GlobalAttachment[]`、`pendingAttachments: PendingAttachment[]`（`{path,name,size,mime,bytes}`）、`loading`、`uploading`、`forwarding`
- getters：`pendingTotalSize`
- actions：`load(channelId)`、`loadAttachments(channelId, peerId=null)`、`loadAllAttachments()`、`pickFiles()`（选择文件进入待发区）、`addPendingFiles(files)`、`removePending(path)`、`clearPending()`、`sendPending(channelId, peerId=null)`、`sendUploads(channelId, files, peerId=null)`、`accept(id)`、`reject(id)`、`cancel(id)`、`saveAs(id,destPath='')`、`forward(transferId,targetChannelId,targetPeerId=null)`；`transfer:progress` / `transfer:state` 自动更新。

### 4.7 `usePersonalStore`（`personal.ts`）
- state：`dirs`、`filesByDir`（key=`dirId ?? 'root'`）、`currentDirId`、`loading`、`uploading`
- getters：`currentFiles`、`rootDirs`、`currentDirs`、`breadcrumbs`
- actions：`setCurrentDir(dirId|null)`、`loadDirs()`、`loadFiles(dirId?)`、`refresh(dirId?)`、`createDir(name,parentId?)`、`renameDir`、`moveDir`、`deleteDir(dirId,recursive)`、`uploadBytes(dirId, files)`、`uploadPicked(dirId, paths)`、`pickAndUpload(dirId?)`、`renameFile`、`moveFile`、`deleteFile`、`importAttachment(transferId, dirId?)`、`clear()`

### 4.8 `usePreviewStore`（`preview.ts`）
- state：`active: {source:'transfer'|'personal', id, content} | null`、`loading`、`error: string|null`
- getters：`kind`、`isImage`、`isTextLike`、`dataUrl`、`text`、`truncated`
- actions：`openTransfer(transferId)`、`openPersonal(fileId)`、`close()`、`clear()`。失败时返回 `null` 并把可读原因写入 `error`（如「该格式暂不支持在线预览」「文件超过 20 MiB，暂不支持在线预览」）。

### 4.9 `useSearchStore`（`search.ts`）
- state：`query`、`results: MessageHit[]`、`loading`、`lastError`、`scope {channelId, peerId}|null`
- actions：`search(query, limit=50)`（全局）、`searchInConversation(channelId, peerId, query, limit=50)`、`clear()`

### 4.10 `useUpdateStore`（`update.ts`）
- state：`info: UpdateInfo|null`、`progress: UpdateProgress|null`、`checking`、`downloading`、`error: string|null`
- getters：`hasUpdate`、`releaseUrl`、`percent`
- actions：`check()`、`download()`（Android 下载+安装；H5 打开发行页）、`applyProgress(p)`（事件自动）、`reset()`

### 4.11 `useToastStore`（`toast.ts`）
- state：`items: {id, code, message, kind:'error'|'success'|'info', createdAt}[]`（同 `code+message` 5s 去重；自动 5s/3s 消失）
- actions：`push({code?,message}, kind?, durationMs?)`、`pushError(AppError)`、`success(msg)`、`info(msg)`、`remove(id)`、`clear()`

## 5. 页面 props/query 与交互契约（uni-app 路由 query，`onLoad` 读取）

> 页面间跳转统一 `uni.navigateTo` / `uni.redirectTo` / `uni.switchTab`；需要回传结果时用 store（如 `channels.activeChannelId`、`transfers.pendingAttachments`、`preview.active`），不靠 URL 回传大对象。锁定态不渲染消息 DOM。

| 页面（`pages.json` 路径） | query 参数 | 依赖 stores | 关键交互 |
|---|---|---|---|
| `pages/launch/index` | 无 | `vault`、`settings`、`toast`、`update` | `onLoad: await vault.init()`；未初始化：设密（密码+必填提示词+可选昵称 `vault.setup()` 默认值）→ `vault.create()`；锁定：解锁 `vault.unlock()`（展示 `unlocking` 忙碌态）、查看 `passwordHint`、空间列表/新建/切换（仅锁定/未初始化）、改密 `vault.changePassword`、自动锁定 `vault.setAutoLock`、导出备份 `vault.exportBackupText/exportBackup`、导入备份（先 `system.pickFiles` 拿 bytes 或粘贴文本 → `vault.importBackupText`，成功后提示重新解锁）；解锁后提供「锁定」`vault.lock()` 并进入 connect/chat。 |
| `pages/connect/index` | 无 | `relay`、`channels`、`vault`、`toast` | `await relay.load()`、`channels.load()`；网络列表/新增/编辑（`relay.upsertNetwork`，`id=''` 表示新建）/测试（`relay.testNetwork`，显示 `lastTest`）/删除 `relay.removeNetwork`/设为当前与切换 `relay.switchNetwork(id)`（成功后进入信道/展示成员）；信道列表 `channels.sortedChannels`、新建（绑定 `relay.activeNetworkId` 或选中的网络 `channels.create(name, networkId)`）、加入邀请（粘贴 `cryhub://invite/...` 或 .cryhub 文件内容 → `channels.importInvite`）、导出邀请（`channels.exportInvite` → 展示 link/file，可复制或 `channels.exportInviteFile(id, 'channel.cryhub')`）、重命名/轮换/离开、成员面板（`channels.loadMembers`，点击非自己成员可 `chatStore.setActiveConversation(channelId, peer.id)` 跳 chat?channelId=...&peerId=...；仅 owner 可 `removeMember`；SAS：`channels.loadSas` / `verifySas`，依 `state` 展示 waiting/unverified/verified/conflict）；`relay.connected` 展示连接状态与 `relay.reconnect()`。 |
| `pages/chat/index` | `channelId`（必填，16 字符）；`peerId?`（16 hex 单聊对端，缺省群聊）；`messageId?`（定位） | `chat`、`channels`、`transfers`、`preview`、`personal`、`settings`、`toast` | `onLoad` 设置 `channels.setActiveChannel(channelId)` 与 `chat.setActiveConversation(channelId, peerId??null)`；`chat.loadHistory(channelId, peerId??null)` + 上拉 `chat.loadMore`；发送 `chat.send`（群）/`chat.sendDirect`（单聊）；引用用 `chat.replyTo[convKey]`，撤回 `chat.recall`，已读 `chat.markRead`；消息状态用 i18n `chat.msgState.*`；待发附件：`transferStore.pickFiles()` → 渲染 `pendingAttachments`（可移除）→ `transferStore.sendPending(channelId, peerId??null)`；会话附件：`transferStore.loadAttachments(channelId, peerId??null)`，文件卡片操作：预览 `previewStore.openTransfer(id)` 后跳转 `preview?source=transfer&id=...` 或就地展示、转发跳 `forward?transferId=...&fromChannelId=...`、存个人文件 `personalStore.importAttachment(id, personalStore.currentDirId)`、接收方 `accept/reject/cancel`；成员入口：`channels.loadMembers(channelId)`，点击成员设置 `peerId` 重新加载单聊（自己不可点）；> 单聊需求对方在线（`member.status==='online'`），否则禁用输入提示 `TARGET_OFFLINE` 文案。 |
| `pages/attachments/index` | `channelId?`、`peerId?`、`tab=conversation|global` | `transfers`、`channels`、`preview`、`personal`、`toast` | 两个 tab：当前会话附件（`loadAttachments(channelId, peerId??null)`）与全量聊天附件（`loadAllAttachments()`，展示 `channelName/peerName/senderName/conversation`）；每项操作：预览（`previewStore.openTransfer`）、转发（带 `transferId` 跳 forward）、存入个人文件（`personalStore.importAttachment`）、保存到本地 `transfers.saveAs(id, fileName)`、接收方接受/拒绝/取消；不可预览项展示 `attachments.previewUnsupported`（`previewable=false`）且禁用预览按钮。 |
| `pages/forward/index` | `transferId?`、`messageId?`、`fromChannelId?`（若只传 messageId 可从 `allAttachments` 按 messageId 反查 transferId） | `transfers`、`channels`、`toast` | 选择目标信道 `channels.sortedChannels`（可加载 `channels.loadMembers(targetId)` 选择单聊成员 `peerId`，空=群聊）；确认 `transfers.forward(transferId, targetChannelId, targetPeerId)`；成功 `toast.success(t('forward.done'))` 并 `uni.navigateBack()`。 |
| `pages/search/index` | `channelId?`、`peerId?`（有则默认会话内搜索，否则全局） | `search`、`channels`、`chat` | 输入触发 `searchStore.search(query)` 或 `searchStore.searchInConversation(channelId, peerId ?? null, query)`；结果点击跳 `chat?channelId=...&peerId=...&messageId=...`（`peerId` 来自命中 `hit.peerId`）。 |
| `pages/personal/index` | 无 | `personal`、`preview`、`toast` | `personal.refresh()`；目录面包屑 `personal.breadcrumbs`、子目录/文件列表，进入目录 `setCurrentDir` + `loadFiles`；新建文件夹 `createDir(name,currentDirId)`、重命名/移动（`renameDir/moveDir` 目标目录选择）、删除（空目录/文件直接删；非空目录二次确认后 `deleteDir(id, true)`）；上传 `personal.pickAndUpload(currentDirId)` 或 `uploadBytes`；文件重命名/移动/删除；预览 `previewStore.openPersonal(fileId)` → 跳 `preview?source=personal&id=...` 或就地；从聊天附件转存由 attachments/chat 页面调用 `importAttachment`。 |
| `pages/preview/index` | `source=transfer|personal`、`id`（transferId/fileId）、可选 `name`（展示名提示） | `preview` | `onLoad` 调 `previewStore.openTransfer(id)` 或 `openPersonal(id)`；`kind==='image'` 用 `<image :src="dataUrl">`；`text` 原样文本；`csv` 用 `parseCsv(text)` 渲染表格（`rowTruncated/colTruncated` 提示）；`markdown` 用 `renderMarkdownSafe(text)` 渲染 HTML（必须先经其转义，禁止自行拼接未转义原文）；`truncated` 显示截断提示；`error` 显示可读原因（「该格式暂不支持在线预览」/「文件超过 20 MiB，暂不支持在线预览」/「传输尚未完成，无法预览」）；关闭/卸载 `previewStore.close()`（本实现不创建 Blob URL/临时文件，无需 revoke）。 |
| `pages/settings/index` | 可选 `channelId`（用于展示当前信道昵称覆盖） | `settings`、`vault`、`update`、`toast` | 昵称 `settings.setProfile`、按信道覆盖 `settings.setChannelNickname(channelId, nickname)`、语言切换 `settings.setLanguage`（即时 `t()` 刷新）、自动锁定 `vault.setAutoLock`、改密 `vault.changePassword`（需原密码+新密码）、备份（导出 `vault.exportBackupText` 下载/分享；导入需先锁定 → 引导到 launch 或锁定后选择文件导入）、数据空间入口、通知开关 `settings.setNotificationsEnabled`、密文调试 `settings.setDebugCiphertext`、截屏防护（`supported=false` 时禁用并说明）、版本更新：`update.check()` 展示 `info`（标题/说明/资产大小/`releaseUrl`），`update.hasUpdate && info.canInstall` 显示「下载并安装」→ `update.download()` + `update.progress` 进度条；H5 显示「打开发行页」`window.open(releaseUrl)` 或 `uni.navigateTo` 内置提示；锁定按钮 `vault.lock()`。 |

### 建议组件 props/emits 契约（dev-ui 可自由调整命名，但数据/动作保持以上语义）

| 组件 | props | emits / 交互 |
|---|---|---|
| `LockPanel` | `state: VaultState`、`busy: boolean` | `create(password, hint, nickname?)`、`unlock(password)`、`lock()` |
| `SpaceSheet` | `spaces: SpaceInfo[]`、`canManage: boolean` | `create(name)`、`switch(id)` |
| `ConnectView` | `relayState: RelayState`、`networks: NetworkProfile[]`、`activeNetworkId: string`、`channels: Channel[]` | 直接调用 relay/channels stores 或 `@upsert-network`/`@switch-network`/`@test-network`/`@create-channel`/`@import-invite`/`@export-invite` |
| `InviteDialog` | `invite: InviteExport | null`、`mode: 'export'|'import'` | `copy(link)`、`saveFile()`、`import(text)` |
| `ChannelList` | `channels: Channel[]`、`activeChannelId: string|null` | `select(channelId)`、`rename`、`leave`、`rotate`、`members(channelId)`、`export(channelId)` |
| `MemberPanel` | `members: Member[]`、`sas: ChannelSAS|null`、`canRemove: boolean` | `startDirect(memberId)`、`remove(memberId)`、`verifySas(code)`、`refreshSas()` |
| `Composer` | `placeholder?: string`、`replyTo?: string|null`、`disabled?: boolean`、`pendingCount?: number` | `send(text)`、`pickFiles()`、`sendAttachments()`、`cancelReply()`；支持 `v-model` 或 `draft` |
| `MessageList` | `messages: Message[]`、`hasMore: boolean`、`loading?: boolean`、`selfId: string` | `loadMore()`、`markRead(message)`、`recall(message)`、`reply(message)`、`preview(file)`、`forward(message)`、`accept/reject/cancel(transferId)`、`savePersonal(transferId)` |
| `MessageBubble` | `message: Message`、`selfMemberId: string`、`conversation: 'group'|'direct'` | 同上单条动作 |
| `FileCard`（消息内或附件项） | `transfer/attachment`、`previewable`、`state`、`direction` | `preview`、`forward`、`savePersonal`、`saveAs`、`accept`、`reject`、`cancel` |
| `TransferPanel` | `transfers: Transfer[]`、`attachments: Attachment[]`、`channelId`、`peerId?` | 打开预览/转发/存个人；进度用 `transfer:progress` 自动更新 |
| `AttachmentList` | `attachments: (Attachment|GlobalAttachment)[]`、`mode: 'conversation'|'global'` | `preview`、`forward`、`savePersonal`、`saveAs`、`accept`、`reject`、`cancel` |
| `ForwardSheet` | `visible: boolean`、`transferId: string`、`channels: Channel[]` | `confirm(channelId, peerId|null)`、`close()` |
| `PersonalFilesView` | `dirs`、`files`、`breadcrumbs`、`currentDirId` | 进入/新建/上传/重命名/移动/删除/预览 |
| `PreviewViewer` | `content: PreviewContent|PersonalPreview|null`、`loading`、`error` | `close()`；内部用 `utils/preview.ts` 的 `parseCsv`/`renderMarkdownSafe` |
| `SearchView` | `mode: 'global'|'conversation'`、`channelId?`、`peerId?` | `search(query)`、`openHit(hit)` |
| `SettingsView` | 无（直接用 stores） | 语言/昵称/自动锁定/改密/备份/空间/通知/更新/锁定 |
| `UpdateCard` | `info: UpdateInfo|null`、`progress: UpdateProgress|null`、`checking`、`downloading` | `check()`、`download()`、`openRelease(url)` |
| `Toast` | 无（读 `toastStore.items`） | `dismiss(id)` |

## 6. utils / i18n / 配置

- `@/utils/preview`（白名单单一实现）：`previewKindOf(name)`、`classifyPreview(name,size)` → `{kind, previewable, reason}`、`buildPreviewFromBytes(name,mime,bytes)`、`parseCsv(text)`（≤2000 行/50 列）、`renderMarkdownSafe(md)`（先 HTML 转义）、`mimeForFileName`、常量 `PREVIEW_UNSUPPORTED_MESSAGE='该格式暂不支持在线预览'`、`PREVIEW_TOO_LARGE_MESSAGE='文件超过 20 MiB，暂不支持在线预览'`。允许图片 `png/jpg/jpeg/gif/bmp/webp` 与文本 `txt/csv/md/markdown`，其余（pdf/doc/zip/mp4/exe/html/svg…）一律 `unsupported`。
- `@/i18n`：`t(key, vars?)`、`locale`、`setLocale`、`errorText(err)`；字典 `translations.zh / translations.en` 已覆盖全局导航、启动/连接/聊天/附件/转发/搜索/个人文件/预览/设置/更新/错误码。dev-ui 可继续往 `zh/en` 增补键。
- `@/config/update.ts`（唯一配置源）：`UPDATE_CONFIG { android: { repo, token }, apiBase, currentVersion }`；移动端 Android 独立一套仓库/令牌（PC 端在 `client/internal/service/update_config.go` 分别配置 Windows / macOS Intel / macOS Apple Silicon）；`android.repo` 支持 `owner/repo` 或完整链接，可用 `VITE_CRYHUB_UPDATE_ANDROID_REPO` / `VITE_CRYHUB_UPDATE_ANDROID_TOKEN` 构建注入（兼容旧变量 `VITE_CRYHUB_UPDATE_REPO` / `VITE_CRYHUB_UPDATE_TOKEN`；H5 公开仓库建议留空 token）。Gitee Release 资产选 `.apk`（优先文件名含 `cryhub`）。另提供 `@/core/update/config.ts` 兼容导出 `UPDATE_GITEE_REPO` / `UPDATE_GITEE_TOKEN`（由 `src/config/update.ts` 派生，勿双处维护）。
- `@/net/platform.ts`：平台适配器（**仅 core/api 使用**；组件不要直接 import）；H5 使用 `<input type=file>` + `<a download>`，App 壳尝试 `plus.io`/`plus.downloader`/`plus.runtime.install`；Node 测试环境安全降级。

## 7. 安全与限制说明

1. **无明文落盘**：元数据库 `cryhub-mobile-meta` 仅存空间元信息、Vault 头（密文 MasterKey）、明文密码提示词、非敏感设置（语言/昵称/自动锁定/通知开关）；每空间库 `cryhub-mobile-<spaceId>` 的 kv/messages/outbox/dedupe/transfers/personal_meta 均为 XChaCha20-Poly1305 密文记录（AAD 绑定 `cryhub/v1/store/<store>/<spaceId>/<key>`）；`blobs`/`personal_blobs` 为 DEK 重加密块密文（每个文件随机 DEK，经 BlobKey 包裹，nonce 由 fileId 派生）。测试 `tests/storage.test.ts`、`tests/preview-personal.test.ts`、`tests/transfer.test.ts` 会扫描原始 IndexedDB 断言无明文标记/文件名。
2. **锁定清理**：`vault.lock()` 先发 Leave 再关闭 WS，清零 MasterKey/storeKey/blobKey/backupKey 与身份私钥，关闭空间库，清空 channel/member/transfer/preview/pending 等内存状态；store 监听 `vault:state` 同步清理。
3. **传输**：256 KiB 明文分块；块密文 `SealWithNonce(DEK, nonce=DEK[:16]||BE64(index), aad=ChunkAAD(channel,sender,fileID,index,total))`；OFFER 用信道 RSA 私钥包 DEK（`DEKMode=1`），兼容旧 `DEKMode=0`（FileKey 包裹）；单聊 OFFER 尾部带 8B peerID 做应用层过滤；转发/转存仅内存解密再重加密，不写明文临时文件；位图续传（CtrlAccept/CtrlBitmap/CtrlRetryAll/CtrlDone/CtrlReject/CtrlCancel/CtrlBusy）。
4. **移动端限制**：不提供「解密到临时目录并用本地应用打开」（`openLocal` 明确报错）；无截屏防护可靠实现（`supported=false`）；无文件系统目录迁移；H5 刷新/不同 origin 会丢 IndexedDB（提示导出备份）；APK 安装需 HBuilderX 打包与真机复核。
5. **Mock 模式**：纯内存、刷新即清空，不持久化；用于无中继演示与单测。channelKey/聊天 RSA/邀请封包仍为真实密码学，邀请可被真实模式实例导入。
6. **版本更新配置**：`repo` 未配置时 `checkUpdate` 返回明确错误（mock 模式不抛错、视为最新）；H5 不自动安装，仅打开发行页/下载链接；Android 下载/安装进度通过 `update:progress` 推送。H5 包内 token 可被查看，公开仓库请留空。
7. **WS 兼容**：`RelaySession` 严格对齐移动网关契约（`/ws/relay`，**每条 binary WS 消息 = 恰好一个序列化帧，无 gRPC 5 字节前缀/无自定义长度头**，`binaryType='arraybuffer'`；文本消息关闭 1003；非法 protobuf 服务端 1007；单帧 ≤320 KiB（客户端发送前本地校验拒绝 2001，服务端 >320KiB 回 2001、>384KiB 关闭 1009；连接预算/每 IP 超限关闭 1013）；seq 单调递增从 1；HelloRequest→Challenge→Hello→Joined；5s RosterRequest + 25s Ping；Data Ack 10s 超时最多重发 3 次；指数退避 1/2/4…30s ±50%；SESSION_REPLACED 不重连；SERVER_SHUTDOWN 退避重连；Leave 优雅退出）。`Hello.terminal_type='mobile'`、`capabilities = 续传 bit0 | 单聊 bit3`。`encodeClientFrame` 输出直接作为一条 binary WS 消息发送，`decodeServerFrame` 直接解析收到的 binary 消息。

## 8. 测试与验证结果（#3 自测）

- `npm run type-check`：通过（无输出）。
- `npm run test`：**10 文件 / 56 用例全部通过**：
  - `crypto.test.ts`（12）：Go 生成 golden（`tests/fixtures/golden.json`，`tests/fixtures/gengolden/main.go` 可重生成）对齐 Argon2id/BLAKE3/HKDF/身份派生/channelId/keyId/verifierSeed/msgKey/fileKey/dmKey/DataAAD+签名/Hello 签名/Join proof/XChaCha 向量/SAS/DEK 包裹/块 nonce+AAD/RSA 导出包/CRYR1（含 600B 多块）/RSA 2048 生成/邀请链接与文件/信道 bundle。
  - `protocol.test.ts`（11）：protobuf 帧与 Go wire 字节级一致（HelloRequest/Data/Joined）、terminal_type/oneof/int64、空 body 2005、超大帧 2001、target 白名单 2006、TEXT/OFFER/CHUNK/END/CTRL/READ/outbox 信封。
  - `storage.test.ts`（6）：Vault 头建库/解锁/错密/篡改/AAD 绑定/改密；记录/消息/outbox/文件块密文落盘与原始库扫描；备份封包/解包/错密/篡改。
  - `preview-personal.test.ts`（3）：预览白名单矩阵、CSV/Markdown 安全渲染、个人文件目录/上传/预览/重命名/移动/递归删除/密文扫描。
  - `transfer.test.ts`（3）：Bitmap；OFFER→ACCEPT→CHUNK→END→校验→DONE 全链路、转发、单聊 peerID 过滤、拒绝/取消、位图续传、落盘无明文。
  - `net.test.ts`（7）：WS URL、握手校验（proof/Hello 签名/terminal_type/capabilities）、Data 群聊/单聊加密签名、Ack、重发（同 msg_id/密文、新 seq）、达到上限失败、指数退避重连、SESSION_REPLACED 不重连、SERVER_SHUTDOWN 重连、握手超时、文本帧 1003。
  - `real-bridge-net.test.ts`（1）：RealBridge + 仿真 WS 中继端到端：handshake、群聊发送/接收、单聊发送/接收、已读回执。
  - `real-bridge.test.ts`（4）：真实 IndexedDB 建库/网络/信道/邀请导出导入（跨实例互通）/改密/备份导出恢复/数据空间。
  - `stores.test.ts`（2）：Pinia stores × MockBridge 全链路（设密→网络/信道/SAS/邀请→群聊/单聊/搜索/撤回→附件/预览白名单拒绝/转发→个人文件→设置/剪贴板/通知/更新→锁定清理）与数据空间/toast 去重。
  - `update.test.ts`（7）：版本比较、仓库解析、APK 选择、UpdateInfo、Gitee API 成功与 401/403/404/429/网络/坏 JSON 映射。
- `npm run build:h5`：本机已验证到 uni-app 编译阶段——工程配置/依赖/WASM 解析正常，当前仅缺 dev-ui 的 9 个页面文件（`pages/<name>/index not found`）。dev-ui 页面落地后重跑即可出 H5 产物。

## 9. 已知未决项（交接）

1. **页面/组件/样式/静态资源**：#4 dev-ui 完成（9 条路由文件、`Toast` 等组件、tokens/base 样式、图标）；随后 `npm run type-check && npx vitest run && npm run build:h5` 应全绿，并补充静态核查（无 localStorage/sessionStorage 存消息、白名单外提示文案）。
2. **真机 App 壳/APK**：当前 APK 由 `app/android` WebView 壳打包（`npm run build:apk`），未在真机/模拟器启动冒烟；`plus.runtime.install` / `plus.downloader` / `plus.io` 分支需 HBuilderX 打包后真机复核（H5 路径与 Node 测试已覆盖）；真机 webview 若 WASM 加载异常需按架构风险说明切本地 wasm 入口。
3. **双端中继联调**：由 verifier 启动 `web/cmd/cryhub-relay`，使用真实 TLS/`dev_insecure` 与 `RelaySession` 建连验证（本仓库单测已用仿真中继覆盖帧与状态机；真实 Go 中继的首次握手/BeforeJoin 细节若与客户端预期有差异，以联调报错定位）。注意 `RelaySession` 在 `Hello` 中发送 `join_verifier = verifierSeed(channelKey)`，轮换密钥后使用 `joinKey`（初始密钥）派生 verifierSeed，数据密钥用新 keyId。
4. **SAS/成员移除/轮换的跨端广播**：移动端已实现本地成员表、SAS 计算与核对、`rotateKey` 本地换钥与重连；`Roster` 同步依赖中继；`removeMember`/`rotateKey` 的跨端 ROTATE/DELTA 帧未在移动端广播实现（桌面端协议细节未在本轮移动核心覆盖，若联调要求再补）。
5. **旧 `Invite`（明文 JSON 链接格式）**：核心保留 `encodeInviteLink/decodeInviteLink/marshalInviteFile/parseInviteFile`；`channels.exportInvite` 使用新版 RSA 封包 `channelExportBundle`（与桌面 Go 当前实现一致）。`importInvite` 同时接受 `cryhub://invite/<sealed>`、纯 `<sealed>` 与 .cryhub 文件内容。
6. **备份格式**：移动端使用 `CRYHUB-BACKUP-1` 自描述文本（内嵌 Vault 头 + 二次 AEAD dump），与桌面 `.crybak`（`CRYBAK01` tar 流）**不互通**；跨端迁移需另行约定。备份恢复会还原到备份原 spaceId 并创建/覆盖该空间。
