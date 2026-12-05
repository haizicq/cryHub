# CryHub 客户端接口契约（bridge v1.1.0）

> 状态：**已冻结 v1.1.0（2026-12-05，在 v1.0.0 上只增）**｜适用：桌面客户端前端 ↔ Wails 绑定 ↔ 本地 mock
> 关联：`docs/01 §3`（技术栈）、`docs/03 §6`（错误码）、`docs/06`（UI 规范）、`docs/08 D8`（客户端接口决策）
> 唯一实现：`client/frontend/src/bridge/types.ts`（类型）、`errors.ts`（错误码）、`mock.ts`（内存实现）、`wails.ts`（结构适配）、`index.ts`（选择器）。
> 修改规则见 §9：**只增不改**。

## 0. 版本与边界

- `CONTRACT_VERSION = "1.1.0"`，由 `AppInfo.contractVersion` 返回；前端启动断言不一致时只在控制台告警，不阻塞。
- 过桥数据只允许：`string`、`number`、`boolean`、`null` 及其 DTO 数组/对象。
- **禁止过桥**：`channelKey`、`MasterKey`、任何私钥、`DEK`、完整密文、SQLite 行、文件内容。
- 所有 ID 用字符串：
  - `channelId`：16 字符 Crockford Base32（大写，无 `I/L/O/U`）。
  - `memberId` / `senderId`：16 hex（8 字节）。
  - `messageId` / `fileId` / `transferId`：UUID/ULID 字符串（`msgId` 用 UUIDv7）。
  - `keyId`：8 hex（4 字节）。
- 所有时间为 **Unix 毫秒 number**；未知/不适用用 `null`，不用 `undefined`。
- 方法一律返回 `Promise<T>`；失败 reject `AppError`（见 §5），禁止裸 Go error 字符串。
- 事件 payload 同样不得含 `undefined`；同一实体事件可重复（幂等），前端按 `id` 合并。

## 1. 绑定入口与构建顺序

```
client/frontend/src/bridge/
├── types.ts   # 本文 §2–§5 的 TS 类型，唯一权威
├── errors.ts  # ERROR_CODES（20 个）+ parseAppError + BridgeError
├── index.ts   # 运行时选择器：导出 bridge / bridgeMode
├── wails.ts   # 唯一接触宿主全局对象的结构适配层
└── mock.ts    # 内存 mock，实现同一 CryHubBridge
```

- 组件只 `import { bridge } from '@/bridge'`；**不得** import `bindings/`、`mock.ts` 或 `wails.ts`。
- Wails v3 生成物路径为 `client/frontend/bindings/`，由 `wails3 generate bindings` 产生，**不手改**。
- 构建顺序：`wails3 generate bindings` → `npm run build`。mock 模式不要求 Go 侧可运行。
- `wails.ts` **禁止 `import '../../bindings/...'`**：本轮磁盘上该目录不存在，静态 import 会让 `vue-tsc` 与 `vite build` 直接失败。适配层只读取宿主注入的全局对象（§7）。

选择规则（`index.ts`）：

| 条件 | 结果 |
|---|---|
| `VITE_CRYHUB_MOCK=1` 或 `window.__CRYHUB_MOCK__ === true` | 强制 mock |
| `window.__CRYHUB_BRIDGE__` 存在 | Wails 适配层 |
| 都不满足 | 内存 mock（本轮默认） |

## 2. 服务接口

```ts
export interface CryHubBridge {
  app: AppApi;
  vault: VaultApi;
  channels: ChannelApi;
  messages: MessageApi;
  transfers: TransferApi;
  relay: RelayApi;
  events: EventBus;
}

export interface AppApi {
  info(): Promise<AppInfo>;
  bootstrap(): Promise<Bootstrap>; // 首屏一次：vault + channels + relay
}

export interface VaultApi {
  status(): Promise<VaultState>;
  create(password: string): Promise<VaultState>;
  unlock(password: string): Promise<VaultState>;
  lock(): Promise<void>;
  changePassword(oldPassword: string, newPassword: string): Promise<void>;
  setAutoLock(minutes: 1 | 5 | 10 | 30): Promise<VaultState>;
}

export interface ChannelApi {
  list(): Promise<Channel[]>;
  create(name: string): Promise<Channel>;
  importInvite(invite: string): Promise<Channel>;
  leave(channelId: string): Promise<void>;
  members(channelId: string): Promise<Member[]>;
  rotateKey(channelId: string): Promise<Channel>;
  rename(channelId: string, name: string): Promise<Channel>;
  /** 1.1 增补：移除成员并强制轮换（仅 Owner）。 */
  removeMember(channelId: string, memberId: string): Promise<Channel>;
  /** 1.1 增补：计算当前成员集合的 SAS（不改变核对状态）。 */
  sas(channelId: string): Promise<ChannelSAS>;
  /** 1.1 增补：核对 SAS；不一致时返回 state=conflict 并触发 MEMBER_CONFLICT 告警。 */
  verifySas(channelId: string, code: string): Promise<ChannelSAS>;
}

export interface MessageApi {
  history(channelId: string, before: string | null, limit: number): Promise<MessagePage>;
  send(channelId: string, text: string, replyTo: string | null): Promise<Message>;
  recall(channelId: string, messageId: string): Promise<void>;
  markRead(channelId: string, messageId: string): Promise<void>;
  search(query: string, limit: number): Promise<MessageHit[]>;
}

export interface TransferApi {
  send(channelId: string, paths: string[]): Promise<Transfer[]>;
  list(channelId: string): Promise<Transfer[]>;
  accept(transferId: string): Promise<void>;
  reject(transferId: string): Promise<void>;
  cancel(transferId: string): Promise<void>;
  saveAs(transferId: string, destPath: string): Promise<string>;
}

export interface RelayApi {
  status(): Promise<RelayState>;
  reconnect(): Promise<void>;
}
```

