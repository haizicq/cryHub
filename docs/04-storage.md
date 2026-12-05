# CryHub 本地存储设计

> 关联：[密码学](02-crypto.md) · [协议](03-protocol.md) · [架构](01-architecture.md)

## 1. 目标

- 客户端磁盘上**不存在任何明文业务数据**：消息正文、文件名、信道名、备注、草稿全部加密。
- 库结构可迁移、可备份、可校验；崩溃后能自愈。
- 元数据泄露范围明确可知（见 §9），不假装"全密无痕"。

## 2. 目录布局

```
%APPDATA%/CryHub/            (Windows)
~/.config/CryHub/            (Linux)
~/Library/Application Support/CryHub/  (macOS)
└── vaults/
    └── <vaultID>/           # vaultID = 16 字符随机，非身份标识
        ├── vault.head       # 明文头（参数 + 包裹后的 MasterKey）
        ├── store.db         # SQLite，字段级加密
        ├── store.db-wal
        ├── store.db-shm
        ├── files/
        │   ├── ab/abcdef....bin   # 两级分片（前 2 字符），避免单目录过多文件
        │   └── ...
        ├── previews/        # 可选：加密缩略图缓存（同样 AEAD）
        └── backups/
            └── 2026-12-05.crybak  # 手动导出
```

- 库名、信道名、即使用户可见的标识都不进入路径，避免文件名泄露。
- 所有文件权限：Windows 依赖用户 ACL；Linux/macOS `0600`/`0700`。
- 客户端启动时检查 `vault.head` 与 `store.db` 是否存在且配套；不一致进入恢复向导。

## 3. 加密层

### 3.1 字段格式

每个敏感列的存储格式统一为：

```
nonce(24B) || ciphertext(明文 + 16B tag)
```

- 密钥：表级派生 `tableKey = HKDF(StoreKey, "cryhub/v1/store/" + tableName)`（缓存于内存）。
- AAD：`"cryhub/v1/store" || tableName || 0x00 || rowKey`，`rowKey` 为该行的稳定主键（如 `channelID+msgID` 的原始字节）。
- 目的：把密文从 A 行搬到 B 行会解密失败，防止"行替换攻击"或数据库被手工篡改后误导 UI。

### 3.2 明文列（有意为之）

| 列 | 原因 | 泄露 |
|---|---|---|
| `channels.channel_id` | 唯一约束、索引、路由 | 信道标识（高熵） |
| `channels.key_id` | 索引当前密钥版本 | 轮换次数 |
| `messages.ts`、`messages.kind` | 排序、分页、图标 | 时间与类型 |
| `messages.sender_id` | 聚合、搜索过滤 | 成员指纹 |
| `files.size`、`files.chunks`、`files.state` | 进度、断点续传 | 文件规模 |
| `files.bitmap` | 断点续传位图 | 块数量 |
| `members.pub_ed` / `pub_x` | TOFU 比对、验签 | 公钥（公开信息） |
| `audit.event`、`audit.ts` | 本地审计 | 事件类型 |

其余全部加密，包括：信道名、成员别名、消息正文、引用、文件名、MIME、草稿、设置中的敏感项、SA 备注。

## 4. 表结构

持久性边界（必须写进用户可见文档）：`synchronous=NORMAL` 下断电可能丢失最近几条消息，但库不损坏；关键状态（outbox 删除、`files.state=1`）单独用 `synchronous=FULL` 提交。`secure_delete=OFF` 意味着删除是逻辑删除，内容可能残留在空闲页；退出信道/销毁库时 `VACUUM` 重建，并明确告知 SSD 上仍不可靠。

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA secure_delete = OFF;       -- 默认 OFF：ON 每次 DELETE 零填充，10 万条库上出现百毫秒卡顿
PRAGMA auto_vacuum = INCREMENTAL;
PRAGMA user_version = 1;

-- 库级元信息（值加密）
CREATE TABLE meta (
  key   TEXT PRIMARY KEY,
  value BLOB NOT NULL
);

