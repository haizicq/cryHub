/**
 * 安全富文本工具（移动端纯函数，无 DOM 依赖，可在 Node/vitest 直接测试）。
 * 规则逐条对齐 plan/contract-part3（§5 安全 Markdown/HTML 白名单与测试向量）。
 *
 *  - 转义优先：先按 Markdown 行解析，行内仅重建白名单标签；
 *  - script/style/iframe/object/embed/svg/... 等危险元素连同子树丢弃；
 *  - 禁止 on* 事件属性、src/srcset、srcdoc、formaction、xlink:href 等；
 *  - a 仅 http/https/mailto；span 仅受限 style（最多 3 条 / ≤128 字符）；
 *  - <img> / Markdown 图片语法不渲染、不加载远程资源；
 *  - 粘贴内容清理 bidi/零宽控制符；sanitizePastedText 去 NUL 并按 64KiB 截断。
 */

/** 允许渲染的内联标签（输出仅 uni-app rich-text 支持子集；b→strong、i→em 归一化）。 */
export const ALLOWED_INLINE_TAGS: ReadonlySet<string> = new Set([
  'span',
  'b',
  'strong',
  'i',
  'em',
  'u',
  's',
  'del',
  'code',
  'br',
  'a',
  'sub',
  'sup',
]);

/** 危险元素：连同子树整体删除。 */
const DANGEROUS_BLOCK_TAGS = [
  'script',
  'style',
  'iframe',
  'frame',
  'frameset',
  'object',
  'embed',
  'applet',
  'svg',
  'math',
  'template',
  'noscript',
  'noembed',
  'noframes',
  'xmp',
  'plaintext',
  'textarea',
  'title',
  'head',
  'meta',
  'link',
  'base',
  'form',
  'input',
  'button',
  'select',
  'option',
  'video',
  'audio',
  'canvas',
  'source',
  'track',
  'portal',
  'dialog',
  'picture',
  'img',
  'image',
  'use',
  'foreignobject',
];

const DANGEROUS_SET: ReadonlySet<string> = new Set(DANGEROUS_BLOCK_TAGS);

const ALLOWED_STYLE_PROPS: ReadonlySet<string> = new Set([
  'color',
  'background-color',
  'font-weight',
  'font-style',
  'text-decoration',
  'text-decoration-line',
]);

