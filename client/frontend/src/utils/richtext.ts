/**
 * 安全富文本（PC 前端）：渲染 Markdown + 受限内联 HTML，以及粘贴 HTML/纯文本清理。
 *
 * 规则来源：团队契约 §5（plan/contract-part3）。
 *  - 线上/存储文本始终是 Markdown 源文本（不改 wire）；本模块纯字符串，不访问网络/文件。
 *  - renderSafeRichText：转义优先 + 白名单重建；不生成 `<img>`；危险元素整棵丢弃。
 *  - sanitizePastedHtml：DOMParser('text/html') 惰性文档（不回写 innerHTML）→ 白名单重建为 Markdown；
 *    无 DOM 环境时使用内置 tokenizer 兜底（同样通过恶意向量）。
 *  - sanitizePastedText：去 NUL/bidi/零宽控制符并截断到 64KiB UTF-8。
 */

export const RICH_MAX_BYTES = 64 * 1024;

const ALLOWED_INLINE = new Set([
  'b',
  'strong',
  'i',
  'em',
  'u',
  's',
  'del',
  'code',
  'br',
  'sub',
  'sup',
  'span',
  'a',
]);

/** 禁止元素：连同子树整体丢弃（不显示其文本）。 */
const DANGER_TAGS = new Set([
  'script',
  'style',
  'iframe',
  'frame',
  'frameset',
  'object',
  'embed',
  'svg',
  'math',
  'template',
  'noscript',
  'form',
  'input',
  'textarea',
  'select',
  'button',
  'option',
  'link',
  'meta',
  'base',
  'audio',
  'video',
  'source',
  'track',
  'canvas',
  'applet',
  'portal',
  'dialog',
  'img',
  'picture',
  'image',
  'use',
  'foreignobject',
]);

const VOID_TAGS = new Set([
  'area',
  'base',
  'br',
  'col',
  'embed',
  'hr',
  'img',
  'input',
  'link',
  'meta',
  'param',
  'source',
  'track',
  'wbr',
]);

const RAW_TEXT_TAGS = new Set(['script', 'style', 'textarea', 'title', 'xmp', 'iframe', 'noembed', 'noframes']);

const STYLE_ALLOWED_PROPS = new Set([
  'color',
  'background-color',
  'font-weight',
  'font-style',
  'text-decoration',
  'text-decoration-line',
]);

const STYLE_COLOR_NAMES = new Set([
  'red',
  'blue',
  'green',
  'orange',
  'purple',
  'gray',
  'black',
  'white',
  'yellow',
  'pink',
  'cyan',
  'brown',
]);

const NAMED_ENTITIES: Record<string, string> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
  nbsp: '\u00a0',
  colon: ':',
  tab: '\t',
  newline: '\n',
};

export function escapeHtml(input: string): string {
  return String(input ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function stripInvisible(text: string): string {
  return String(text ?? '').replace(/[\u0000\u202A-\u202E\u2066-\u2069\uFEFF]/g, '');
}

function codePointBytes(cp: number): number {
  if (cp <= 0x7f) return 1;
  if (cp <= 0x7ff) return 2;
  if (cp <= 0xffff) return 3;
  return 4;
}

function utf8ByteLength(text: string): number {
  let total = 0;
  for (const ch of text) total += codePointBytes(ch.codePointAt(0) ?? 0);
  return total;
}

function truncateUtf8Bytes(text: string, maxBytes: number): string {
  if (utf8ByteLength(text) <= maxBytes) return text;
  let out = '';
  let bytes = 0;
  for (const ch of text) {
    const size = codePointBytes(ch.codePointAt(0) ?? 0);
    if (bytes + size > maxBytes) break;
    out += ch;
    bytes += size;
  }
  return out;
}

function decodeHtmlEntities(raw: string): string {
  if (!raw.includes('&')) return raw;
  return raw.replace(/&(#x[0-9a-fA-F]+|#\d+|[a-zA-Z][a-zA-Z0-9]+);?/g, (match, body: string) => {
    if (body.startsWith('#')) {
      const isHex = body[1] === 'x' || body[1] === 'X';
      const cp = isHex ? parseInt(body.slice(2), 16) : parseInt(body.slice(1), 10);
      if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10ffff) return match;
      try {
        return String.fromCodePoint(cp);
      } catch {
        return match;
      }
    }
    const named = NAMED_ENTITIES[body.toLowerCase()];
    return named !== undefined ? named : match;
  });
}

function sanitizeUrl(raw: string): string | null {
  const decoded = decodeHtmlEntities(String(raw ?? ''));
  // 去掉所有空白/C0 控制符后判定 scheme，防 `java\tscript:` / 前后空白绕过。
  const compact = decoded.replace(/[\u0000-\u0020\u007f]+/g, '').toLowerCase();
  if (!(compact.startsWith('http://') || compact.startsWith('https://') || compact.startsWith('mailto:'))) {
    return null;
  }
  const cleaned = decoded.replace(/[\u0000-\u001f\u007f]/g, '').trim();
  if (cleaned === '') return null;
  return cleaned;
}

function isColorValue(value: string): boolean {
  const v = value.trim().toLowerCase();
  if (/^#(?:[0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})$/.test(v)) return true;
  if (STYLE_COLOR_NAMES.has(v)) return true;
  const rgb = /^rgb\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})\s*\)$/.exec(v);
  if (rgb) {
    return [rgb[1], rgb[2], rgb[3]].every((part) => {
      const n = Number(part);
      return Number.isFinite(n) && n >= 0 && n <= 255;
    });
  }
  const rgba = /^rgba\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(0|1|0?\.\d+)\s*\)$/.exec(v);
  if (rgba) {
    const channelsOk = [rgba[1], rgba[2], rgba[3]].every((part) => {
      const n = Number(part);
      return Number.isFinite(n) && n >= 0 && n <= 255;
    });
    const alpha = Number(rgba[4]);
    return channelsOk && Number.isFinite(alpha) && alpha >= 0 && alpha <= 1;
  }
  return false;
}

