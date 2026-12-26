import { describe, expect, it } from 'vitest';
import {
  escapeHtml,
  renderSafeRichText,
  sanitizePastedHtml,
  sanitizePastedText,
  sanitizeInlineStyle,
  isSafeLinkUrl,
  sanitizeLinkUrl,
  decodeHtmlEntities,
} from '@/utils/richtext';
import {
  EMOJI_CATEGORIES,
  EMOJI_GROUPS,
  EMOJI_LIST,
  insertEmoji,
  insertTextAtCursor,
  pushRecentEmoji,
  searchEmoji,
} from '@/utils/emoji';
import {
  IMAGE_ZOOM_MAX,
  IMAGE_ZOOM_MIN,
  clampImagePan,
  clampImageZoom,
  computeContainRect,
  computeImageThumbSize,
  formatZoomPercent,
  layoutImage,
  nextPresetZoom,
  pinchDistance,
  pinchScale,
  stepImageZoom,
  toggleDoubleTapZoom,
} from '@/utils/imagePreview';

const COMMON_FORBIDDEN = [
  '<script',
  '<iframe',
  '<object',
  '<embed',
  '<svg',
  '<math',
  '<style',
  '<link',
  '<img',
  '<form',
  '<input',
  'onerror',
  'onload',
  'onmouseover',
  'onclick',
  'srcdoc',
  'javascript:',
  'vbscript:',
  'data:text/html',
  'url(',
];

function assertNoDangerous(output: string): void {
  const lower = output.toLowerCase();
  for (const bad of COMMON_FORBIDDEN) expect(lower).not.toContain(bad);
}

