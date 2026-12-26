/**
 * 文件选择/拖拽的展示层工具：只做「本地文件 → 路径」的归一化，不直接触碰宿主运行时。
 *
 * 背景（docs/06 §13）：
 *  - Wails 3 通过文件拖放事件提供真实绝对路径；HTML5 File 在 WebView 里拿不到路径。
 *  - bridge v1.1.0 的 `transfers.send(channelId, paths)` 只接受路径数组，没有 OpenFile/SaveFile
 *    对话框方法；真实路径的获取能力由宿主注入（bridge 扩展）后本工具自动生效。
 *  - 拿不到路径时的降级与 docs/06 §7.2 一致：提示「请先保存到本地」，绝不伪造路径。
 *  - 仅 mock 模式（无宿主、纯内存演示）允许生成确定性的假路径，保证 UI 全链路可走通。
 *
 * 2.3 增补：内联预览只放行 图片(png/jpg/jpeg/gif/bmp) / txt / csv / markdown；
 * 其余格式由后端解密到临时目录并调用本地默认软件打开。
 */

import type { AttachmentPreviewKind, EncryptionState } from '@/bridge/types';
import { t } from '@/i18n';

/** 图片/文本内联预览上限（docs/00 §6：> 20 MiB 仅另存为）。 */
export const PREVIEW_MAX_BYTES = 20 * 1024 * 1024;

interface FileWithPath extends File {
  /** Chromium/Electron 系宿主可能注入的绝对路径（非标准字段）。 */
  path?: string;
}

/** 取宿主导入的真实本地路径；没有就返回 null（不猜测、不用文件名冒充）。 */
export function localPathOf(file: File): string | null {
  const candidate = (file as FileWithPath).path;
  if (typeof candidate === 'string' && candidate.trim() !== '') return candidate;
  return null;
}

/** mock 专用：生成确定性的假路径，仅用于内存 bridge 演示，不写入任何存储。 */
export function mockPathFor(name: string): string {
  return `C:\\\\mock\\\\${name}`;
}

/** mock 专用：模拟「另存为」目标路径。 */
export function mockSavePath(name: string): string {
  return `C:\\\\mock\\\\Downloads\\\\${name}`;
}

/** 拖拽目录会得到 size=0、name 为空的项；文件夹不递归，直接忽略（docs/06 §7.2）。 */
export function isDirectoryLike(file: File): boolean {
  return file.size === 0 && (file.name === '' || file.type === '');
}

const IMAGE_EXT = /\.(png|jpe?g|gif|bmp)$/i;
const TEXT_EXT = /\.txt$/i;
const CSV_EXT = /\.csv$/i;
const MARKDOWN_EXT = /\.(md|markdown)$/i;

const IMAGE_MIME = new Set([
  'image/png',
  'image/jpeg',
  'image/jpg',
  'image/gif',
  'image/bmp',
  'image/x-ms-bmp',
]);

function normalizeMime(mime: string | null | undefined): string {
  return (mime ?? '').split(';')[0]?.trim().toLowerCase() ?? '';
}

/**
 * 2.3：内联预览类型判定（图片 png/jpg/jpeg/gif/bmp、txt、csv、markdown）；
 * 其余类型（含超限/未知）返回 'unsupported'，由调用方转为「用本地软件打开」。
 */
export function previewKindOf(name: string, mime: string | null): AttachmentPreviewKind {
  const m = normalizeMime(mime);
  if (IMAGE_EXT.test(name) || IMAGE_MIME.has(m)) return 'image';
  if (CSV_EXT.test(name) || m === 'text/csv' || m === 'application/csv') return 'csv';
  if (MARKDOWN_EXT.test(name) || m === 'text/markdown' || m === 'text/x-markdown') return 'markdown';
  if (TEXT_EXT.test(name) || m === 'text/plain') return 'text';
  return 'unsupported';
}

/** 图片判定：仅 png/jpg/jpeg/gif/bmp（优先扩展名，回退 MIME）。 */
export function isImageFile(name: string, mime: string | null): boolean {
  return previewKindOf(name, mime) === 'image';
}

/** 文本类预览判定：txt / csv / markdown。 */
export function isTextFile(name: string, mime: string | null): boolean {
  const kind = previewKindOf(name, mime);
  return kind === 'text' || kind === 'csv' || kind === 'markdown';
}

/** 是否可以内联预览（> 20 MiB 一律仅另存为 / 本地软件打开）。 */
export function canPreview(name: string, mime: string | null, size: number): boolean {
  if (size > PREVIEW_MAX_BYTES) return false;
  return previewKindOf(name, mime) !== 'unsupported';
}

/** 2.3：按传输方向推导加密状态（入站=本地密文 blob；出站=本机原始明文源文件）。 */
export function encryptionOfDirection(direction: 'in' | 'out' | null): EncryptionState {
  if (direction === 'out') {
    return { transport: 'e2ee', atRest: 'plaintext-source', preview: 'plaintext-source' };
  }
  return { transport: 'e2ee', atRest: 'encrypted', preview: 'plaintext-temp' };
}

/** 2.3：加密状态完整说明（用于 aria-label / tooltip / 预览页脚注）。 */
export function encryptionSummary(encryption: EncryptionState): string {
  if (encryption.atRest === 'plaintext-source') {
    return t(
      '端到端加密传输 · 这是本机发送的原始文件（本地为明文，应用未加密）· 另存为/打开基于原始文件',
    );
  }
  return t(
    '端到端加密传输 · 本地以密文保存 · 预览/本地打开会解密到临时目录（到期自动清理）· 另存为输出明文',
  );
}