function isAllowedStyleValue(prop: string, value: string): boolean {
  const v = value.trim().toLowerCase();
  if (prop === 'color' || prop === 'background-color') return isColorValue(v);
  if (prop === 'font-weight') return v === 'bold' || v === 'bolder' || v === 'normal';
  if (prop === 'font-style') return v === 'italic' || v === 'oblique' || v === 'normal';
  if (prop === 'text-decoration' || prop === 'text-decoration-line') {
    return v === 'underline' || v === 'line-through' || v === 'none';
  }
  return false;
}

function sanitizeStyle(raw: string): string | null {
  const decoded = decodeHtmlEntities(String(raw ?? ''));
  if (decoded.length === 0 || decoded.length > 128) return null;
  const lower = decoded.toLowerCase();
  if (
    lower.includes('url(') ||
    lower.includes('expression') ||
    lower.includes('var(') ||
    lower.includes('!important') ||
    decoded.includes('@') ||
    decoded.includes('\\')
  ) {
    return null;
  }
  const parts = decoded
    .split(';')
    .map((part) => part.replace(/[\u0000-\u001f\u007f]+/g, ' ').trim())
    .filter((part) => part !== '');
  if (parts.length === 0 || parts.length > 3) return null;
  const kept: string[] = [];
  for (const part of parts) {
    const index = part.indexOf(':');
    if (index <= 0) return null;
    const prop = part.slice(0, index).trim().toLowerCase();
    const value = part.slice(index + 1).trim();
    if (!STYLE_ALLOWED_PROPS.has(prop)) return null;
    if (!isAllowedStyleValue(prop, value)) return null;
    kept.push(part);
  }
  return kept.join('; ');
}

/* ------------------------------------------------------------------ */
/* 轻量 HTML tag 扫描与节点模型                                         */
/* ------------------------------------------------------------------ */

interface HtmlNode {
  type: 'element' | 'text';
  tag?: string;
  attrs?: Record<string, string>;
  text?: string;
  children?: HtmlNode[];
}

interface ParsedTag {
  name: string;
  closing: boolean;
  selfClosing: boolean;
  attrsText: string;
  end: number;
}

function scanTag(src: string, start: number): ParsedTag | null {
  if (src[start] !== '<') return null;
  let i = start + 1;
  const len = src.length;
  if (i >= len) return null;
  let closing = false;
  if (src[i] === '/') {
    closing = true;
    i += 1;
  }
  const nameStart = i;
  if (!/[a-zA-Z]/.test(src[i] ?? '')) return null;
  while (i < len && /[a-zA-Z0-9:-]/.test(src[i] ?? '')) i += 1;
  const name = src.slice(nameStart, i).toLowerCase();
  let quote: string | null = null;
  for (; i < len; i += 1) {
    const ch = src[i] ?? '';
    if (quote !== null) {
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }
    if (ch === '>') {
      let attrsEnd = i;
      let selfClosing = false;
      let j = i - 1;
      while (j >= start && /\s/.test(src[j] ?? '')) j -= 1;
      if (j >= start && src[j] === '/') {
        selfClosing = true;
        attrsEnd = j;
      }
      const attrsText = src.slice(nameStart + name.length, attrsEnd);
      return { name, closing, selfClosing, attrsText, end: i + 1 };
    }
  }
  return null;
}

