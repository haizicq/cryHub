/**
 * 图片缩略图/放大预览工具：
 *  - `classifyPreview` 判定可内联图片（png/jpg/jpeg/gif/bmp/webp，不含 svg，≤20 MiB）；
 *  - `loadImagePreview` 只通过 `bridge.transfers.previewContent` 取 `dataUrl`，做 LRU 缓存（上限 64）与并发去重；
 *  - `clearImagePreviewCache` 在锁定/切空间/切会话时清空。
 *
 * 安全：只接受 `data:image/(png|jpeg|jpg|gif|bmp|webp);base64,...`，拒绝 file://、远程 URL、svg。
 */

import { bridge } from '@/bridge';

export const IMAGE_PREVIEW_MAX_BYTES = 20 * 1024 * 1024;
export const IMAGE_PREVIEW_CACHE_LIMIT = 64;

const IMAGE_PREVIEW_EXT = /\.(png|jpe?g|gif|bmp|webp)$/i;
const DATA_URL_RE = /^data:image\/(?:png|jpe?g|gif|bmp|webp);base64,[A-Za-z0-9+/=\s]+$/i;

export function classifyPreview(
  name: string,
  size: number,
): { kind: 'image' | 'unsupported' } {
  if (!Number.isFinite(size) || size <= 0 || size > IMAGE_PREVIEW_MAX_BYTES) {
    return { kind: 'unsupported' };
  }
  if (typeof name !== 'string' || name.trim() === '') return { kind: 'unsupported' };
  return IMAGE_PREVIEW_EXT.test(name) ? { kind: 'image' } : { kind: 'unsupported' };
}

export function sanitizePreviewDataUrl(raw: unknown): string | null {
  if (typeof raw !== 'string') return null;
  const value = raw.trim();
  if (!DATA_URL_RE.test(value)) return null;
  return value;
}

const cache = new Map<string, string>();
const inflight = new Map<string, Promise<string | null>>();

export type ImagePreviewLoader = (transferId: string) => Promise<string | null>;

const defaultLoader: ImagePreviewLoader = async (transferId) => {
  const content = await bridge.transfers.previewContent(transferId);
  if (content.kind !== 'image') return null;
  return sanitizePreviewDataUrl(content.dataUrl);
};

function remember(transferId: string, url: string): void {
  if (cache.has(transferId)) cache.delete(transferId);
  cache.set(transferId, url);
  while (cache.size > IMAGE_PREVIEW_CACHE_LIMIT) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) break;
    cache.delete(oldest);
  }
}

export function peekImagePreview(transferId: string): string | null {
  const hit = cache.get(transferId);
  if (hit === undefined) return null;
  // 命中即提升为最近使用
  cache.delete(transferId);
  cache.set(transferId, hit);
  return hit;
}

export async function loadImagePreview(
  transferId: string,
  loader: ImagePreviewLoader = defaultLoader,
): Promise<string | null> {
  const cached = cache.get(transferId);
  if (cached !== undefined) {
    cache.delete(transferId);
    cache.set(transferId, cached);
    return cached;
  }
  const pending = inflight.get(transferId);
  if (pending !== undefined) return pending;
  const task = (async (): Promise<string | null> => {
    try {
      const raw = await loader(transferId);
      const url = sanitizePreviewDataUrl(raw);
      if (url === null) return null;
      remember(transferId, url);
      return url;
    } catch {
      return null;
    }
  })();
  inflight.set(transferId, task);
  try {
    return await task;
  } finally {
    inflight.delete(transferId);
  }
}

export function clearImagePreviewCache(): void {
  cache.clear();
  inflight.clear();
}