参数约束：

- `history.limit` ∈ 1..200；`search.limit` ∈ 1..100；`send.text` ≤ 64 KiB UTF-8（服务端再校验）。
- `removeMember` 仅 Owner 可调用，不能移除自己；成功后成员立即从本地成员表删除并强制轮换。
- `sas.code` 为 6 组 4 位数字（`1234-5678-9012-3456-7890-1234`）；`verifySas` 接受空格/连字符分组，数字总数必须为 24。不一致时返回 `state="conflict"` 并触发 `MEMBER_CONFLICT`。
- `send` 返回即已入本地 outbox（`state="sending"`），**不代表送达**；送达由 `message:state` 推进。
- `saveAs` 的 `destPath` 来自系统保存对话框，返回值只用于 UI 展示，不写日志。
- 所有方法可并发调用；Go 侧串行化写，前端不得假设调用顺序。

## 3. DTO 与 Go struct 对照

Go 侧 struct 必须逐字使用下表 JSON 名（`json:"..."`），camelCase，不允许缩写漂移。
本轮（P0-2）没有 Go 实现，**该表是单侧约定**：Go 内核落地时必须按此表生成并补一次端到端校验。

| TS 类型 | Go struct（规划） | 字段 → JSON 名 |
|---|---|---|
| `AppInfo` | `AppInfo` | `version`→`version`, `contractVersion`→`contractVersion`, `platform`→`platform`, `wailsVersion`→`wailsVersion` |
| `VaultState` | `VaultState` | `state`, `autoLockMinutes`, `vaultVersion`, `lastError` |
| `Channel` | `Channel` | `id`, `name`, `role`, `keyId`, `memberCount`, `onlineCount`, `unread`, `muted`, `archived`, `relayAddr`, `lastMessage`, `createdAt`, `lastActiveAt` |
| `MessagePreview` | `MessagePreview` | `id`, `senderId`, `kind`, `text`, `ts` |
| `Member` | `Member` | `id`, `fingerprint`, `displayName`, `status`, `isSelf`, `trust`, `keyChanged`, `lastSeen` |
| `Message` | `Message` | `id`, `channelId`, `senderId`, `senderName`, `kind`, `ts`, `state`, `mine`, `text`, `file`, `replyTo`, `recalled` |
| `FileInfo` | `FileInfo` | `id`, `name`, `size`, `mime`, `blake3`, `totalChunks` |
| `MessagePage` | `MessagePage` | `items`, `nextCursor`, `hasMore` |
| `MessageHit` | `MessageHit` | `message`, `snippet` |
| `Transfer` | `Transfer` | `id`, `channelId`, `messageId`, `file`, `direction`, `state`, `bytesDone`, `bytesTotal`, `chunksDone`, `chunksTotal`, `error` |
| `RelayState` | `RelayState` | `state`, `addr`, `tlsFingerprint`, `since`, `attempt`, `nextRetryMs`, `lastError` |
| `AppError` | `AppError` | `code`, `message`, `retryable`, `retryAfterMs` |
| `Bootstrap` | `Bootstrap` | `vault`, `channels`, `relay` |
| `ChannelSAS` | `ChannelSAS` | `channelId`, `code`, `state`, `keyId`, `memberCount`, `verifiedAt` |

枚举取值：

