/**
 * 2.3 预览内容解析工具：CSV 安全表格 + 轻量 Markdown 渲染。
 *
 * 约束：
 *  - CSV 限制 ≤2000 行 / ≤50 列，超限截断并返回提示标记；
 *  - Markdown 先转义 HTML 再做最小语法替换（标题/粗体/斜体/代码块/行内代码/列表/引用/链接/分隔线），
 *    禁止把原文未转义内容交给 v-html；链接只允许 http(s) / mailto。
 */

export interface CsvParseResult {
  rows: string[][];
  /** 总行数超过上限被截断。 */
  rowTruncated: boolean;
  /** 某行列数超过上限被截断。 */
  colTruncated: boolean;
}

export const CSV_MAX_ROWS = 2000;
export const CSV_MAX_COLS = 50;

/** 解析 CSV 文本（支持引号字段、转义引号、引号内逗号/换行、CRLF/LF）。 */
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
    if (row.length < CSV_MAX_COLS) {
      row.push(field);
    } else {
      colTruncated = true;
    }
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
    const char = text[i];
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
  // 去掉末尾仅由换行产生的空行之外的多余列不处理；允许保留空行供用户判断格式。
  return { rows, rowTruncated, colTruncated };
}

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
  result = result.replace(/`([^`]+)`/g, (_match, code: string) => {
    const index = codeStore.length;
    // line 已经过 escapeHtml，此处避免二次转义。
    codeStore.push(`<code>${code}</code>`);
    return `\u0000CODE${index}\u0000`;
  });
  result = result.replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_match, label: string, url: string) => {
    const href = safeUrl(url);
    if (href === null) return label;
    return `<a href="${href}" target="_blank" rel="noopener noreferrer">${label}</a>`;
  });
  result = result.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  result = result.replace(/__([^_]+)__/g, '<strong>$1</strong>');
  result = result.replace(/(^|[^*])\*([^*\s][^*]*)\*/g, '$1<em>$2</em>');
  result = result.replace(/(^|[^_\w])_([^_\s][^_]*)_/g, '$1<em>$2</em>');
  result = result.replace(/~~([^~]+)~~/g, '<del>$1</del>');
  result = result.replace(/\u0000CODE(\d+)\u0000/g, (_match, index: string) => codeStore[Number(index)] ?? '');
  return result;
}

/** 轻量 Markdown → 安全 HTML（输入先整体 HTML 转义）。 */
function splitMdTableRow(line: string): string[] | null {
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

function mdTableDelimiter(line: string, columns: number): Array<'left' | 'center' | 'right' | null> | null {
  const cells = splitMdTableRow(line);
  if (!cells || cells.length !== columns) return null;
  const aligns: Array<'left' | 'center' | 'right' | null> = [];
  for (const cell of cells) {
    const value = cell.trim();
    if (!/^:?-{1,}:?$/.test(value)) return null;
    const left = value.startsWith(':');
    const right = value.endsWith(':');
    aligns.push(left && right ? 'center' : right ? 'right' : left ? 'left' : null);
  }
  return aligns;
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

    const tableHead = splitMdTableRow(raw);
    const tableAligns = tableHead ? mdTableDelimiter(lines[index + 1] ?? '', tableHead.length) : null;
    if (tableHead && tableAligns) {
      flushParagraph();
      closeList();
      const alignAttr = (align: 'left' | 'center' | 'right' | null): string =>
        align ? ` style="text-align:${align}"` : '';
      const headHtml = tableHead
        .map((cell, col) => `<th${alignAttr(tableAligns[col] ?? null)}>${renderInline(escapeHtml(cell), codeStore)}</th>`)
        .join('');
      let rowIndex = index + 2;
      const bodyRows: string[] = [];
      while (rowIndex < lines.length) {
        const rowRaw = lines[rowIndex] ?? '';
        if (rowRaw.trim() === '' || !rowRaw.includes('|')) break;
        const cells = splitMdTableRow(rowRaw);
        if (!cells || cells.length === 0) break;
        const tds: string[] = [];
        for (let col = 0; col < tableHead.length; col += 1) {
          tds.push(
            `<td${alignAttr(tableAligns[col] ?? null)}>${renderInline(escapeHtml(cells[col] ?? ''), codeStore)}</td>`,
          );
        }
        bodyRows.push(`<tr>${tds.join('')}</tr>`);
        rowIndex += 1;
      }
      html.push(
        `<table><thead><tr>${headHtml}</tr></thead>${bodyRows.length > 0 ? `<tbody>${bodyRows.join('')}</tbody>` : ''}</table>`,
      );
      index = rowIndex;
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

    const unordered = line.match(/^\s*[-*+]\s+(.+)$/);
    const ordered = line.match(/^\s*\d+[.)]\s+(.+)$/);
    if (unordered || ordered) {
      flushParagraph();
      const nextType: 'ul' | 'ol' = unordered ? 'ul' : 'ol';
      if (listType !== nextType) {
        closeList();
        listType = nextType;
        html.push(`<${listType}>`);
      }
      html.push(`<li>${renderInline((unordered ?? ordered)?.[1] ?? '', codeStore)}</li>`);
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