const NAMED_COLORS: ReadonlySet<string> = new Set([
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

const SAFE_URL_PROTOCOLS = ['http:', 'https:', 'mailto:'];
const MAX_PASTE_BYTES = 64 * 1024;

/** HTML 文本转义。 */
export function escapeHtml(input: string): string {
  return String(input ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function escapeAttr(input: string): string {
  return escapeHtml(input).replace(/`/g, '&#96;');
}

/** 解码常见 HTML 实体（用于属性/剪贴板文本）。 */
export function decodeHtmlEntities(input: string): string {
  return String(input ?? '').replace(/&(#x?[0-9a-fA-F]+|[a-zA-Z][a-zA-Z0-9]*);/g, (whole, body: string) => {
    const lower = body.toLowerCase();
    if (lower === 'amp') return '&';
    if (lower === 'lt') return '<';
    if (lower === 'gt') return '>';
    if (lower === 'quot') return '"';
    if (lower === 'apos' || lower === '#39') return "'";
    if (lower === 'nbsp') return ' ';
    if (lower === 'ndash') return '–';
    if (lower === 'mdash') return '—';
    if (lower === 'hellip') return '…';
    if (lower.startsWith('#x')) {
      const code = Number.parseInt(lower.slice(2), 16);
      if (Number.isFinite(code) && code > 0 && code <= 0x10ffff) return String.fromCodePoint(code);
      return whole;
    }
    if (lower.startsWith('#')) {
      const code = Number.parseInt(lower.slice(1), 10);
      if (Number.isFinite(code) && code > 0 && code <= 0x10ffff) return String.fromCodePoint(code);
      return whole;
    }
    return whole;
  });
}

function stripControlChars(value: string): string {
  return value.replace(/[\u0000-\u001f\u007f]+/g, '');
}

/** 去除 bidi/零宽控制符与 NUL（防伪装）。 */
function stripBidiControls(value: string): string {
  return String(value ?? '')
    .replace(/\u0000/g, '')
    .replace(/[\u202A-\u202E\u2066-\u2069\uFEFF]/g, '');
}

/** 按 UTF-8 字节数截断，不截断半个字符。 */
function truncateUtf8Bytes(value: string, maxBytes: number): string {
  const encoder = new TextEncoder();
  if (encoder.encode(value).length <= maxBytes) return value;
  let out = '';
  let bytes = 0;
  for (const ch of value) {
    const len = encoder.encode(ch).length;
    if (bytes + len > maxBytes) break;
    out += ch;
    bytes += len;
  }
  return out;
}

/** 纯文本粘贴净化：去 NUL、去 bidi/零宽控制符、截断到 ≤64KiB（UTF-8）。 */
export function sanitizePastedText(text: string): string {
  const cleaned = stripBidiControls(String(text ?? '')).replace(/\r\n?/g, '\n');
  return truncateUtf8Bytes(cleaned, MAX_PASTE_BYTES);
}

/**
 * 链接白名单：仅 http/https/mailto。
 * 先解码实体、去控制字符/空白再判断协议，防止 `java\tscript:` / `&#106;avascript:` 绕过。
 */
export function isSafeLinkUrl(raw: string): boolean {
  const decoded = stripControlChars(decodeHtmlEntities(String(raw ?? ''))).trim();
  if (!decoded) return false;
  const compact = decoded.replace(/[\s\u0000-\u001f\u007f]+/g, '').toLowerCase();
  if (compact.startsWith('//') || compact.startsWith('\\\\') || compact.startsWith('/\\')) return false;
  const colon = compact.indexOf(':');
  if (colon < 0) return false;
  const scheme = compact.slice(0, colon + 1);
  if (!SAFE_URL_PROTOCOLS.includes(scheme)) return false;
  if (scheme === 'mailto:') return compact.length > 'mailto:'.length;
  return /^https?:\/\/[^/?#\s]+/i.test(compact);
}

/** 归一化可放入 href 的安全 URL（无危险字符）；非法返回空串。 */
export function sanitizeLinkUrl(raw: string): string {
  if (!isSafeLinkUrl(raw)) return '';
  const decoded = stripControlChars(decodeHtmlEntities(String(raw ?? ''))).trim();
  return decoded.replace(/\s+/g, '');
}

function isAllowedColor(value: string): boolean {
  const v = value.trim().toLowerCase();
  if (NAMED_COLORS.has(v)) return true;
  if (/^#[0-9a-f]{3}$/.test(v) || /^#[0-9a-f]{6}$/.test(v) || /^#[0-9a-f]{8}$/.test(v)) return true;
  const rgb = /^rgba?\(\s*([^)]*)\)$/.exec(v);
  if (!rgb) return false;
  const parts = rgb[1]!.split(',').map((p) => p.trim());
  if (parts.length !== 3 && parts.length !== 4) return false;
  for (let i = 0; i < 3; i += 1) {
    if (!/^\d{1,3}$/.test(parts[i]!)) return false;
    const n = Number(parts[i]);
    if (!Number.isInteger(n) || n < 0 || n > 255) return false;
  }
  if (parts.length === 4) {
    const a = parts[3]!;
    if (!/^(?:0|1|0?\.\d+|1\.0+)$/.test(a)) return false;
    const n = Number(a);
    if (!Number.isFinite(n) || n < 0 || n > 1) return false;
  }
  return true;
}

/**
 * 净化内联样式（整属性判定）：只允许白名单属性与受限值，最多 3 条、总长 ≤128。
 * 出现 url(/expression/var(/@/\//!important 或任何不在白名单的值 → 丢弃整个 style（返回空串）。
 * 输出规范化：`prop:value`，以 `; ` 分隔。
 */
export function sanitizeInlineStyle(raw: string): string {
  const src = String(raw ?? '');
  if (!src || src.length > 2048) return '';
  const lowerRaw = src.toLowerCase();
  if (
    /(url\s*\(|expression|var\s*\(|@|\\|!important|javascript:|vbscript:|data:)/i.test(lowerRaw)
  ) {
    return '';
  }
  const declarations: string[] = [];
  for (const part of src.split(';')) {
    if (!part.trim()) continue;
    const idx = part.indexOf(':');
    if (idx < 0) return '';
    const prop = part.slice(0, idx).trim().toLowerCase();
    const value = part.slice(idx + 1).trim();
    if (!prop || !value) return '';
    if (!ALLOWED_STYLE_PROPS.has(prop)) return '';
    if (/[<>{};\u0000-\u001f]/.test(value) || value.length > 80) return '';
    let ok = false;
    if (prop === 'color' || prop === 'background-color') {
      ok = isAllowedColor(value);
    } else if (prop === 'font-weight') {
      ok = /^(bold|bolder|normal)$/i.test(value);
    } else if (prop === 'font-style') {
      ok = /^(normal|italic|oblique)$/i.test(value);
    } else if (prop === 'text-decoration' || prop === 'text-decoration-line') {
      const tokens = value.toLowerCase().split(/\s+/);
      ok =
        tokens.length >= 1 &&
        tokens.length <= 2 &&
        tokens.every((t) => t === 'underline' || t === 'line-through' || t === 'none') &&
        !(tokens.includes('none') && tokens.length > 1);
    }
    if (!ok) return '';
    declarations.push(`${prop}:${value.trim()}`);
    if (declarations.length > 3) return '';
  }
  const out = declarations.join('; ');
  if (!out || out.length > 128) return '';
  return out;
}

/** 解析标签属性（仅用于提取白名单属性，其余全部丢弃）。 */
function parseAttrs(rawAttrs: string): Array<{ name: string; value: string }> {
  const attrs: Array<{ name: string; value: string }> = [];
  const re = /([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+))/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(rawAttrs)) !== null) {
    attrs.push({ name: m[1]!.toLowerCase(), value: m[2] ?? m[3] ?? m[4] ?? '' });
  }
  return attrs;
}

/** 清理允许标签的属性，返回安全属性串（含前导空格）或空串。 */
function sanitizeTagAttributes(tag: string, rawAttrs: string): string {
  const attrs = parseAttrs(rawAttrs);
  if (tag === 'span') {
    const styleAttr = attrs.find((a) => a.name === 'style');
    if (!styleAttr) return '';
    const safe = sanitizeInlineStyle(styleAttr.value);
    return safe ? ` style="${escapeAttr(safe)}"` : '';
  }
  if (tag === 'a') {
    const hrefAttr = attrs.find((a) => a.name === 'href');
    const href = hrefAttr ? sanitizeLinkUrl(hrefAttr.value) : '';
    if (!href) return '';
    return ` href="${escapeAttr(href)}" target="_blank" rel="noopener noreferrer nofollow"`;
  }
  if (tag === 'code') {
    const classAttr = attrs.find((a) => a.name === 'class');
    if (!classAttr) return '';
    const m = /^language-([a-z0-9-]{1,16})$/.exec(classAttr.value.trim());
    return m ? ` class="language-${escapeAttr(m[1]!)}"` : '';
  }
  return '';
}

/** 删除危险元素（含子树）、HTML 注释与 CDATA；未闭合的危险起始标签也删除。 */
function stripDangerousBlocks(input: string): string {
  let out = String(input ?? '');
  for (let round = 0; round < 10; round += 1) {
    const before = out;
    out = out.replace(/<!--[\s\S]*?-->/g, '');
    out = out.replace(/<!\[CDATA\[[\s\S]*?\]\]>/gi, '');
    for (const tag of DANGEROUS_BLOCK_TAGS) {
      const pair = new RegExp(`<${tag}\\b[^>]*>[\\s\\S]*?<\\/${tag}\\s*>`, 'gi');
      out = out.replace(pair, '');
      const stray = new RegExp(`<\\/?${tag}\\b[^>]*\\/?>`, 'gi');
      out = out.replace(stray, '');
    }
    if (out === before) break;
  }
  return out;
}

function parseTagToken(token: string): { closing: boolean; name: string; attrs: string; selfClosing: boolean } | null {
  // 拒绝注释/声明与含 NUL 的异常 token
  if (/^<\s*[!?]/.test(token) || token.includes('\u0000')) return null;
  const m = /^<\s*(\/?)\s*([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)\s*>$/.exec(token);
  if (!m) return null;
  return {
    closing: m[1] === '/',
    name: m[2]!.toLowerCase(),
    attrs: m[3] ?? '',
    selfClosing: m[4] === '/',
  };
}

function formatEmphasis(escaped: string): string {
  let s = escaped;
  s = s.replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>');
  s = s.replace(/__([^_\n]+?)__/g, '<strong>$1</strong>');
  s = s.replace(/~~([^~\n]+?)~~/g, '<del>$1</del>');
  s = s.replace(/(^|[^*])\*([^*\n]+?)\*(?!\*)/g, '$1<em>$2</em>');
  s = s.replace(/(^|[^_\w])_([^_\n]+?)_(?![_\w])/g, '$1<em>$2</em>');
  return s;
}

/** 处理纯文本片段中的 Markdown 图片降级、链接与强调（输出均为安全 HTML）。 */
function renderTextSegment(raw: string): string {
  let out = '';
  let last = 0;
  // ![](url) 图片语法一律降级为 [alt] 纯文本；[text](url) 走安全链接白名单。
  const linkRe = /(!?)\[([^\]\n]*)\]\(([^)\s]*)\)/g;
  let m: RegExpExecArray | null;
  while ((m = linkRe.exec(raw)) !== null) {
    out += formatEmphasis(escapeHtml(raw.slice(last, m.index)));
    const isImage = m[1] === '!';
    const label = formatEmphasis(escapeHtml(m[2] ?? ''));
    const href = isImage ? '' : sanitizeLinkUrl(m[3] ?? '');
    if (isImage) {
      out += escapeHtml(`[${m[2] ?? ''}]`);
    } else if (href) {
      out += `<a href="${escapeAttr(href)}" target="_blank" rel="noopener noreferrer nofollow">${label || escapeHtml(href)}</a>`;
    } else {
      out += label;
    }
    last = m.index + m[0].length;
  }
  out += formatEmphasis(escapeHtml(raw.slice(last)));
  return out;
}

/** 渲染非行内代码片段：白名单 HTML 重建 + Markdown 链接/强调。 */
function renderInlineSegment(segment: string): string {
  const input = stripDangerousBlocks(segment);
  const out: string[] = [];
  const openStack: string[] = [];
  const tokenRe = /<[^>]*>|[^<]+/g;
  let m: RegExpExecArray | null;
  let cursor = 0;
  while ((m = tokenRe.exec(input)) !== null) {
    if (m.index > cursor) out.push(renderTextSegment(input.slice(cursor, m.index)));
    cursor = m.index + m[0].length;
    const token = m[0];
    if (!token.startsWith('<')) {
      out.push(renderTextSegment(token));
      continue;
    }
    const parsed = parseTagToken(token);
    if (!parsed) {
      out.push(escapeHtml(token));
      continue;
    }
    const { closing, name, attrs } = parsed;
    if (DANGEROUS_SET.has(name)) continue;
    if (!ALLOWED_INLINE_TAGS.has(name)) continue; // 未知标签：去掉标签，保留子文本
    if (name === 'br') {
      if (!closing) out.push('<br />');
      continue;
    }
    const outName = name === 'b' ? 'strong' : name === 'i' ? 'em' : name;
    if (closing) {
      const idx = openStack.lastIndexOf(outName);
      if (idx >= 0) {
        while (openStack.length > idx) out.push(`</${openStack.pop()!}>`);
      }
      continue;
    }
    if (outName === 'a') {
      const safeAttrs = sanitizeTagAttributes('a', attrs);
      if (!safeAttrs) continue; // 无安全 href → 只保留内部文本
      out.push(`<a${safeAttrs}>`);
      openStack.push('a');
      continue;
    }
    const safeAttrs = outName === 'span' || outName === 'code' ? sanitizeTagAttributes(outName, attrs) : '';
    out.push(`<${outName}${safeAttrs}>`);
    openStack.push(outName);
  }
  if (cursor < input.length) out.push(renderTextSegment(input.slice(cursor)));
  while (openStack.length > 0) out.push(`</${openStack.pop()!}>`);
  return out.join('');
}

/** 渲染行内内容：先保护行内代码，再处理白名单 HTML / Markdown。 */
function renderInline(source: string): string {
  const out: string[] = [];
  const codeRe = /(`+)([\s\S]*?)\1/g;
  let cursor = 0;
  let m: RegExpExecArray | null;
  while ((m = codeRe.exec(source)) !== null) {
    if (m.index > cursor) out.push(renderInlineSegment(source.slice(cursor, m.index)));
    out.push(`<code>${escapeHtml(m[2] ?? '')}</code>`);
    cursor = m.index + m[0].length;
  }
  if (cursor < source.length) out.push(renderInlineSegment(source.slice(cursor)));
  return out.join('');
}

function isBlockStart(line: string): boolean {
  return (
    /^\s*(?:```|~~~)/.test(line) ||
    /^#{1,6}\s+/.test(line) ||
    /^\s*>\s?/.test(line) ||
    /^\s*[-*+]\s+/.test(line) ||
    /^\s*\d+[.)]\s+/.test(line) ||
    /^\s*([-*_])(?:\s*\1){2,}\s*$/.test(line)
  );
}

const TABLE_DELIM_CELL_RE = /^:?-{1,}:?$/;

type TableAlign = 'left' | 'center' | 'right' | null;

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

function parseTableDelimiter(line: string, columns: number): TableAlign[] | null {
  const cells = splitTableRow(line);
  if (!cells || cells.length !== columns) return null;
  const aligns: TableAlign[] = [];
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

function tableAlignAttr(align: TableAlign): string {
  return align ? ` align="${align}"` : '';
}

function renderTable(lines: string[], start: number): { html: string; next: number } {
  const headCells = splitTableRow(lines[start] ?? '') ?? [];
  const aligns = parseTableDelimiter(lines[start + 1] ?? '', headCells.length) ?? [];
  const head = headCells
    .map((cell, col) => `<th${tableAlignAttr(aligns[col] ?? null)}>${renderInline(cell)}</th>`)
    .join('');
  let i = start + 2;
  const rows: string[] = [];
  while (i < lines.length) {
    const raw = lines[i] ?? '';
    if (raw.trim() === '' || !raw.includes('|')) break;
    if (/^\s*(?:```|~~~|#{1,6}\s|>)/.test(raw) || /^\s*([-*_])(?:\s*\1){2,}\s*$/.test(raw)) break;
    const cells = splitTableRow(raw);
    if (!cells || cells.length === 0) break;
    const tds: string[] = [];
    for (let col = 0; col < headCells.length; col += 1) {
      tds.push(`<td${tableAlignAttr(aligns[col] ?? null)}>${renderInline(cells[col] ?? '')}</td>`);
    }
    rows.push(`<tr>${tds.join('')}</tr>`);
    i += 1;
  }
  const body = rows.length > 0 ? `<tbody>${rows.join('')}</tbody>` : '';
  return { html: `<table><thead><tr>${head}</tr></thead>${body}</table>`, next: i };
}

function renderBlocks(lines: string[]): string {
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i]!;
    if (!line.trim()) {
      i += 1;
      continue;
    }
    const fence = /^\s*(```|~~~)\s*([a-zA-Z0-9_+-]*)\s*$/.exec(line);
    if (fence) {
      const marker = fence[1]!;
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !new RegExp(`^\\s*${marker}\\s*$`).test(lines[i]!)) {
        codeLines.push(lines[i]!);
        i += 1;
      }
      if (i < lines.length) i += 1;
      out.push(`<pre><code>${escapeHtml(codeLines.join('\n'))}</code></pre>`);
      continue;
    }
    const heading = /^(#{1,6})\s+(.*)$/.exec(line);
    if (heading) {
      const level = Math.min(4, heading[1]!.length);
      out.push(`<h${level}>${renderInline(heading[2] ?? '')}</h${level}>`);
      i += 1;
      continue;
    }
    if (/^\s*([-*_])(?:\s*\1){2,}\s*$/.test(line)) {
      out.push('<hr />');
      i += 1;
      continue;
    }
    if (isTableStart(lines, i)) {
      const table = renderTable(lines, i);
      out.push(table.html);
      i = table.next;
      continue;
    }
    if (/^\s*>\s?/.test(line)) {
      const quote: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i]!)) {
        quote.push(lines[i]!.replace(/^\s*>\s?/, ''));
        i += 1;
      }
      out.push(`<blockquote>${renderBlocks(quote)}</blockquote>`);
      continue;
    }
    if (/^\s*[-*+]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i]!)) {
        items.push(lines[i]!.replace(/^\s*[-*+]\s+/, ''));
        i += 1;
      }
      out.push(`<ul>${items.map((it) => `<li>${renderInline(it)}</li>`).join('')}</ul>`);
      continue;
    }
    if (/^\s*\d+[.)]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+[.)]\s+/.test(lines[i]!)) {
        items.push(lines[i]!.replace(/^\s*\d+[.)]\s+/, ''));
        i += 1;
      }
      out.push(`<ol>${items.map((it) => `<li>${renderInline(it)}</li>`).join('')}</ol>`);
      continue;
    }
    const para: string[] = [];
    while (i < lines.length && lines[i]!.trim() && !isBlockStart(lines[i]!) && !isTableStart(lines, i)) {
      para.push(lines[i]!);
      i += 1;
    }
    if (para.length === 0) {
      para.push(lines[i]!);
      i += 1;
    }
    out.push(`<p>${para.map((l) => renderInline(l)).join('<br />')}</p>`);
  }
  return out.join('\n');
}