describe('安全富文本：Markdown 渲染', () => {
  it('基础 Markdown 语法渲染为安全 HTML', () => {
    expect(renderSafeRichText('**加粗** 与 *斜体* 与 ~~删除~~')).toContain('<strong>加粗</strong>');
    expect(renderSafeRichText('**加粗** 与 *斜体* 与 ~~删除~~')).toContain('<em>斜体</em>');
    expect(renderSafeRichText('~~删除~~')).toContain('<del>删除</del>');
    expect(renderSafeRichText('# 标题')).toContain('<h1>标题</h1>');
    expect(renderSafeRichText('##### 五级标题')).toContain('<h4>五级标题</h4>');
    expect(renderSafeRichText('- a\n- b')).toContain('<ul><li>a</li><li>b</li></ul>');
    expect(renderSafeRichText('1. one\n2. two')).toContain('<ol><li>one</li><li>two</li></ol>');
    expect(renderSafeRichText('> 引用')).toContain('<blockquote>');
    expect(renderSafeRichText('a\nb')).toContain('a<br />b');
    expect(renderSafeRichText('---')).toContain('<hr />');
  });

  it('GFM 表格渲染为 table/thead/tbody 并保留列对齐与行内格式', () => {
    const md = [
      '用途 | 算法 | 参数 | 来源',
      '--- | :---: | --- | ---:',
      '密码派生 | Argon2id | m=64 MiB, t=3, p=2, out=32B, salt=32B | golang.org/x/crypto/argon2',
      '**校驗** | <script>x</script>sha256 | a | b',
    ].join('\n');
    const html = renderSafeRichText(md);
    expect(html).toContain('<table><thead><tr>');
    expect(html).toContain('<th>用途</th>');
    expect(html).toContain('<th align="center">算法</th>');
    expect(html).toContain('<th align="right">来源</th>');
    expect(html).toContain('<tbody><tr><td>密码派生</td>');
    expect(html).toContain('<td align="center">Argon2id</td>');
    expect(html).toContain('<td>m=64 MiB, t=3, p=2, out=32B, salt=32B</td>');
    expect(html).toContain('<td align="right">golang.org/x/crypto/argon2</td>');
    expect(html).toContain('<strong>校驗</strong>');
    assertNoDangerous(html);
  });

  it('代码：围栏代码块原样转义（含 <script>），行内代码转义', () => {
    const fenced = renderSafeRichText('```\nconst a = 1 < 2;\n<script>alert(1)</script>\n```');
    expect(fenced).toContain('<pre><code>');
    expect(fenced).toContain('&lt;script&gt;alert(1)&lt;/script&gt;');
    expect(fenced).not.toContain('<script>');
    const inline = renderSafeRichText('行内 `code <tag>` 与 `<b>`');
    expect(inline).toContain('<code>code &lt;tag&gt;</code>');
    expect(inline).toContain('<code>&lt;b&gt;</code>');
    const lang = renderSafeRichText('<code class="language-ts" onclick="x">x</code>');
    expect(lang).toContain('<code class="language-ts">x</code>');
    expect(lang).not.toContain('onclick');
    const badClass = renderSafeRichText('<code class="evil&quot; onclick=x">y</code>');
    expect(badClass).not.toContain('onclick');
    expect(badClass).not.toContain('evil');
  });

  it('白名单内联 HTML：b→strong、i→em、u/span/a 重建，未知标签仅留文本', () => {
    expect(renderSafeRichText('<b>粗</b>')).toBe('<p><strong>粗</strong></p>');
    expect(renderSafeRichText('<i>斜</i>')).toBe('<p><em>斜</em></p>');
    expect(renderSafeRichText('<u>下划线</u>')).toContain('<u>下划线</u>');
    expect(renderSafeRichText('<sub>1</sub><sup>2</sup>')).toContain('<sub>1</sub><sup>2</sup>');
    expect(renderSafeRichText('<div>hello</div>')).toBe('<p>hello</p>');
  });

  it('链接白名单：http/https/mailto 保留，危险协议剥离为纯文本', () => {
    const ok = renderSafeRichText('[官网](https://example.com/a?b=1&c=2)');
    expect(ok).toContain('href="https://example.com/a?b=1&amp;c=2"');
    expect(ok).toContain('target="_blank"');
    expect(ok).toContain('rel="noopener noreferrer nofollow"');
    expect(renderSafeRichText('[邮件](mailto:a@b.com)')).toContain('href="mailto:a@b.com"');

    const attacks = [
      '[x](javascript:alert(1))',
      '[x](JaVaScRiPt:alert(1))',
      '[x](&#106;avascript:alert(1))',
      '[x](java\tscript:alert(1))',
      '[x](data:text/html;base64,PHNjcmlwdD4=)',
      '[x](vbscript:msgbox(1))',
      '[x](//evil.example/x)',
      '[x](file:///etc/passwd)',
      '[x](blob:https://evil/x)',
      '[x](about:blank)',
    ];
    for (const src of attacks) {
      const html = renderSafeRichText(src);
      expect(html).not.toContain('href=');
      expect(html).toContain('x');
      assertNoDangerous(html);
    }
    expect(isSafeLinkUrl('https://example.com')).toBe(true);
    expect(isSafeLinkUrl('http://localhost:8080')).toBe(true);
    expect(isSafeLinkUrl('mailto:u@example.com')).toBe(true);
    expect(isSafeLinkUrl('javascript:alert(1)')).toBe(false);
    expect(sanitizeLinkUrl(' javascript:alert(1) ')).toBe('');

    const aTag = renderSafeRichText('<a href="https://ok.example" onclick="evil()">ok</a>');
    expect(aTag).toContain('href="https://ok.example"');
    expect(aTag).toContain('>ok</a>');
    expect(aTag).not.toContain('onclick');
    expect(aTag).not.toContain('evil()');
  });

  it('Markdown 图片语法不生成 <img>，降级为 [alt] 文本', () => {
    const html = renderSafeRichText('![秘密](https://evil.example/x.png) **后文**');
    expect(html.toLowerCase()).not.toContain('<img');
    expect(html).not.toContain('https://evil.example');
    expect(html).toContain('[秘密]');
    expect(html).toContain('<strong>后文</strong>');
    assertNoDangerous(html);
  });

  it('§5.5 恶意向量：renderSafeRichText 输出不含危险标签/属性/协议', () => {
    const vectors = [
      '<script>alert(1)</script>',
      '<img src=x onerror=alert(1)>',
      '<svg onload=alert(1)></svg>',
      '<iframe src="https://evil"></iframe>',
      '<object data="x"></object>',
      '<embed src="x">',
      '<a href="javascript:alert(1)">x</a>',
      '<a href="  java\tscript:alert(1)">x</a>',
      '<a href="JaVaScRiPt:alert(1)">x</a>',
      '<span style="background:url(javascript:alert(1))">x</span>',
      '<div onmouseover=alert(1)>x</div>',
      '<style>@import url(https://evil)</style>',
      '<link rel=stylesheet href=x>',
      '<math><mtext><script>alert(1)</script></mtext></math>',
      '<!-- comment -->',
      '<![CDATA[<script>alert(1)</script>]]>',
      '<a href="data:text/html,<script>alert(1)</script>">x</a>',
      '<img src="https://evil/x.png">',
      '<svg><script>alert(1)</script></svg>',
      '<noscript><p title="</noscript><img src=x onerror=alert(1)>">',
      '**<script>alert(1)</script>bold**',
      '<scr<script>ipt>alert(1)</scr</script>ipt>',
    ];
    for (const src of vectors) {
      const html = renderSafeRichText(src);
      assertNoDangerous(html);
      expect(html).not.toContain('alert(1)');
    }
    // 对应文字仍以转义/纯文本保留
    expect(renderSafeRichText('<div onmouseover=alert(1)>x</div>')).toContain('x');
    expect(renderSafeRichText('<a href="javascript:alert(1)">x</a>')).toBe('<p>x</p>');
  });

  it('span[style] 严格白名单：最多 3 条 / ≤128 字符；非法整属性丢弃', () => {
    const ok = renderSafeRichText('<span style="color:#c00">红</span>');
    expect(ok).toContain('<span style="color:#c00">红</span>');
    const two = renderSafeRichText('<span style="background-color: rgb(255, 0, 0); font-weight: bold">s</span>');
    expect(two).toContain('background-color:rgb(255, 0, 0)');
    expect(two).toContain('font-weight:bold');
    const mixed = renderSafeRichText(
      '<span style="color:#ff0000; font-weight:bold; font-style:italic" onclick="x">文</span>',
    );
    expect(mixed).toContain('color:#ff0000');
    expect(mixed).toContain('font-weight:bold');
    expect(mixed).toContain('font-style:italic');
    expect(mixed).not.toContain('onclick');

    // 任意非法声明 → 丢弃整个 style（保留文本）
    const evil = renderSafeRichText(
      '<span style="color:#ff0000; background:url(javascript:alert(1))" onclick="x">红字</span>',
    );
    expect(evil).toContain('<span>红字</span>');
    expect(evil).not.toContain('style=');
    expect(evil).not.toContain('onclick');
    expect(evil).not.toContain('url(');
    expect(renderSafeRichText('<span style="font-size:16px">x</span>')).not.toContain('style=');
    expect(renderSafeRichText('<span style="color:red; font-size:16px">x</span>')).not.toContain('style=');
    expect(renderSafeRichText('<span style="position:fixed; color:red">x</span>')).not.toContain('style=');
    expect(renderSafeRichText('<span style="color:red !important">x</span>')).not.toContain('style=');
    expect(renderSafeRichText('<span style="color:var(--x)">x</span>')).not.toContain('style=');

    expect(sanitizeInlineStyle('color: expression(alert(1)); font-size: 16px')).toBe('');
    expect(sanitizeInlineStyle('background: url(https://evil/x); color: red')).toBe('');
    expect(sanitizeInlineStyle('position: fixed; color: red; behavior: url(x)')).toBe('');
    expect(sanitizeInlineStyle('font-style: italic; text-decoration: underline')).toBe(
      'font-style:italic; text-decoration:underline',
    );
    expect(sanitizeInlineStyle('color: red; } body { color: blue')).toBe('');
    expect(sanitizeInlineStyle('color: #c00; font-weight: bold; font-style: italic; text-decoration: underline')).toBe('');
    expect(sanitizeInlineStyle('color: rgb(300, 0, 0)')).toBe('');
    expect(sanitizeInlineStyle('color: rgb(255, 0, 0); background-color: rgba(0, 0, 0, 0.5)')).toBe(
      'color:rgb(255, 0, 0); background-color:rgba(0, 0, 0, 0.5)',
    );
    expect(sanitizeInlineStyle('font-weight: 700')).toBe('');
  });

  it('转义与实体解码', () => {
    expect(escapeHtml('<a "x" & \'y\'>')).toBe('&lt;a &quot;x&quot; &amp; &#39;y&#39;&gt;');
    expect(decodeHtmlEntities('&lt;b&gt;&amp;&#39;&#x4e2d;&nbsp;')).toBe('<b>&\'中 ');
  });
});

