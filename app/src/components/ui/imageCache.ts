/**
 * 图片缩略图预览缓存（移动端界面层）。
 * 数据只来自 bridge.transfers.previewContent(transferId) 的 data:image/...;base64；
 * 禁止 file:// / 远程 URL / 直接路径。LRU 上限 64，锁定/切空间/切会话时清空。
 */
import { getBridge } from '@/api';
import { buildPreviewFromBytes, classifyPreview, mimeForFileName } from '@/utils/preview';

const MAX_ENTRIES = 64;
const cache = new Map<string, string>();
const inflight = new Map<string, Promise<string | null>>();
let generation = 0;

function isSafeImageDataUrl(value: unknown): value is string {
  return typeof value === 'string' && /^data:image\/[a-z0-9.+-]+;base64,/i.test(value);
}

function remember(transferId: string, dataUrl: string): void {
  if (cache.has(transferId)) cache.delete(transferId);
  cache.set(transferId, dataUrl);
  while (cache.size > MAX_ENTRIES) {
    const oldest = cache.keys().next().value;
    if (oldest === undefined) break;
    cache.delete(oldest);
  }
}

export type ImagePreviewLoader = (transferId: string) => Promise<string | null>;

/** 默认 loader：从 bridge.transfers.previewContent 取 dataUrl（仅接受 data:image/...;base64）。 */
export function defaultImagePreviewLoader(transferId: string): Promise<string | null> {
  return getBridge()
    .transfers.previewContent(transferId)
    .then((content) => (content.kind === 'image' && isSafeImageDataUrl(content.dataUrl) ? content.dataUrl : null))
    .catch(() => null);
}

/** 命中缓存直接返回；同 id 并发合并；失败不缓存。 */
export function loadImagePreview(
  transferId: string,
  loader: ImagePreviewLoader = defaultImagePreviewLoader,
): Promise<string | null> {
  if (!transferId) return Promise.resolve(null);
  const hit = cache.get(transferId);
  if (hit) {
    // 刷新 LRU 顺序
    cache.delete(transferId);
    cache.set(transferId, hit);
    return Promise.resolve(hit);
  }
  const pending = inflight.get(transferId);
  if (pending) return pending;
  const gen = generation;
  const request = Promise.resolve()
    .then(() => loader(transferId))
    .then((dataUrl) => {
      if (gen !== generation) return null;
      if (isSafeImageDataUrl(dataUrl)) {
        remember(transferId, dataUrl);
        return dataUrl;
      }
      return null;
    })
    .catch(() => null)
    .finally(() => {
      if (inflight.get(transferId) === request) inflight.delete(transferId);
    });
  inflight.set(transferId, request);
  return request;
}

/** 清空缩略图缓存与并发请求（锁定/切空间/切会话时调用）。 */
export function clearImagePreviewCache(): void {
  generation += 1;
  cache.clear();
  inflight.clear();
}

/** 待发附件（内存 bytes）→ 安全 data URL 缩略图；不支持/超限返回 null。 */
export function pendingImageDataUrl(name: string, mime: string | null | undefined, bytes: Uint8Array): string | null {
  const cls = classifyPreview(name, bytes.length);
  if (cls.kind !== 'image' || !cls.previewable) return null;
  try {
    // 优先使用 image/* mime；否则按扩展名推导，避免 application/octet-stream 冒充图片
    const mimeSafe = mime && /^image\//i.test(mime) ? mime : mimeForFileName(name);
    const parsed = buildPreviewFromBytes(name, mimeSafe, bytes);
    return isSafeImageDataUrl(parsed.dataUrl) ? parsed.dataUrl : null;
  } catch {
    return null;
  }
}