/**
 * 在非围栏代码区域剥离危险元素块（支持跨行 script/style/svg...）；围栏代码块内容原样保留，
 * 由 renderBlocks 统一 escapeHtml 为转义文本。
 */
function stripDangerousOutsideFences(text: string): string[] {
  const lines = text.split('\n');
  const out: string[] = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i]!;
    const fence = /^\s*(```|~~~)/.exec(line);
    if (fence) {
      const marker = fence[1]!;
      out.push(line);
      i += 1;
      while (i < lines.length && !new RegExp(`^\\s*${marker}\\s*$`).test(lines[i]!)) {
        out.push(lines[i]!);
        i += 1;
      }
      if (i < lines.length) {
        out.push(lines[i]!);
        i += 1;
      }
      continue;
    }
    const buf: string[] = [];
    while (i < lines.length && !/^\s*(```|~~~)/.test(lines[i]!)) {
      buf.push(lines[i]!);
      i += 1;
    }
    const cleaned = stripDangerousBlocks(buf.join('\n'));
    out.push(...cleaned.split('\n'));
  }
  return out;
}

/**
 * 渲染消息 Markdown/受限内联 HTML 为安全 HTML 字符串（仅 uni-app rich-text 支持子集标签）。
 * 保证输出不包含 script/iframe/svg/img/on* 属性或 javascript: 链接。
 */
