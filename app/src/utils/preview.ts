/**
 * 预览白名单与内容解析（附件与个人文件共用，单一实现）。
 *
 * 允许：png/jpg/jpeg/gif/bmp/webp（图片）、txt、csv、md/markdown（文本类）。
 * 其余格式一律 unsupported，UI 必须明确提示「该格式暂不支持在线预览」；
 * > 20 MiB 不可预览；文本类最多解码 1 MiB（超出截断提示）。
 */
import { base64Encode } from '@/core/crypto/util';
import {
  PREVIEW_CSV_EXTENSIONS,
  PREVIEW_IMAGE_EXTENSIONS,
  PREVIEW_MARKDOWN_EXTENSIONS,
  PREVIEW_MAX_BYTES,
  PREVIEW_TEXT_EXTENSIONS,
  PREVIEW_TEXT_MAX_BYTES,
} from '@/core/crypto/constants';

export type PreviewKind = 'image' | 'text' | 'csv' | 'markdown' | 'unsupported';
export type PreviewContentKind = 'image' | 'text' | 'csv' | 'markdown';

export const PREVIEW_UNSUPPORTED_MESSAGE = '该格式暂不支持在线预览';
export const PREVIEW_TOO_LARGE_MESSAGE = '文件超过 20 MiB，暂不支持在线预览';

export function fileExtension(name: string): string {
  const base = (name ?? '').replace(/\\/g, '/').split('/').pop() ?? '';
  const idx = base.lastIndexOf('.');
  if (idx <= 0 || idx === base.length - 1) return '';
  return base.slice(idx + 1).toLowerCase();
}

/** 按扩展名判定预览类别（不检查大小）。 */
export function previewKindOf(name: string): PreviewKind {
  const ext = fileExtension(name);
  if ((PREVIEW_IMAGE_EXTENSIONS as readonly string[]).includes(ext)) return 'image';
  if ((PREVIEW_TEXT_EXTENSIONS as readonly string[]).includes(ext)) return 'text';
  if ((PREVIEW_CSV_EXTENSIONS as readonly string[]).includes(ext)) return 'csv';
  if ((PREVIEW_MARKDOWN_EXTENSIONS as readonly string[]).includes(ext)) return 'markdown';
  return 'unsupported';
}

export function isPreviewKindSupported(kind: PreviewKind): kind is PreviewContentKind {
  return kind !== 'unsupported';
}

/** 预览分类 + 是否可预览（白名单且 ≤20 MiB）。 */
export function classifyPreview(
  name: string,
  size: number | null | undefined,
): { kind: PreviewKind; previewable: boolean; reason: string | null } {
  const kind = previewKindOf(name);
  if (kind === 'unsupported') return { kind, previewable: false, reason: PREVIEW_UNSUPPORTED_MESSAGE };
  if (typeof size === 'number' && size > PREVIEW_MAX_BYTES) {
    return { kind, previewable: false, reason: PREVIEW_TOO_LARGE_MESSAGE };
  }
  return { kind, previewable: true, reason: null };
}

export function mimeForFileName(name: string): string | null {
  switch (fileExtension(name)) {
    case 'png':
      return 'image/png';
    case 'jpg':
    case 'jpeg':
      return 'image/jpeg';
    case 'gif':
      return 'image/gif';
    case 'bmp':
      return 'image/bmp';
    case 'webp':
      return 'image/webp';
    case 'txt':
      return 'text/plain';
    case 'csv':
      return 'text/csv';
    case 'md':
    case 'markdown':
      return 'text/markdown';
    default:
      return null;
  }
}

export interface ParsedPreview {
  kind: PreviewContentKind;
  text: string | null;
  /** data:image/...;base64 或 null。 */
  dataUrl: string | null;
  truncated: boolean;
}

function bytesToDataUrl(mime: string, bytes: Uint8Array): string {
  return `data:${mime};base64,${base64Encode(bytes)}`;
}

/** 由文件名与已完成内容（内存 bytes）构造预览内容。白名单外/超限抛错。 */
export function buildPreviewFromBytes(name: string, mime: string | null | undefined, bytes: Uint8Array): ParsedPreview {
  const kind = previewKindOf(name);
  if (kind === 'unsupported') throw new Error(PREVIEW_UNSUPPORTED_MESSAGE);
  if (bytes.length > PREVIEW_MAX_BYTES) throw new Error(PREVIEW_TOO_LARGE_MESSAGE);
  if (kind === 'image') {
    const m = mime || mimeForFileName(name) || 'application/octet-stream';
    return { kind: 'image', text: null, dataUrl: bytesToDataUrl(m, bytes), truncated: false };
  }
  let slice = bytes;
  let truncated = false;
  if (bytes.length > PREVIEW_TEXT_MAX_BYTES) {
    slice = bytes.subarray(0, PREVIEW_TEXT_MAX_BYTES);
    truncated = true;
  }
  const text = new TextDecoder('utf-8', { fatal: false }).decode(slice);
  return { kind, text, dataUrl: null, truncated };
}

/* ------------------------------------------------------------------ */
/* CSV 安全解析（≤2000 行 / ≤50 列，超限截断并标记）                      */
/* ------------------------------------------------------------------ */

export interface CsvParseResult {
  rows: string[][];
  rowTruncated: boolean;
  colTruncated: boolean;
}

export const CSV_MAX_ROWS = 2000;
export const CSV_MAX_COLS = 50;