describe('安全富文本：剪贴板 HTML → 安全 Markdown', () => {
  it('保留语义格式并剥离危险内容', () => {
    const md = sanitizePastedHtml(
      '<p>你好 <b>世界</b> <i>斜体</i> <code>x &lt; 2</code> <u>下划线</u></p><ul><li>一</li><li>二</li></ul>',
    );
    expect(md).toContain('**世界**');
    expect(md).toContain('*斜体*');
    expect(md).toContain('`x < 2`');
    expect(md).toContain('<u>下划线</u>');
    expect(md).toContain('- 一');
    expect(md).toContain('- 二');

    const ol = sanitizePastedHtml('<ol><li>a</li><li>b</li></ol>');
    expect(ol).toContain('1. a');
    expect(ol).toContain('2. b');
    expect(sanitizePastedHtml('<blockquote>q</blockquote>')).toContain('> q');
    expect(sanitizePastedHtml('<h5>标题</h5>')).toContain('#### 标题');
    expect(sanitizePastedHtml('<hr>')).toContain('---');
    expect(sanitizePastedHtml('<table><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>')).toContain(
      'a | b',
    );
  });

  it('链接协议白名单与 img/script/style 剥离', () => {
    const md = sanitizePastedHtml(
      '<a href="https://example.com">官网</a> <a href="javascript:alert(1)">bad</a>' +
        '<img src="https://evil/x.png" onerror="alert(1)"><script>alert(1)</script><style>p{color:red}</style>',
    );
    expect(md).toContain('[官网](https://example.com)');
    expect(md).not.toContain('javascript:');
    expect(md).not.toContain('alert(1)');
    expect(md).not.toContain('onerror');
    expect(md).not.toContain('<img');
    expect(md).not.toContain('color:red');
    expect(md).toContain('bad');
    assertNoDangerous(md);

    // 合法 span 保留安全样式（规范化），剥离事件属性
    const spanMd = sanitizePastedHtml('<span style="color:red; font-weight:bold" onclick="evil()">红</span>');
    expect(spanMd).toContain('<span style="color:red; font-weight:bold">红</span>');
    expect(spanMd).not.toContain('onclick');

    // 非法 style 声明 → 丢弃整个 style（保留文本）
    const badStyle = sanitizePastedHtml('<span style="color:red; background:url(x)">红</span>');
    expect(badStyle).toBe('红');

    // 转换后的 Markdown 再交给安全渲染器仍然安全
    const rendered = renderSafeRichText(spanMd);
    expect(rendered).toContain('<span style="color:red; font-weight:bold">红</span>');
    expect(rendered.toLowerCase()).not.toContain('onclick');
  });

  it('§5.5 恶意向量：sanitizePastedHtml 输出同样安全；bidi 控制符被清除', () => {
    const vectors = [
      '<script>alert(1)</script>',
      '<img src=x onerror=alert(1)>',
      '<svg onload=alert(1)></svg>',
      '<iframe src="https://evil"></iframe>',
      '<object data="x"></object><embed src="x">',
      '<a href="javascript:alert(1)">x</a>',
      '<a href="data:text/html,<script>alert(1)</script>">x</a>',
      '<span style="background:url(javascript:alert(1))">x</span>',
      '<div onmouseover=alert(1)>x</div>',
      '<style>@import url(https://evil)</style>',
      '<link rel=stylesheet href=x>',
      '<math><mtext><script>alert(1)</script></mtext></math>',
      '<!-- comment -->',
      '<![CDATA[<script>alert(1)</script>]]>',
      '<noscript><p title="</noscript><img src=x onerror=alert(1)>">',
    ];
    for (const src of vectors) {
      const md = sanitizePastedHtml(src);
      assertNoDangerous(md);
      expect(md).not.toContain('alert(1)');
    }
    expect(sanitizePastedHtml('<b>粗</b><script>alert(1)</script><a href="javascript:alert(1)">x</a>')).toBe(
      '**粗**x',
    );
    expect(sanitizePastedHtml('<p>a</p><ul><li>b</li></ul>')).toContain('- b');
    expect(sanitizePastedHtml('a\u202Eb\u2066c\ufeffd')).toBe('abcd');
  });

  it('纯文本输入与 sanitizePastedText：去 NUL / bidi / 零宽，按 64KiB UTF-8 截断', () => {
    expect(sanitizePastedHtml('纯文本\r\n第二行')).toBe('纯文本\n第二行');
    expect(sanitizePastedText('a\u0000b\u202Ec\u2066\ufeffd')).toBe('abcd');
    const single = '汉'; // 3 UTF-8 bytes
    const long = single.repeat(30000);
    const cut = sanitizePastedText(long);
    expect(new TextEncoder().encode(cut).length).toBeLessThanOrEqual(65536);
    expect(cut.length % 1).toBe(0);
    expect(cut.endsWith('汉')).toBe(true);
    expect(cut.length).toBe(Math.floor(65536 / 3));
  });
});