export function renderSafeRichText(source: string): string {
  const text = stripBidiControls(String(source ?? '')).replace(/\r\n?/g, '\n');
  if (!text.trim()) return '';
  return renderBlocks(stripDangerousOutsideFences(text));
}

/* ------------------------------------------------------------------ */
/* 剪贴板 HTML → 安全 Markdown                                          */
/* ------------------------------------------------------------------ */

function extractAttr(attrs: string, name: string): string {
  const re = new RegExp(`${name}\\s*=\\s*(?:"([^"]*)"|'([^']*)'|([^\\s"'=<>\`]+))`, 'i');
  const m = re.exec(attrs);
  if (!m) return '';
  return decodeHtmlEntities(m[1] ?? m[2] ?? m[3] ?? '');
}

/**
 * 把剪贴板 HTML 转成安全 Markdown + 允许的内联 HTML（危险标签/属性/协议全部剥离；<img> 丢弃）。
 * 无 DOMParser 环境同样适用（纯字符串状态机）。
 */
export function sanitizePastedHtml(html: string): string {
  const raw = String(html ?? '');
  if (!/[<>]/.test(raw)) return sanitizePastedText(raw);
  let work = stripDangerousBlocks(stripBidiControls(raw));
  work = work.replace(/<\/?(?:html|body)\b[^>]*>/gi, '');

  let out = '';
  const tokenRe = /<[^>]*>|[^<]+/g;
  let m: RegExpExecArray | null;
  const listStack: Array<{ ordered: boolean; index: number }> = [];
  const linkStack: string[] = [];
  const spanStack: boolean[] = [];
  let preDepth = 0;
  let codeTicks = 0;
  let lastWasCell = false;

  while ((m = tokenRe.exec(work)) !== null) {
    const token = m[0];
    if (!token.startsWith('<')) {
      out += decodeHtmlEntities(token);
      continue;
    }
    const parsed = parseTagToken(token);
    if (!parsed) continue;
    const { closing, name, attrs } = parsed;
    if (DANGEROUS_SET.has(name)) continue;
    if (name === 'br') {
      out += '\n';
      lastWasCell = false;
      continue;
    }
    if (name === 'hr') {
      out += '\n---\n';
      continue;
    }
    if (name === 'p' || name === 'div' || name === 'section' || name === 'article' || name === 'header' || name === 'footer') {
      out += closing ? '\n\n' : out && !out.endsWith('\n') ? '\n' : '';
      continue;
    }
    if (name === 'blockquote') {
      if (closing) out += '\n\n';
      else {
        if (out && !out.endsWith('\n')) out += '\n';
        out += '> ';
      }
      continue;
    }
    if (/^h[1-6]$/.test(name)) {
      if (closing) out += '\n\n';
      else {
        const level = Math.min(4, Number(name[1]));
        out += `\n\n${'#'.repeat(level)} `;
      }
      continue;
    }
    if (name === 'ul' || name === 'ol') {
      if (!closing) {
        listStack.push({ ordered: name === 'ol', index: 0 });
        if (out && !out.endsWith('\n')) out += '\n';
      } else {
        listStack.pop();
        out += '\n';
      }
      continue;
    }
    if (name === 'li') {
      if (!closing) {
        const top = listStack[listStack.length - 1];
        if (top) {
          top.index += 1;
          out = out.replace(/[ \t]+$/, '');
          if (out && !out.endsWith('\n')) out += '\n';
          out += top.ordered ? `${top.index}. ` : '- ';
        } else {
          out += '\n- ';
        }
      } else {
        out = out.replace(/[ \t]+$/, '');
        out += '\n';
      }
      continue;
    }
    if (name === 'pre') {
      if (closing) {
        out = out.replace(/\n$/, '');
        out += '\n```\n';
        preDepth = Math.max(0, preDepth - 1);
      } else {
        if (out && !out.endsWith('\n')) out += '\n';
        out += '```\n';
        preDepth += 1;
      }
      continue;
    }
    if (name === 'code') {
      if (preDepth > 0) continue;
      if (closing) {
        if (codeTicks > 0) {
          out += codeTicks > 1 ? '``' : '`';
          codeTicks = 0;
        }
      } else {
        codeTicks = 1;
        out += '`';
      }
      continue;
    }
    if (name === 'strong' || name === 'b') {
      out += '**';
      continue;
    }
    if (name === 'em' || name === 'i') {
      out += '*';
      continue;
    }
    if (name === 'del' || name === 's' || name === 'strike') {
      out += '~~';
      continue;
    }
    if (name === 'u' || name === 'ins') {
      out += closing ? '</u>' : '<u>';
      continue;
    }
    if (name === 'a') {
      if (!closing) {
        const href = sanitizeLinkUrl(extractAttr(attrs, 'href'));
        linkStack.push(href);
        if (href) out += '[';
      } else {
        const href = linkStack.pop() ?? '';
        if (href) out += `](${href})`;
      }
      continue;
    }
    if (name === 'span') {
      if (!closing) {
        const style = sanitizeInlineStyle(extractAttr(attrs, 'style'));
        if (style) {
          out += `<span style="${style}">`;
          spanStack.push(true);
        } else {
          spanStack.push(false);
        }
      } else if (spanStack.pop() === true) {
        out += '</span>';
      }
      continue;
    }
    if (name === 'table' || name === 'tbody' || name === 'thead' || name === 'tfoot') {
      if (closing && out && !out.endsWith('\n')) out += '\n';
      continue;
    }
    if (name === 'tr') {
      if (closing) {
        out = out.replace(/[ \t]+$/, '');
        out += '\n';
      } else {
        if (out && !out.endsWith('\n')) out += '\n';
      }
      lastWasCell = false;
      continue;
    }
    if (name === 'td' || name === 'th') {
      if (!closing) {
        if (lastWasCell && !out.endsWith('\n') && !out.endsWith(' | ')) out += ' | ';
        else if (!lastWasCell && out && !out.endsWith('\n') && !out.endsWith(' | ')) out += ' | ';
        lastWasCell = true;
      }
      continue;
    }
    // 其他标签：去掉标签本身，保留文本内容
  }
  return normalizePastedMarkdown(out);
}

function normalizePastedMarkdown(markdown: string): string {
  let s = stripBidiControls(markdown).replace(/\r\n?/g, '\n');
  s = s.replace(/[ \t]+\n/g, '\n');
  s = s.replace(/\n{3,}/g, '\n\n');
  s = s.replace(/^\n+|\n+$/g, '');
  return truncateUtf8Bytes(s, MAX_PASTE_BYTES);
}