CREATE TABLE channels (
  id             INTEGER PRIMARY KEY,
  channel_id     TEXT    NOT NULL UNIQUE,      -- 16 字符
  name_ct        BLOB    NOT NULL,
  role           INTEGER NOT NULL DEFAULT 0,   -- 0 member / 1 owner
  key_id         INTEGER NOT NULL,             -- 当前密钥版本（4B 值）
  created_at     INTEGER NOT NULL,             -- 秒
  last_active_at INTEGER NOT NULL,
  muted          INTEGER NOT NULL DEFAULT 0,
  archived       INTEGER NOT NULL DEFAULT 0,
  unread         INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE channel_keys (
  channel_pk INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  key_id     INTEGER NOT NULL,
  key_ct     BLOB    NOT NULL,                 -- 32B 密钥密文
  created_at INTEGER NOT NULL,
  retired_at INTEGER,
  PRIMARY KEY (channel_pk, key_id)
);

CREATE TABLE members (
  channel_pk  INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  member_id   TEXT    NOT NULL,                -- hex(8B)
  pub_ed      BLOB    NOT NULL,
  pub_x       BLOB,
  alias_ct    BLOB,
  trust       INTEGER NOT NULL DEFAULT 0,      -- 0 TOFU / 1 已核对 / 2 公钥冲突
  status      INTEGER NOT NULL DEFAULT 0,      -- 0 离线 / 1 在线 / 2 离开
  first_seen  INTEGER NOT NULL,
  last_seen   INTEGER,
  PRIMARY KEY (channel_pk, member_id)
);

CREATE TABLE messages (
  id         INTEGER PRIMARY KEY,
  channel_pk INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  msg_id     BLOB    NOT NULL,                 -- 16B
  sender_id  TEXT    NOT NULL,
  key_id     INTEGER NOT NULL,
  kind       INTEGER NOT NULL,
  ts         INTEGER NOT NULL,                 -- 毫秒
  body_ct    BLOB    NOT NULL,                 -- 正文/载荷密文
  meta_ct    BLOB,                             -- 引用、撤回标记、@列表
  state      INTEGER NOT NULL DEFAULT 0,       -- 0 已收 / 1 发送中 / 2 已送达 / 3 失败 / 4 已撤回
  UNIQUE (channel_pk, msg_id)
);
CREATE INDEX idx_messages_ts ON messages (channel_pk, ts DESC, id DESC);
CREATE INDEX idx_messages_state ON messages (state, ts);

CREATE TABLE files (
  id         INTEGER PRIMARY KEY,
  file_id    BLOB    NOT NULL,                 -- 16B
  sender_id  TEXT    NOT NULL,                -- 区分同 fileID 的不同发送者
  channel_pk INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  blob_path  TEXT    NOT NULL,
  size       INTEGER NOT NULL,
  chunks     INTEGER NOT NULL,
  bitmap     BLOB    NOT NULL,                 -- 已收块位图
  state      INTEGER NOT NULL,                 -- 0 接收中 / 1 完成 / 2 发送中 / 3 失败 / 4 取消
  dir        INTEGER NOT NULL,                 -- 0 收 / 1 发
  name_ct    BLOB    NOT NULL,
  mime_ct    BLOB,
  blake3     BLOB,
  created_at INTEGER NOT NULL,
  UNIQUE (sender_id, file_id)
);
CREATE INDEX idx_files_channel ON files (channel_pk, created_at DESC);

CREATE TABLE outbox (
  id         INTEGER PRIMARY KEY,
  channel_pk INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  payload    BLOB    NOT NULL,                 -- 已用信道密钥加密的载荷（不含 ts/sig）
  kind       INTEGER NOT NULL,
  display_ts INTEGER NOT NULL,                 -- 展示时间，取 UUIDv7 内嵌时间
  attempts   INTEGER NOT NULL DEFAULT 0,
  next_try_at INTEGER NOT NULL
);
CREATE INDEX idx_outbox_next ON outbox (next_try_at);

CREATE TABLE audit (
  id        INTEGER PRIMARY KEY,
  ts        INTEGER NOT NULL,
  event     INTEGER NOT NULL,                  -- 1 解锁失败 2 验签失败 3 公钥变更 ...
  detail_ct BLOB
);

CREATE TABLE settings (
  k TEXT PRIMARY KEY,
  v BLOB NOT NULL
);
```

## 5. blob 文件格式

与 [密码学 §8.1](02-crypto.md#81-blob-格式本地与传输一致) 一致，落盘时头部 `wrappedDEK` 用 `BlobKey` 包裹，传输时用信道 `fileKey` 包裹。两者结构相同，仅包裹密钥不同，便于"接收即落盘"时只重写头部。

写入顺序（防“位图已记、数据未落”导致静默损坏）：

1. 收到 OFFER 后先插入 `files` 行（`state=0`、bitmap 全零），否则 `.part` 无主。
2. 逐块写入 `files/xx/<fileID>.bin.part`。
3. 每 16 块或 4 MiB 批量 `fsync(blob)`，**成功后才** 更新 `files.bitmap`。
4. 全部到齐 + BLAKE3 校验通过 → `fsync(blob)` → `rename` 为 `.bin` → `fsync(dir)` → DB `state=1`。
5. 崩溃残留 `.part`：以 `bitmap` 为唯一真源，启动时截断到“已收块数 × chunkSize”后续传；位图丢失则重传。

## 6. 事务与并发

- **单写者**：所有写操作投递到一个串行队列（channel + 单 goroutine），避免 SQLite `database is locked`。
- 批量：每 16 ms 或 64 条提交一次事务；UI 先乐观更新。
- 读：允许并发，使用 `sql.DB` 连接池（`MaxOpenConns=4`，读多写少）。
- 完整性：启动执行 `PRAGMA quick_check`；失败时提示从备份恢复，不自动删库。
- 关闭：先停写队列 → 落盘 → `PRAGMA wal_checkpoint(TRUNCATE)` → 关闭连接 → 销毁密钥。

## 7. 迁移

- 版本号以 SQLite 内置 `PRAGMA user_version` 为准（当前 `1`）；`meta` 表只存业务配置，不再重复存版本。
- 迁移脚本内嵌于二进制（`migrations/001_init.sql`、`002_xxx.sql`），按版本顺序执行，包在单事务里。
- 迁移前用 `VACUUM INTO 'backups/pre-migrate-<ver>.db'` 生成在线一致快照（**禁止**直接复制 WAL 模式下的主库文件，否则会丢未 checkpoint 的页）。
- 迁移在单事务内执行并更新 `PRAGMA user_version`；失败则用快照原子替换回滚。迁移脚本禁止修改 `journal_mode`/`auto_vacuum`，此类变更走“新建库 + 导出导入”重建流程。
- 加密列格式变更必须写迁移，并在 `docs/07-roadmap.md` 的"格式变更记录"中登记。

## 8. 备份与恢复

| 形式 | 内容 | 加密 | 用途 |
|---|---|---|---|
| 目录冷备 | 整个 `vaults/<id>/` | 已密 | 手动复制（需先锁定） |
| 导出包 `.crybak` | `vault.head + meta + store.db + files/` 打包 | 分段 STREAM AEAD（`BackupKey`） | 迁移设备 |
| 明文导出（单条） | 用户主动"另存为" | 无 | 用户自担风险，二次确认 |

`.crybak` 头：`magic "CRYBAK01" || version(2) || chunkSize(4) || totalChunks(8) || fileNonce(16) || createdAt(8)`；正文为**分段 STREAM AEAD**：每段 4 MiB，`nonce = fileNonce || counter_be(8)`，AAD 含段序号与总段数，末段附 HMAC-SHA256 收尾。禁止“单次 AEAD 包住整包”（50 GiB 会直接 OOM）。
`BackupKey = HKDF(MasterKey, "cryhub/v1/backup")`；payload **必须包含 `vault.head`**——否则 MasterKey 无从解出，备份永久不可恢复（这是 v0.1 的真实缺陷）。payload 内已是密文的 blob 不再 zstd（无收益、耗 CPU），仅 `store.db` 压缩。
导入流程：选文件 → 输密码 → 用 `vault.head` 的 KDF 参数解出 MasterKey → 流式解包到同盘临时目录 → 校验（`quick_check` + 抽样 BLAKE3）→ 原子替换 → 提示重启。恢复后沿用原 `vaultID` 与身份密钥（多设备同身份风险见 07 §12 D1）。

## 9. 元数据泄露清单（如实列出）

拿到磁盘镜像的攻击者在不破解密码的前提下可知：

| 泄露项 | 精度 | 可推断 |
|---|---|---|
| Vault 数量、创建时间 | 秒 | 使用设备数量与时间 |
| 信道数量、channelID | 16 字符 | 参与了多少团队（不知道名称） |
| 消息条数、时间戳、发送者指纹、类型 | 毫秒 | 通信频率、活跃时段、谁在说话 |
| 消息密文长度 | 字节 | 大致内容规模（可配合填充缓解） |
| 文件数量、大小、块数、状态 | 字节 | 传输了多大文件 |
| 成员公钥 | 32B | 成员数量与身份关联（公钥本身随机） |
| 本地审计事件类型 | 枚举 | 是否有过验签失败/密码错误 |

不泄露：消息内容、文件名、MIME、信道名、成员别名、草稿、密钥、密码。

增强项（P2）：时间戳桶化（按 5 分钟对齐）、消息定长填充、信道名长度归一。

## 10. 搜索

- 不建明文倒排索引（否则等于把内容写回磁盘）。
- 实现：解锁状态下按信道加载最近 N 条（默认 5 000）到内存，做子串/分词匹配；用户可限定时间范围扩大扫描。
- 大库（> 10 万条）走分页流式解密 + 提前终止，UI 显示进度图标。
- 内存中的明文索引不持久化，锁定时随缓存一起清空。

## 11. 清理与"删除"

| 操作 | 行为 | 说明 |
|---|---|---|
| 删除单条消息 | 删除行 + `secure_delete` 覆写页 | SSD 上不保证物理擦除 |
| 清空信道 | 删除消息/文件行 + 删除 blob 文件 | 同上 |
| 退出信道 | 删除该信道所有数据 + 密钥 | 不可恢复，二次确认 |
| 销毁 Vault | 删除整个目录（先锁库） | 提示"备份是唯一恢复途径" |
| 崩溃残留 | 启动扫描 `.part`、孤立 blob | 无法关联的 blob 移入 `orphan/` 保留 7 天 |

文档明确：**软件层无法保证 SSD 物理擦除**，敏感场景建议全盘加密（BitLocker/LUKS/FileVault）。

## 12. 性能与容量

| 项 | 目标 | 手段 |
|---|---|---|
| 单条消息写入 | ≤ 5 ms | WAL + 批量事务 |
| 打开 10 万条信道列表 | ≤ 150 ms | 索引 + 分页 |
| 1 GiB 文件落盘 | ≥ 150 MiB/s | 256 KiB 块 + 4 并发 + 直写 |
| 库体积 | 消息 ~1.3× 明文 | AEAD 开销 16B + nonce 24B + 头 |
| 上限 | 单库建议 ≤ 20 万条消息 / 50 GiB blob | 超出提示归档 |

## 13. 一致性检查

启动与每次解锁后执行轻量检查：

1. `store.db` 中 `files` 行对应的 blob 是否存在、大小是否符合 `chunks × 块大小 + 头`。
2. `channel_keys` 是否覆盖所有 `messages.key_id`（缺钥只告警，不删数据）。
3. `outbox` 中超过 7 天未成功的帧，标记"发送失败"并移出队列（保留消息行）。
4. `members` 中公钥冲突（trust=2）计数 > 0 时，顶栏显示安全告警图标。