function parseAttributes(attrsText: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const re = /([^\s"'<>/=]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
  let match: RegExpExecArray | null = re.exec(attrsText);
  while (match !== null) {
    const name = (match[1] ?? '').toLowerCase();
    if (name !== '' && !(name in attrs)) {
      const rawValue = match[2] ?? match[3] ?? match[4] ?? '';
      attrs[name] = decodeHtmlEntities(rawValue);
    }
    match = re.exec(attrsText);
  }
  return attrs;
}

function skipDangerSubtree(src: string, tag: ParsedTag): number {
  if (VOID_TAGS.has(tag.name) || tag.selfClosing) return tag.end;
  let depth = 1;
  let i = tag.end;
  const len = src.length;
  while (i < len) {
    const next = src.indexOf('<', i);
    if (next === -1) return len;
    if (src.startsWith('<!--', next)) {
      const end = src.indexOf('-->', next + 4);
      i = end === -1 ? len : end + 3;
      continue;
    }
    if (src.startsWith('<![CDATA[', next)) {
      const end = src.indexOf(']]>', next + 9);
      i = end === -1 ? len : end + 3;
      continue;
    }
    const inner = scanTag(src, next);
    if (inner === null) {
      i = next + 1;
      continue;
    }
    if (inner.name === tag.name) {
      if (inner.closing) depth -= 1;
      else if (!inner.selfClosing && !VOID_TAGS.has(inner.name)) depth += 1;
      if (depth === 0) return inner.end;
    }
    i = inner.end;
  }
  return len;
}

/* ------------------------------------------------------------------ */
/* 渲染：Markdown + 受限内联 HTML → 安全 HTML 字符串                     */
/* ------------------------------------------------------------------ */

function findClosingBracket(src: string, openIndex: number): number {
  let depth = 0;
  for (let i = openIndex; i < src.length; i += 1) {
    const ch = src[i];
    if (ch === '\\') {
      i += 1;
      continue;
    }
    if (ch === '[') depth += 1;
    else if (ch === ']') {
      depth -= 1;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function findClosingParen(src: string, openIndex: number): number {
  let depth = 0;
  let quote: string | null = null;
  for (let i = openIndex; i < src.length; i += 1) {
    const ch = src[i];
    if (ch === '\\') {
      i += 1;
      continue;
    }
    if (quote !== null) {
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }
    if (ch === '(') depth += 1;
    else if (ch === ')') {
      depth -= 1;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function renderInline(src: string, depth: number, maxDepth = 12): string {
  if (depth > maxDepth) return escapeHtml(src);
  let out = '';
  let i = 0;
  const len = src.length;
  const openStack: string[] = [];

  const pushTag = (name: string, attrs: string): void => {
    out += `<${name}${attrs}>`;
    openStack.push(name);
  };

  while (i < len) {
    const ch = src[i] ?? '';

    if (ch === '\\' && i + 1 < len && /[\\`*_{}\[\]()#+\-.!~<>]/.test(src[i + 1] ?? '')) {
      out += escapeHtml(src[i + 1] ?? '');
      i += 2;
      continue;
    }

    if (ch === '`') {
      let run = 0;
      while (src[i + run] === '`') run += 1;
      const fence = '`'.repeat(run);
      const close = src.indexOf(fence, i + run);
      if (close !== -1) {
        let code = src.slice(i + run, close);
        if (code.startsWith(' ') && code.endsWith(' ') && code.trim() !== '') code = code.slice(1, -1);
        out += `<code>${escapeHtml(code)}</code>`;
        i = close + run;
      } else {
        out += escapeHtml(fence);
        i += run;
      }
      continue;
    }

    if (ch === '!' && src[i + 1] === '[') {
      const closeBracket = findClosingBracket(src, i + 1);
      if (closeBracket !== -1 && src[closeBracket + 1] === '(') {
        const closeParen = findClosingParen(src, closeBracket + 1);
        if (closeParen !== -1) {
          const alt = src.slice(i + 2, closeBracket);
          out += escapeHtml(`[${alt}]`);
          i = closeParen + 1;
          continue;
        }
      }
    }

    if (ch === '[') {
      const closeBracket = findClosingBracket(src, i);
      if (closeBracket !== -1 && src[closeBracket + 1] === '(') {
        const closeParen = findClosingParen(src, closeBracket + 1);
        if (closeParen !== -1) {
          const label = src.slice(i + 1, closeBracket);
          const urlRaw = src.slice(closeBracket + 2, closeParen).trim();
          const url = sanitizeUrl(urlRaw);
          const inner = renderInline(label, depth + 1, maxDepth);
          out +=
            url === null
              ? inner
              : `<a href="${escapeHtml(url)}" target="_blank" rel="noopener noreferrer nofollow">${inner}</a>`;
          i = closeParen + 1;
          continue;
        }
      }
    }

    if (ch === '<') {
      if (src.startsWith('<!--', i)) {
        const end = src.indexOf('-->', i + 4);
        i = end === -1 ? len : end + 3;
        continue;
      }
      if (src.startsWith('<![CDATA[', i)) {
        const end = src.indexOf(']]>', i + 9);
        i = end === -1 ? len : end + 3;
        continue;
      }
      const tag = scanTag(src, i);
      if (tag !== null) {
        if (tag.closing) {
          if (ALLOWED_INLINE.has(tag.name)) {
            const index = openStack.lastIndexOf(tag.name);
            if (index !== -1) {
              while (openStack.length > index) {
                const name = openStack.pop();
                if (name !== undefined) out += `</${name}>`;
              }
            }
          }
          i = tag.end;
          continue;
        }
        if (DANGER_TAGS.has(tag.name)) {
          i = skipDangerSubtree(src, tag);
          continue;
        }
        if (ALLOWED_INLINE.has(tag.name)) {
          if (tag.name === 'br') {
            out += '<br>';
            i = tag.end;
            continue;
          }
          const attrs = parseAttributes(tag.attrsText);
          if (tag.name === 'span') {
            const style = attrs['style'] !== undefined ? sanitizeStyle(attrs['style']) : null;
            pushTag('span', style !== null ? ` style="${escapeHtml(style)}"` : '');
          } else if (tag.name === 'a') {
            const url = attrs['href'] !== undefined ? sanitizeUrl(attrs['href']) : null;
            if (url !== null) {
              out += `<a href="${escapeHtml(url)}" target="_blank" rel="noopener noreferrer nofollow">`;
              openStack.push('a');
            }
          } else if (tag.name === 'code') {
            const clsRaw = (attrs['class'] ?? '').trim();
            const cls = /^language-[a-z0-9-]{1,16}$/i.test(clsRaw) ? ` class="${escapeHtml(clsRaw.toLowerCase())}"` : '';
            pushTag('code', cls);
          } else {
            pushTag(tag.name, '');
          }
          i = tag.end;
          continue;
        }
        // 未知标签：去掉标签本身，保留子内容
        i = tag.end;
        continue;
      }
      out += '&lt;';
      i += 1;
      continue;
    }

    if (ch === '*') {
      if (src[i + 1] === '*') {
        const end = src.indexOf('**', i + 2);
        if (end > i + 2) {
          out += `<strong>${renderInline(src.slice(i + 2, end), depth + 1, maxDepth)}</strong>`;
          i = end + 2;
          continue;
        }
      } else if (src[i + 1] !== '*') {
        const end = findSingleMarker(src, i, '*');
        if (end > i + 1) {
          out += `<em>${renderInline(src.slice(i + 1, end), depth + 1, maxDepth)}</em>`;
          i = end + 1;
          continue;
        }
      }
    }

    if (ch === '_') {
      if (src[i + 1] === '_') {
        const end = src.indexOf('__', i + 2);
        if (end > i + 2) {
          out += `<strong>${renderInline(src.slice(i + 2, end), depth + 1, maxDepth)}</strong>`;
          i = end + 2;
          continue;
        }
      } else {
        const prev = i === 0 ? '' : (src[i - 1] ?? '');
        const next = src[i + 1] ?? '';
        if (!/[A-Za-z0-9]/.test(prev) && next !== '' && !/\s/.test(next)) {
          const end = findSingleMarker(src, i, '_');
          if (end > i + 1) {
            out += `<em>${renderInline(src.slice(i + 1, end), depth + 1, maxDepth)}</em>`;
            i = end + 1;
            continue;
          }
        }
      }
    }

    if (ch === '~' && src[i + 1] === '~') {
      const end = src.indexOf('~~', i + 2);
      if (end > i + 2) {
        out += `<del>${renderInline(src.slice(i + 2, end), depth + 1, maxDepth)}</del>`;
        i = end + 2;
        continue;
      }
    }

    out += escapeHtml(ch);
    i += 1;
  }

  while (openStack.length > 0) {
    const name = openStack.pop();
    if (name !== undefined) out += `</${name}>`;
  }
  return out;
}

function findSingleMarker(src: string, start: number, marker: string): number {
  for (let i = start + 1; i < src.length; i += 1) {
    const ch = src[i];
    if (ch === '\\') {
      i += 1;
      continue;
    }
    if (ch === marker) {
      if (marker === '*' && src[i + 1] === '*') {
        i += 1;
        continue;
      }
      if (marker === '_' && src[i + 1] === '_') {
        i += 1;
        continue;
      }
      if (i === start + 1) continue;
      return i;
    }
    if (ch === '\n') return -1;
  }
  return -1;
}

const HR_RE = /^ {0,3}(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:_\s*){3,})$/;
const HEADING_RE = /^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/;
const FENCE_RE = /^ {0,3}```(.*)$/;
const UL_RE = /^\s{0,3}[-*+]\s+(.*)$/;
const OL_RE = /^\s{0,3}\d{1,9}[.)]\s+(.*)$/;
const BLOCKQUOTE_RE = /^ {0,3}>\s?(.*)$/;
const TABLE_DELIM_CELL_RE = /^:?-{1,}:?$/;

/** 拆分 GFM 表格行（支持首尾可选竖线，`\|` 转义）。 */
function splitTableRow(line: string): string[] | null {
  const trimmed = line.trim();
  if (!trimmed.includes('|')) return null;
  let body = trimmed;
  if (body.startsWith('|')) body = body.slice(1);
  if (body.endsWith('|') && !body.endsWith('\\|')) body = body.slice(0, -1);
  const cells: string[] = [];
  let current = '';
  for (let i = 0; i < body.length; i += 1) {
    const ch = body[i];
    if (ch === '\\' && body[i + 1] === '|') {
      current += '|';
      i += 1;
      continue;
    }
    if (ch === '|') {
      cells.push(current.trim());
      current = '';
      continue;
    }
    current += ch;
  }
  cells.push(current.trim());
  return cells;
}

function parseTableDelimiter(line: string, columns: number): Array<'left' | 'center' | 'right' | null> | null {
  const cells = splitTableRow(line);
  if (!cells || cells.length !== columns) return null;
  const aligns: Array<'left' | 'center' | 'right' | null> = [];
  for (const cell of cells) {
    const value = cell.trim();
    if (!TABLE_DELIM_CELL_RE.test(value)) return null;
    const left = value.startsWith(':');
    const right = value.endsWith(':');
    aligns.push(left && right ? 'center' : right ? 'right' : left ? 'left' : null);
  }
  return aligns;
}

function isTableStart(lines: string[], index: number): boolean {
  const head = splitTableRow(lines[index] ?? '');
  if (!head || head.length === 0) return false;
  return parseTableDelimiter(lines[index + 1] ?? '', head.length) !== null;
}

function alignAttr(align: 'left' | 'center' | 'right' | null): string {
  return align ? ` style="text-align:${align}"` : '';
}

type TableAlign = 'left' | 'center' | 'right' | null;

function renderTableAlignment(align: TableAlign): string {
  return alignAttr(align);
}

function renderTable(lines: string[], start: number): { html: string; next: number } {
  const headCells = splitTableRow(lines[start] ?? '') ?? [];
  const aligns = parseTableDelimiter(lines[start + 1] ?? '', headCells.length) ?? [];
  const head = headCells
    .map((cell, col) => `<th${renderTableAlignment(aligns[col] ?? null)}>${renderInline(cell, 0)}</th>`)
    .join('');
  let i = start + 2;
  const rows: string[] = [];
  while (i < lines.length) {
    const raw = lines[i] ?? '';
    if (raw.trim() === '' || !raw.includes('|')) break;
    if (FENCE_RE.test(raw) || HR_RE.test(raw) || HEADING_RE.test(raw) || BLOCKQUOTE_RE.test(raw)) break;
    const cells = splitTableRow(raw);
    if (!cells || cells.length === 0) break;
    const tds: string[] = [];
    for (let col = 0; col < headCells.length; col += 1) {
      const cell = cells[col] ?? '';
      tds.push(`<td${renderTableAlignment(aligns[col] ?? null)}>${renderInline(cell, 0)}</td>`);
    }
    rows.push(`<tr>${tds.join('')}</tr>`);
    i += 1;
  }
  const body = rows.length > 0 ? `<tbody>${rows.join('')}</tbody>` : '';
  return { html: `<table><thead><tr>${head}</tr></thead>${body}</table>`, next: i };
}

function isBlockStart(line: string): boolean {
  return (
    FENCE_RE.test(line) ||
    HR_RE.test(line) ||
    HEADING_RE.test(line) ||
    BLOCKQUOTE_RE.test(line) ||
    UL_RE.test(line) ||
    OL_RE.test(line)
  );
}

function renderBlocks(source: string, depth: number): string {
  if (depth > 8) return `<p>${escapeHtml(source)}</p>`;
  const lines = source.replace(/\r\n?/g, '\n').split('\n');
  let out = '';
  let i = 0;
  while (i < lines.length) {
    const line = lines[i] ?? '';

    if (line.trim() === '') {
      i += 1;
      continue;
    }

    const fence = FENCE_RE.exec(line);
    if (fence) {
      const langRaw = (fence[1] ?? '').trim().toLowerCase();
      const lang = /^[a-z0-9-]{1,16}$/.test(langRaw) ? langRaw : '';
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !/^ {0,3}```\s*$/.test(lines[i] ?? '')) {
        codeLines.push(lines[i] ?? '');
        i += 1;
      }
      if (i < lines.length) i += 1;
      const cls = lang !== '' ? ` class="language-${lang}"` : '';
      out += `<pre><code${cls}>${escapeHtml(codeLines.join('\n'))}</code></pre>`;
      continue;
    }

    if (HR_RE.test(line)) {
      out += '<hr>';
      i += 1;
      continue;
    }

    if (isTableStart(lines, i)) {
      const table = renderTable(lines, i);
      out += table.html;
      i = table.next;
      continue;
    }

    const heading = HEADING_RE.exec(line);
    if (heading) {
      const level = Math.min(4, (heading[1] ?? '#').length);
      out += `<h${level}>${renderInline(heading[2] ?? '', 0)}</h${level}>`;
      i += 1;
      continue;
    }

    if (BLOCKQUOTE_RE.test(line)) {
      const innerLines: string[] = [];
      while (i < lines.length && BLOCKQUOTE_RE.test(lines[i] ?? '')) {
        innerLines.push(BLOCKQUOTE_RE.exec(lines[i] ?? '')?.[1] ?? '');
        i += 1;
      }
      out += `<blockquote>${renderBlocks(innerLines.join('\n'), depth + 1)}</blockquote>`;
      continue;
    }

    if (UL_RE.test(line)) {
      const items: string[] = [];
      while (i < lines.length && UL_RE.test(lines[i] ?? '')) {
        items.push(`<li>${renderInline(UL_RE.exec(lines[i] ?? '')?.[1] ?? '', 0)}</li>`);
        i += 1;
      }
      out += `<ul>${items.join('')}</ul>`;
      continue;
    }

    if (OL_RE.test(line)) {
      const items: string[] = [];
      while (i < lines.length && OL_RE.test(lines[i] ?? '')) {
        items.push(`<li>${renderInline(OL_RE.exec(lines[i] ?? '')?.[1] ?? '', 0)}</li>`);
        i += 1;
      }
      out += `<ol>${items.join('')}</ol>`;
      continue;
    }

    const paragraph: string[] = [line];
    i += 1;
    while (
      i < lines.length &&
      (lines[i] ?? '').trim() !== '' &&
      !isBlockStart(lines[i] ?? '') &&
      !isTableStart(lines, i)
    ) {
      paragraph.push(lines[i] ?? '');
      i += 1;
    }
    out += `<p>${paragraph.map((item) => renderInline(item, 0)).join('<br>')}</p>`;
  }
  return out;
}

export function renderSafeRichText(source: string): string {
  const cleaned = stripInvisible(String(source ?? '')).replace(/\u0000/g, '');
  return renderBlocks(cleaned, 0);
}

/* ------------------------------------------------------------------ */
/* 粘贴 HTML → 安全 Markdown 源（白名单重建）                            */
/* ------------------------------------------------------------------ */

function fromDomNode(node: Node): HtmlNode | null {
  if (node.nodeType === 3) return { type: 'text', text: node.nodeValue ?? '' };
  if (node.nodeType !== 1) return null;
  const element = node as Element;
  const attrs: Record<string, string> = {};
  for (const attr of Array.from(element.attributes)) {
    attrs[attr.name.toLowerCase()] = attr.value;
  }
  const children: HtmlNode[] = [];
  for (const child of Array.from(element.childNodes)) {
    const converted = fromDomNode(child);
    if (converted !== null) children.push(converted);
  }
  return { type: 'element', tag: element.tagName.toLowerCase(), attrs, children };
}

function parseHtmlString(html: string): HtmlNode[] {
  const root: HtmlNode = { type: 'element', tag: '#root', children: [] };
  const stack: HtmlNode[] = [root];
  const len = html.length;
  let i = 0;
  while (i < len) {
    if (html.startsWith('<!--', i)) {
      const end = html.indexOf('-->', i + 4);
      i = end === -1 ? len : end + 3;
      continue;
    }
    if (html.startsWith('<![CDATA[', i)) {
      const end = html.indexOf(']]>', i + 9);
      i = end === -1 ? len : end + 3;
      continue;
    }
    if (html.startsWith('<!', i) || html.startsWith('<?', i)) {
      const end = html.indexOf('>', i + 2);
      i = end === -1 ? len : end + 1;
      continue;
    }
    if (html[i] === '<') {
      const tag = scanTag(html, i);
      if (tag !== null) {
        if (tag.closing) {
          for (let s = stack.length - 1; s > 0; s -= 1) {
            if (stack[s]?.tag === tag.name) {
              stack.length = s;
              break;
            }
          }
          i = tag.end;
          continue;
        }
        const element: HtmlNode = {
          type: 'element',
          tag: tag.name,
          attrs: parseAttributes(tag.attrsText),
          children: [],
        };
        stack[stack.length - 1]?.children?.push(element);
        i = tag.end;
        if (RAW_TEXT_TAGS.has(tag.name) && !tag.selfClosing) {
          const closeRe = new RegExp(`</${tag.name}\\s*>`, 'i');
          const rest = html.slice(i);
          const match = closeRe.exec(rest);
          const content = match ? rest.slice(0, match.index) : rest;
          if (content !== '') element.children?.push({ type: 'text', text: decodeHtmlEntities(content) });
          i = match ? i + match.index + match[0].length : len;
          continue;
        }
        if (!VOID_TAGS.has(tag.name) && !tag.selfClosing) stack.push(element);
        continue;
      }
    }
    let next = html.indexOf('<', i + 1);
    if (next === -1) next = len;
    if (next === i) next = i + 1;
    const rawText = html.slice(i, next);
    if (rawText !== '') {
      stack[stack.length - 1]?.children?.push({ type: 'text', text: decodeHtmlEntities(rawText) });
    }
    i = next;
  }
  return root.children ?? [];
}

function textContentOf(node: HtmlNode): string {
  if (node.type === 'text') return node.text ?? '';
  return (node.children ?? []).map(textContentOf).join('');
}

function listItemLines(node: HtmlNode): string[] {
  const lines: string[] = [];
  for (const child of node.children ?? []) {
    if (child.type === 'element' && child.tag === 'li') {
      const content = nodesToMarkdown(child.children ?? []).trim();
      if (content !== '') lines.push(content);
    } else if (child.type === 'element') {
      lines.push(...listItemLines(child));
    }
  }
  return lines;
}

function tableRows(node: HtmlNode): string[] {
  const rows: string[] = [];
  const visit = (current: HtmlNode): void => {
    if (current.type === 'element' && current.tag === 'tr') {
      const cells: string[] = [];
      for (const cell of current.children ?? []) {
        if (cell.type === 'element' && (cell.tag === 'td' || cell.tag === 'th')) {
          cells.push(nodesToMarkdown(cell.children ?? []).trim().replace(/\n+/g, ' '));
        }
      }
      if (cells.length > 0) rows.push(cells.join(' | '));
      return;
    }
    for (const child of current.children ?? []) visit(child);
  };
  visit(node);
  return rows;
}

function wrapInlineCode(content: string): string {
  if (content.includes('`')) return `\`\` ${content} \`\``;
  return `\`${content}\``;
}

function nodesToMarkdown(nodes: HtmlNode[], inPre = false): string {
  let out = '';
  for (const node of nodes) out += nodeToMarkdown(node, inPre);
  return out;
}

function nodeToMarkdown(node: HtmlNode, inPre = false): string {
  if (node.type === 'text') {
    const text = stripInvisible(node.text ?? '');
    return inPre ? text : text;
  }
  const tag = node.tag ?? '';
  if (DANGER_TAGS.has(tag)) return '';
  const children = node.children ?? [];
  const inner = (): string => nodesToMarkdown(children, inPre);

  switch (tag) {
    case 'b':
    case 'strong': {
      const content = inner().trim();
      return content === '' ? '' : `**${content}**`;
    }
    case 'i':
    case 'em': {
      const content = inner().trim();
      return content === '' ? '' : `*${content}*`;
    }
    case 's':
    case 'strike':
    case 'del': {
      const content = inner().trim();
      return content === '' ? '' : `~~${content}~~`;
    }
    case 'u':
    case 'ins':
      return `<u>${inner()}</u>`;
    case 'code': {
      const content = stripInvisible(textContentOf(node));
      return content === '' ? '' : wrapInlineCode(content);
    }
    case 'pre': {
      const codeChild = children.find((child) => child.type === 'element' && child.tag === 'code');
      let lang = '';
      const cls = codeChild?.attrs?.['class'] ?? '';
      const clsMatch = /^language-([a-z0-9-]{1,16})$/i.exec(cls.trim());
      if (clsMatch) lang = (clsMatch[1] ?? '').toLowerCase();
      const body = stripInvisible(textContentOf(codeChild ?? node))
        .replace(/\r\n?/g, '\n')
        .replace(/\n+$/, '');
      return `\n\`\`\`${lang}\n${body}\n\`\`\`\n`;
    }
    case 'br':
      return '\n';
    case 'p':
    case 'div':
    case 'section':
    case 'article':
    case 'header':
    case 'footer': {
      const content = inner().trim();
      return content === '' ? '\n' : `${content}\n\n`;
    }
    case 'h1':
    case 'h2':
    case 'h3':
    case 'h4':
    case 'h5':
    case 'h6': {
      const level = Math.min(4, Number(tag.slice(1)) || 4);
      const content = inner().trim();
      return content === '' ? '' : `${'#'.repeat(level)} ${content}\n\n`;
    }
    case 'blockquote': {
      const content = inner().trim();
      if (content === '') return '';
      return `${content
        .split('\n')
        .map((line) => `> ${line}`)
        .join('\n')}\n\n`;
    }
    case 'ul': {
      const items = listItemLines(node);
      return items.length === 0 ? '' : `${items.map((item) => `- ${item}`).join('\n')}\n\n`;
    }
    case 'ol': {
      const items = listItemLines(node);
      return items.length === 0 ? '' : `${items.map((item, index) => `${index + 1}. ${item}`).join('\n')}\n\n`;
    }
    case 'li':
      return inner();
    case 'a': {
      const content = inner().trim();
      const rawHref = node.attrs?.['href'];
      const url = rawHref !== undefined ? sanitizeUrl(rawHref) : null;
      if (url !== null && content !== '') return `[${content}](${url})`;
      return content;
    }
    case 'span': {
      const content = inner();
      const rawStyle = node.attrs?.['style'];
      const style = rawStyle !== undefined ? sanitizeStyle(rawStyle) : null;
      if (style === null) return content;
      const safeStyle = style.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
      return `<span style="${safeStyle}">${content}</span>`;
    }
    case 'hr':
      return '---\n\n';
    case 'table': {
      const rows = tableRows(node);
      if (rows.length === 0) return inner();
      return `${rows.join('\n')}\n\n`;
    }
    case 'tr':
      return `${tableRows(node).join('\n')}\n`;
    case 'td':
    case 'th':
      return inner();
    default:
      return inner();
  }
}

export function sanitizePastedHtml(html: string): string {
  const input = String(html ?? '');
  let nodes: HtmlNode[];
  const Parser = typeof DOMParser !== 'undefined' ? DOMParser : undefined;
  if (Parser !== undefined) {
    try {
      const doc = new Parser().parseFromString(input, 'text/html');
      nodes = [];
      for (const child of Array.from(doc.body?.childNodes ?? [])) {
        const converted = fromDomNode(child);
        if (converted !== null) nodes.push(converted);
      }
    } catch {
      nodes = parseHtmlString(input);
    }
  } else {
    nodes = parseHtmlString(input);
  }
  let markdown = nodesToMarkdown(nodes);
  markdown = stripInvisible(markdown).replace(/\u0000/g, '').replace(/\r\n?/g, '\n');
  markdown = markdown.replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim();
  return truncateUtf8Bytes(markdown, RICH_MAX_BYTES);
}

export function sanitizePastedText(text: string): string {
  let value = stripInvisible(String(text ?? '')).replace(/\u0000/g, '');
  value = value.replace(/\r\n?/g, '\n');
  return truncateUtf8Bytes(value, RICH_MAX_BYTES);
}