| 类型 | 取值 |
|---|---|
| `VaultStateName` | `uninitialized` `locked` `unlocking` `unlocked` `error` |
| `ChannelRole` | `owner` `member` |
| `MemberStatus` | `online` `away` `offline` |
| `TrustState` | `tofu` `verified` `conflict` |
| `MessageState` | `received` `sending` `sent` `delivered` `failed` `recalled` `undecryptable` |
| `TransferState` | `queued` `offering` `transferring` `paused` `verifying` `done` `failed` `canceled` |
| `RelayStateName` | `disconnected` `connecting` `handshaking` `active` `backoff` |
| `SASState` | `unverified` `verified` `conflict` |

`Message.kind` 取 `docs/03 §4` 的 1..11，不在表内的 kind 由客户端丢弃并计数（不崩）。

## 4. 事件

| 事件名 | payload | 触发点 |
|---|---|---|
| `vault:state` | `VaultState` | 建库/解锁/锁定/自动锁定 |
| `channel:update` | `Channel` | 名称、未读、密钥版本、在线数变化 |
| `channel:removed` | `{ channelId, reason: "left" \| "kicked" \| "dissolved" }` | 离开/被移除/信道解散 |
| `message:new` | `Message` | 新消息入库（含自己发送的） |
| `message:state` | `{ channelId, messageId, state, error }` | 发送/送达/失败/撤回 |
| `transfer:progress` | `Transfer` | 文件传输进度（本轮 UI 不展示） |
| `relay:state` | `RelayState` | 中继连接状态机 |
| `member:presence` | `{ channelId, member }` | 上下线、公钥信任变化 |
| `error:toast` | `AppError` | 用户可感知错误 |
| `key:rotated`（可选） | `{ channelId, keyId, epoch, reason? }` | 密钥轮换成功（手动/移除成员强制/加入/定期/疑似泄露） |
| `typing:update`（可选） | `{ channelId, memberId, until }` | 输入中 |
| `read:update`（可选） | `{ channelId, memberId, messageId, ts }` | 已读回执 |
| `member:removed`（1.1） | `{ channelId, memberId, reason: "removed" }` | 成员被移除（本地成员表已删除并完成轮换） |
| `sas:state`（1.1） | `ChannelSAS` | SAS 计算/核对状态变化（verified/conflict） |

`key:rotated.reason` 取值：`0` 手动 / `1` 移除成员强制 / `2` 新成员加入 / `3` 定期 / `4` 疑似泄露。

规则：

- 只发「已提交到本地库/已进入状态机」的结果，不发中间明文或密文。
- 事件可能早于 `bootstrap()` 返回，`events.on` 必须在 `bootstrap()` 前注册。
- `error:toast` 同一 `code+message` 5 秒内去重（UI 层实现，见 `Toast.vue`）。
- 订阅函数返回解绑函数；`mock` 与宿主实现必须同语义。

## 5. 错误

```ts
export interface AppError {
  code: ErrorCode;
  message: string;      // 用户可读中文，不含密钥/文件名/密文
  retryable: boolean;   // 同一操作原地重试是否有意义
  retryAfterMs: number | null;
}
```

`ERROR_CODES` 与 `docs/03 §6` 逐条一致，共 20 个（数字码是 wire 码，字符串名是 TS/日志/UI 标识）：

| wire | code | 客户端行为 | retryable |
|---:|---|---|---|
| 1000 | `CHANNEL_INVALID` | 不重试，提示邀请无效 | false |
| 1001 | `VERIFIER_REJECT` | 不重试，提示密钥与信道不匹配 | false |
| 1002 | `MEMBER_CONFLICT` | 不重试，红色告警 | false |
| 1003 | `SESSION_REPLACED` | 不自动重连，提示「已在另一窗口登录」 | false |
| 1004 | `VERSION_UNSUPPORTED` | 不重试，提示升级 | false |
| 1005 | `IDENTITY_MISMATCH` | 不重试，记录安全事件 | false |
| 1006 | `CHANNEL_LOCKED` | 退避重试或联系 Owner 重建 | true |
| 1007 | `TOO_MANY_DEVICES` | 提示踢掉其他设备 | false |
| 2001 | `FRAME_TOO_LARGE` | 拆分或拒绝发送 | false |
| 2002 | `RATE_LIMITED` | 按 `retryAfterMs` 退避后重试 | true |
| 2003 | `QUEUE_FULL` | 断开，客户端重连 | false |
| 2004 | `CHANNEL_FULL` | 提示联系运维 | false |
| 2005 | `EMPTY_BODY` | 丢弃并计数，不断流 | false |
| 2006 | `TARGET_FORBIDDEN` | 丢弃并告警 | false |
| 3001 | `NOT_REGISTERED` | 客户端缺陷，记录并断开 | false |
| 3002 | `INTERNAL` | 退避重连 | true |
| 3003 | `ALREADY_JOINED` | 忽略或断流，记录缺陷 | false |
| 3004 | `CHALLENGE_EXPIRED` | 重新 `HelloRequest` | true |
| 3005 | `CHALLENGE_REQUIRED` | 重新握手 | true |
| 4001 | `SERVER_SHUTDOWN` | 退避重连 | true |

