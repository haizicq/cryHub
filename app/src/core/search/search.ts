/**
 * 消息模糊搜索（全量在内存中解密后匹配，不落明文索引）。
 * 多个关键词（空白分隔）全部命中（AND），按时间倒序返回命中与摘要片段。
 */
import { randomBytes } from '../crypto';
import { uuidString, uuidV7Bytes } from '../crypto/util';
import type { SpaceStorage, StoredMessage } from '../storage/space';

export interface SearchHitRecord {
  message: StoredMessage;
  snippet: string;
  conversation: 'group' | 'direct';
  peerId: string | null;
  channelName?: string;
  peerName?: string | null;
}

export interface SearchScope {
  /** 限定信道（会话内搜索）。 */
  channelId?: string;
  /** 限定会话类型；仅在提供 channelId 时生效：null/'' 表示群聊，否则为单聊对端。 */
  peerId?: string | null;
}

export function normalizeSearchQuery(query: string): string[] {
  return (query ?? '')
    .trim()
    .toLowerCase()
    .split(/\s+/)
    .filter((t) => t.length > 0);
}

function snippetAround(text: string, term: string): string {
  const lower = text.toLowerCase();
  const idx = term ? lower.indexOf(term) : -1;
  if (idx < 0) return text.length > 60 ? `${text.slice(0, 60)}…` : text;
  const start = Math.max(0, idx - 20);
  const end = Math.min(text.length, start + 80);
  let out = text.slice(start, end);
  if (start > 0) out = `…${out}`;
  if (end < text.length) out = `${out}…`;
  return out;
}

export function matchSearchText(text: string, terms: string[]): boolean {
  const lower = text.toLowerCase();
  for (const t of terms) if (!lower.includes(t)) return false;
  return true;
}

export async function searchMessages(
  storage: SpaceStorage,
  query: string,
  limit: number,
  scope: SearchScope = {},
): Promise<SearchHitRecord[]> {
  const terms = normalizeSearchQuery(query);
  if (terms.length === 0) return [];
  const safeLimit = Math.min(100, Math.max(1, Math.trunc(limit || 50)));
  const rows = await storage.listSealedJson<StoredMessage>('messages');
  const hits: SearchHitRecord[] = [];
  for (const row of rows) {
    const m = row.value;
    if (!m || typeof m.text !== 'string') continue;
    if (m.recalled || m.state === 'recalled') continue;
    // 阅后即焚已销毁仅保留 tombstone：不可搜索、不返回摘要。
    if (m.burnState === 'burned') continue;
    if (m.kind !== 1 && m.kind !== 12) continue;
    if (!matchSearchText(m.text, terms)) continue;
    if (scope.channelId) {
      if (m.channelId.toUpperCase() !== scope.channelId.toUpperCase()) continue;
      if (scope.peerId !== undefined) {
        const wantPeer = (scope.peerId ?? '').toLowerCase() || null;
        const actualPeer = m.peerId ? m.peerId.toLowerCase() : null;
        if (wantPeer !== actualPeer) continue;
      }
    }
    hits.push({
      message: m,
      snippet: snippetAround(m.text, terms[0]!),
      conversation: m.peerId ? 'direct' : 'group',
      peerId: m.peerId ?? null,
    });
  }
  hits.sort((a, b) => {
    const at = a.message.localTs && a.message.localTs > 0 ? a.message.localTs : (a.message.ts ?? 0);
    const bt = b.message.localTs && b.message.localTs > 0 ? b.message.localTs : (b.message.ts ?? 0);
    const d = bt - at;
    if (d !== 0) return d;
    return a.message.id < b.message.id ? 1 : a.message.id > b.message.id ? -1 : 0;
  });
  return hits.slice(0, safeLimit);
}

/** 生成消息 UUIDv7（供服务层使用）。 */
export function newMessageId(): string {
  return uuidString(uuidV7Bytes((n) => randomBytes(n), Date.now()));
}