export function parseCsv(source: string): CsvParseResult {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = '';
  let inQuotes = false;
  let colTruncated = false;
  let rowTruncated = false;
  let i = 0;
  const text = source.replace(/^\uFEFF/, '');
  const pushField = (): void => {
    if (row.length < CSV_MAX_COLS) row.push(field);
    else colTruncated = true;
    field = '';
  };
  const pushRow = (): boolean => {
    pushField();
    if (rows.length < CSV_MAX_ROWS) {
      rows.push(row);
    } else {
      rowTruncated = true;
      return false;
    }
    row = [];
    return true;
  };
  while (i < text.length) {
    const char = text[i]!;
    if (inQuotes) {
      if (char === '"') {
        if (text[i + 1] === '"') {
          field += '"';
          i += 2;
          continue;
        }
        inQuotes = false;
        i += 1;
        continue;
      }
      field += char;
      i += 1;
      continue;
    }
    if (char === '"' && field === '') {
      inQuotes = true;
      i += 1;
      continue;
    }
    if (char === ',') {
      pushField();
      i += 1;
      continue;
    }
    if (char === '\r' || char === '\n') {
      if (char === '\r' && text[i + 1] === '\n') i += 2;
      else i += 1;
      if (!pushRow()) break;
      continue;
    }
    field += char;
    i += 1;
  }
  if (field !== '' || row.length > 0) pushRow();
  return { rows, rowTruncated, colTruncated };
}

/* ------------------------------------------------------------------ */
/* 轻量 Markdown 渲染（先转义 HTML，再做最小语法替换）                     */
/* ------------------------------------------------------------------ */

function escapeHtml(input: string): string {
  return input
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function safeUrl(raw: string): string | null {
  const url = raw.trim();
  if (/^https?:\/\//i.test(url) || /^mailto:/i.test(url)) return url.replace(/"/g, '%22');
  return null;
}

function renderInline(line: string, codeStore: string[]): string {
  let result = line;
  result = result.replace(/`([^`]+)`/g, (_m, code: string) => {
    const index = codeStore.length;
    codeStore.push(`<code>${code}</code>`);
    return `\u0000CODE${index}\u0000`;
  });
  result = result.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_m, label: string, url: string) => {
    const href = safeUrl(url);
    if (href === null) return label;
    return `<a href="${href}" target="_blank" rel="noopener noreferrer">${label}</a>`;
  });
  result = result.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  result = result.replace(/__([^_]+)__/g, '<strong>$1</strong>');
  result = result.replace(/(^|[^*])\*([^*\s][^*]*)\*/g, '$1<em>$2</em>');
  result = result.replace(/(^|[^_\w])_([^_\s][^_]*)_/g, '$1<em>$2</em>');
  result = result.replace(/~~([^~]+)~~/g, '<del>$1</del>');
  result = result.replace(/\u0000CODE(\d+)\u0000/g, (_m, index: string) => codeStore[Number(index)] ?? '');
  return result;
}

export function renderMarkdownSafe(source: string): string {
  const lines = source.replace(/\r\n?/g, '\n').split('\n');
  const html: string[] = [];
  const codeStore: string[] = [];
  let index = 0;
  let paragraph: string[] = [];
  let listType: 'ul' | 'ol' | null = null;

  const flushParagraph = (): void => {
    if (paragraph.length === 0) return;
    html.push(`<p>${paragraph.map((line) => renderInline(line, codeStore)).join('<br />')}</p>`);
    paragraph = [];
  };
  const closeList = (): void => {
    if (listType !== null) {
      html.push(`</${listType}>`);
      listType = null;
    }
  };

  while (index < lines.length) {
    const raw = lines[index] ?? '';
    const fence = raw.match(/^\s*```(.*)$/);
    if (fence) {
      flushParagraph();
      closeList();
      const codeLines: string[] = [];
      index += 1;
      while (index < lines.length && !/^\s*```\s*$/.test(lines[index] ?? '')) {
        codeLines.push(lines[index] ?? '');
        index += 1;
      }
      index += 1;
      html.push(`<pre><code>${escapeHtml(codeLines.join('\n'))}</code></pre>`);
      continue;
    }

    const line = escapeHtml(raw);
    if (line.trim() === '') {
      flushParagraph();
      closeList();
      index += 1;
      continue;
    }

    const heading = line.match(/^(#{1,6})\s+(.+)$/);
    if (heading) {
      flushParagraph();
      closeList();
      const level = heading[1]?.length ?? 1;
      html.push(`<h${level}>${renderInline(heading[2] ?? '', codeStore)}</h${level}>`);
      index += 1;
      continue;
    }

    if (/^\s*(?:---+|\*\*\*+|___+)\s*$/.test(line)) {
      flushParagraph();
      closeList();
      html.push('<hr />');
      index += 1;
      continue;
    }

    const quote = line.match(/^&gt;\s?(.*)$/);
    if (quote) {
      flushParagraph();
      closeList();
      html.push(`<blockquote>${renderInline(quote[1] ?? '', codeStore)}</blockquote>`);
      index += 1;
      continue;
    }

    const ul = line.match(/^\s*[-*+]\s+(.+)$/);
    if (ul) {
      flushParagraph();
      if (listType !== 'ul') {
        closeList();
        html.push('<ul>');
        listType = 'ul';
      }
      html.push(`<li>${renderInline(ul[1] ?? '', codeStore)}</li>`);
      index += 1;
      continue;
    }
    const ol = line.match(/^\s*\d+[.)]\s+(.+)$/);
    if (ol) {
      flushParagraph();
      if (listType !== 'ol') {
        closeList();
        html.push('<ol>');
        listType = 'ol';
      }
      html.push(`<li>${renderInline(ol[1] ?? '', codeStore)}</li>`);
      index += 1;
      continue;
    }

    closeList();
    paragraph.push(line);
    index += 1;
  }
  flushParagraph();
  closeList();
  return html.join('\n');
}