- Go 侧 error 的 `Error()` 必须是 JSON `AppError`；前端 `parseAppError` 统一归一化（兼容 JSON 字符串、对象、`Error`、裸字符串、`BridgeError`）。
- 无法识别时降级为 `INTERNAL` 并保留原始文案，便于支持定位。
- 本地错误（如密码错误）暂复用 `INTERNAL`：不新增码，直到本表按 §9 扩容。

## 6. mock 行为（`mock.ts`）

- 与 `CryHubBridge` 同形，组件无需感知 mock/真实差异。
- 内存态，**不写 localStorage / sessionStorage / IndexedDB**，消息明文不落盘；刷新即回到首次启动。
- ID 确定性生成（计数器派生）；延迟默认 90ms，可 `createMockBridge({ latencyMs: 0 })` 关闭。
- 失败注入：`injectFailure({ method: 'messages.send', error: { code: 'RATE_LIMITED', ... } })`，命中一次后自动移除。
- `reset()` 回到初始内存态；`snapshot()` 返回只读快照供调试/测试断言。
- mock 抛 `BridgeError`（实现 `AppError` 形状），不抛裸字符串。

## 7. Wails 适配（`wails.ts`）

宿主把生成物挂到全局对象（**这是约定，不是已实现事实**）：

```ts
window.__CRYHUB_BRIDGE__ = {
  App:      { Info(), Bootstrap() },
  Vault:    { Status(), Create(pw), Unlock(pw), Lock(), ChangePassword(o, n), SetAutoLock(m) },
  Channels: { List(), Create(name), ImportInvite(invite), Leave(id), Members(id), RotateKey(id), Rename(id, name),
              RemoveMember(id, memberId), SAS(id), VerifySAS(id, code) },
  Messages: { History(id, before, limit), Send(id, text, replyTo), Recall(id, msgId), MarkRead(id, msgId), Search(q, limit) },
  Transfers:{ Send(id, paths), List(id), Accept(tid), Reject(tid), Cancel(tid), SaveAs(tid, dest) },
  Relay:    { Status(), Reconnect() },
  Events:   <EventBus>,
};
```

适配层做三件事：

1. 命名空间/方法名兼容 `App`/`app`、`Info`/`info`；两套都找不到 → `BridgeError('INTERNAL', 'Wails 绑定缺失：<path>')`，不返回假数据。
2. 把 Go 侧 error 归一化为 `AppError`（§5）。
3. `Events` 缺失时退化为本地空事件总线并**只告警一次**：首屏可渲染，实时更新不可用。

**未验证项（不得当成已完成）**：本轮没有客户端 Go 内核，`__CRYHUB_BRIDGE__` 由谁注入、生成物是否为 PascalCase 命名空间，均未实机验证；Go 内核落地时必须补一次真实联调，并把结论写回本节。

## 8. 不变量（实现与评审共同守）

1. 组件不读 `localStorage` 保存消息；锁定后 DOM 中不留明文（`lockVault()` 清空 `messages`/`members`）。
2. `bridge` 单例在模块加载时确定，运行期不切换 mock/真实实现。
3. 事件订阅先于 `bootstrap()`；`EventBus.on` 必须幂等可解绑。
4. 任何 UI 展示的 ID 都来自 DTO 字符串，前端不自行拼接 `channelId`/`memberId`。
5. 错误只以 `AppError` 进入 UI；组件里不得出现 `catch (e) { alert(e) }` 这类裸抛。

## 9. 变更流程

- **只增不改**：新增可选字段、新增事件、新增方法 → `1.x`；删除字段、改类型、改语义 → `2.0.0`，必须同步 `docs/07 §13` 升级记录。
- 改 `ErrorCode` 集合前先改 `docs/03 §6`，再改 `errors.ts`，最后改本节表格；三处不一致视为缺陷。
- 新增方法必须在 `types.ts`、`mock.ts`、`wails.ts`、本节 §2/§7 四处同时落地，缺一处即构建/联调失败。
- **v1.1.0（2026-12-05）**：新增 `removeMember` / `sas` / `verifySas` 与 `ChannelSAS`、`member:removed`、`sas:state`；`key:rotated` 增加可选 `reason`。无字段删除/语义变更，v1.0.0 客户端按旧方法集仍可工作。
- 本节与 `types.ts` 冲突时，以 `types.ts` 为准并立刻回改本文（类型是编译期约束，文档是解释）。