describe('Emoji 与图片预览工具', () => {
  it('emoji 数据（6 组 120–200 个）、检索与光标插入', () => {
    expect(EMOJI_CATEGORIES.length).toBe(6);
    expect(EMOJI_GROUPS.length).toBe(6);
    expect(EMOJI_GROUPS.every((g) => typeof g.key === 'string' && g.label && g.emojis.length > 0)).toBe(true);
    expect(EMOJI_LIST.length).toBeGreaterThanOrEqual(120);
    expect(EMOJI_LIST.length).toBeLessThanOrEqual(200);
    expect(searchEmoji('笑哭').some((e) => e.emoji === '😂')).toBe(true);
    expect(searchEmoji('heart').some((e) => e.emoji === '❤️')).toBe(true);

    const res = insertTextAtCursor('你好世界', '😀', 2, 2);
    expect(res.text).toBe('你好😀世界');
    expect(res.cursor).toBe(4); // emoji 为 2 个 UTF-16 code unit
    const replaced = insertEmoji('abcdef', '👍', 1, 4);
    expect(replaced.text).toBe('a👍ef');
    expect(replaced.cursor).toBe(3);
    expect(insertEmoji('abc', '🎉', undefined, undefined)).toEqual({ text: 'abc🎉', cursor: 5 });
    expect(insertEmoji('abc', '🎉', 99, 120).text).toBe('abc🎉');
    expect(insertEmoji('abc', '🎉', 5, 1).text).toBe('a🎉');

    expect(pushRecentEmoji(['😀', '👍'], '😂')).toEqual(['😂', '😀', '👍']);
    expect(pushRecentEmoji(['😀', '👍'], '👍')).toEqual(['👍', '😀']);
    expect(pushRecentEmoji(['a', 'b', 'c'], 'd', 2)).toEqual(['d', 'a']);
  });

  it('图片缩放范围 50%–400% 与缩略图/适配计算', () => {
    expect(IMAGE_ZOOM_MIN).toBe(0.5);
    expect(IMAGE_ZOOM_MAX).toBe(4);
    expect(clampImageZoom(0.1)).toBe(0.5);
    expect(clampImageZoom(10)).toBe(4);
    expect(clampImageZoom(Number.NaN)).toBe(1);
    expect(stepImageZoom(1, 0.25)).toBe(1.25);
    expect(stepImageZoom(4, 0.25)).toBe(4);
    expect(stepImageZoom(0.5, -0.25)).toBe(0.5);
    expect(nextPresetZoom(1, 1)).toBe(1.5);
    expect(nextPresetZoom(4, 1)).toBe(4);
    expect(nextPresetZoom(0.5, -1)).toBe(0.5);
    expect(formatZoomPercent(1)).toBe('100%');
    expect(formatZoomPercent(4.2)).toBe('400%');
    expect(toggleDoubleTapZoom(1)).toBe(2);
    expect(toggleDoubleTapZoom(2)).toBe(1);

    expect(computeImageThumbSize(4000, 2000, 160)).toEqual({ width: 160, height: 80 });
    expect(computeImageThumbSize(100, 50, 160)).toEqual({ width: 100, height: 50 });
    expect(computeImageThumbSize(0, 10)).toEqual({ width: 0, height: 0 });

    const contain = computeContainRect(1000, 500, 400, 400);
    expect(contain).toEqual({ width: 400, height: 200, scale: 0.4 });
    expect(pinchDistance([{ x: 0, y: 0 }, { x: 3, y: 4 }])).toBe(5);
    expect(pinchScale(1, 100, 200)).toBe(2);
    expect(pinchScale(1, 0, 50)).toBe(1);

    const rect = layoutImage(1000, 500, 400, 400, 2);
    expect(rect.width).toBe(800);
    expect(rect.height).toBe(400);
    expect(clampImagePan(999, 99, 800, 400, 400, 400)).toEqual({ x: 200, y: 0 });
    expect(clampImagePan(-999, -99, 800, 400, 400, 400)).toEqual({ x: -200, y: 0 });
    const panned = layoutImage(1000, 500, 400, 400, 2, 999, 50);
    expect(panned.offsetX).toBe(200);
    expect(panned.offsetY).toBe(0);
  });
});
