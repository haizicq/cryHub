import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';
import { compileTemplate, parse } from '@vue/compiler-sfc';

const ROOT = process.cwd();
const SRC = resolve(ROOT, 'src');
const UNI_TAGS = new Set([
  'view',
  'text',
  'scroll-view',
  'image',
  'switch',
  'rich-text',
  'navigator',
]);

function walkVue(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name);
    const st = statSync(full);
    if (st.isDirectory()) walkVue(full, out);
    else if (name.endsWith('.vue')) out.push(full);
  }
  return out;
}

const vueFiles = [walkVue(join(SRC, 'pages')), walkVue(join(SRC, 'components'))]
  .flat()
  .map((full) => ({ full, rel: relative(ROOT, full).replace(/\\/g, '/') }))
  .sort((a, b) => a.rel.localeCompare(b.rel));

function read(rel: string): string {
  return readFileSync(resolve(ROOT, rel), 'utf8');
}

describe('移动端 SFC 组件与页面（最小编译/契约测试）', () => {
  it('所有页面与组件均为可解析的 SFC，且模板可编译', () => {
    expect(vueFiles.length).toBeGreaterThan(30);
    const failures: string[] = [];
    for (const file of vueFiles) {
      const source = readFileSync(file.full, 'utf8');
      const parsed = parse(source, { filename: file.rel });
      if (parsed.errors.length > 0) {
        failures.push(`${file.rel}: SFC parse errors: ${parsed.errors.map(String).join('; ')}`);
        continue;
      }
      if (!parsed.descriptor.template) {
        failures.push(`${file.rel}: missing <template>`);
        continue;
      }
      const compiled = compileTemplate({
        source: parsed.descriptor.template.content,
        filename: file.rel,
        id: file.rel,
        compilerOptions: {
          isCustomElement: (tag: string) => UNI_TAGS.has(tag),
        },
      });
      if (compiled.errors.length > 0) {
        failures.push(`${file.rel}: template errors: ${compiled.errors.map(String).join('; ')}`);
      }
    }
    expect(failures).toEqual([]);
  });

  it('pages.json 中 9 条路由均有真实页面且接入保险库守卫', () => {
    const pagesConfig = JSON.parse(read('pages.json')) as { pages: Array<{ path: string }> };
    expect(pagesConfig.pages.length).toBe(9);
    const guardPages: string[] = [];
    for (const p of pagesConfig.pages) {
      const file = resolve(ROOT, 'src', `${p.path}.vue`);
      const source = readFileSync(file, 'utf8');
      expect(source, `${p.path} 应导入全局样式`).toContain("@/styles/index.css");
      expect(source, `${p.path} 应有 page 根容器`).toMatch(/class="page/);
      if (!p.path.endsWith('/launch/index')) {
        expect(source, `${p.path} 应使用 useVaultGuard`).toContain('useVaultGuard');
        guardPages.push(p.path);
      }
    }
    expect(guardPages.length).toBe(8);
  });

  it('禁止明文存储、外部应用打开与直接网络/存储访问', () => {
    const forbidden: Array<{ name: string; re: RegExp }> = [
      { name: 'localStorage', re: /\blocalStorage\b/ },
      { name: 'sessionStorage', re: /\bsessionStorage\b/ },
      { name: 'indexedDB', re: /\bindexedDB\b/ },
      { name: 'new WebSocket', re: /\bnew\s+WebSocket\b/ },
      { name: 'XMLHttpRequest', re: /\bXMLHttpRequest\b/ },
      { name: 'fetch(', re: /\bfetch\s*\(/ },
      { name: 'openLocal(', re: /\bopenLocal\s*\(/ },
      { name: 'web-view', re: /<web-view\b/ },
      { name: 'window.open', re: /\bwindow\.open\b/ },
    ];
    const hits: string[] = [];
    for (const file of vueFiles) {
      const source = readFileSync(file.full, 'utf8');
      for (const rule of forbidden) {
        if (rule.re.test(source)) hits.push(`${file.rel}: ${rule.name}`);
      }
    }
    expect(hits).toEqual([]);
  });

  it('关键交互契约在模板中存在（长按菜单/待发附件/预览/定位/转发/SAS）', () => {
    const bubble = read('src/components/MessageBubble.vue');
    expect(bubble).toContain('@longpress="openMenu"');
    expect(bubble).toContain('FileCard');

    const list = read('src/components/MessageList.vue');
    expect(list).toContain('@scrolltoupper="onTop"');
    expect(list).toContain(':scroll-into-view="anchor"');
    expect(list).toContain('msg-time-divider');

    const composer = read('src/components/Composer.vue');
    expect(composer).toContain('<textarea');
    expect(composer).toContain("emit('pickFiles')");
    expect(composer).toContain("emit('sendAttachments')");

    const viewer = read('src/components/PreviewViewer.vue');
    expect(viewer).toContain('parseCsv');
    expect(viewer).toContain('renderMarkdownSafe');
    expect(viewer).toContain('<rich-text');
    expect(viewer).toContain('<image');
    expect(viewer).toContain('normalizePreviewError');

    const attachmentList = read('src/components/AttachmentList.vue');
    expect(attachmentList).toContain("emit('locate'");
    expect(attachmentList).toContain('定位会话');
    expect(attachmentList).toContain('blockedReason');

    const memberPanel = read('src/components/MemberPanel.vue');
    expect(memberPanel).toContain('channels.verifySas');
    expect(memberPanel).toContain('connect.sasWaiting');
    expect(memberPanel).toContain('sas-card--conflict');
    expect(memberPanel).toContain('channels.removeMember');

    const chat = read('src/pages/chat/index.vue');
    expect(chat).toContain('transferFor');
    expect(chat).toContain('doRecall');
    expect(chat).toContain('sendPending');
    expect(chat).toContain('attachments/index');
    expect(chat).toContain('forward/index');

    const personal = read('src/pages/personal/index.vue');
    expect(personal).toContain('pickAndUpload');
    expect(personal).toContain('AttachmentPickerSheet');
    expect(personal).toContain('FolderPickerSheet');
    expect(personal).toContain('preview/index');

    const forward = read('src/pages/forward/index.vue');
    expect(forward).toContain('transfers.forward');
    expect(forward).toContain('forward.groupTarget');

    const settings = read('src/pages/settings/index.vue');
    expect(settings).toContain('settings.setLanguage');
    expect(settings).toContain('vault.setAutoLock');
    expect(settings).toContain('settings.setProfile');
    expect(settings).toContain('UpdatePanel');
  });

  it('不支持格式提示严格为「该格式暂不支持在线查看」且白名单覆盖', () => {
    const labels = read('src/components/ui/labels.ts');
    expect(labels).toContain('该格式暂不支持在线查看');
    expect(labels).toContain('文件超过 20 MiB');
    expect(read('src/components/PreviewViewer.vue')).toContain('该格式暂不支持在线查看');
    const viewer = read('src/components/PreviewViewer.vue');
    for (const kind of ['image', 'text', 'csv', 'markdown']) {
      expect(viewer).toContain(`'${kind}'`);
    }
    // 白名单解析来自核心 utils（png/jpg/jpeg/gif/bmp/webp、txt/csv/md/markdown）
    const utils = read('src/utils/preview.ts');
    for (const ext of ['png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp', 'txt', 'csv', 'md', 'markdown']) {
      expect(utils).toContain(`'${ext}'`);
    }
  });

  it('UiIcon 使用的图标名均在图标表内', () => {
    const iconSource = read('src/components/ui/UiIcon.vue');
    const icons = new Set<string>();
    const body = iconSource.slice(iconSource.indexOf('const ICONS'), iconSource.indexOf('const paths'));
    const re = /^\s{2}'?([A-Za-z0-9_-]+)'?:\s*\[/gm;
    let m: RegExpExecArray | null;
    while ((m = re.exec(body)) !== null) icons.add(m[1]!);
    expect(icons.size).toBeGreaterThan(35);

    const missing: string[] = [];
    const check = (name: string, where: string): void => {
      if (!icons.has(name)) missing.push(`${where}: ${name}`);
    };
    for (const file of vueFiles) {
      const source = readFileSync(file.full, 'utf8');
      const staticRe = /<UiIcon\b[^>]*?\sname="([^"]+)"/gs;
      let hit: RegExpExecArray | null;
      while ((hit = staticRe.exec(source)) !== null) check(hit[1]!, file.rel);
      const dynamicRe = /<UiIcon\b[^>]*?\s:name="([^"]+)"/gs;
      while ((hit = dynamicRe.exec(source)) !== null) {
        const expr = hit[1]!;
        if (!expr.includes('?')) continue;
        const after = expr.slice(expr.lastIndexOf('?') + 1);
        for (const branch of after.split(':')) {
          const lit = branch.match(/'([a-z][a-z0-9_-]*)'/);
          if (lit) check(lit[1]!, file.rel);
        }
      }
    }
    expect(missing).toEqual([]);
  });

  it('样式包含安全区、44px 触控尺寸与暗色 / 亮色 Token', () => {
    const tokens = read('src/styles/tokens.css');
    expect(tokens).toContain('env(safe-area-inset-top');
    expect(tokens).toContain('env(safe-area-inset-bottom');
    expect(tokens).toContain('--tap-min: 44px');
    expect(tokens).toContain(":root[data-theme='dark']");
    expect(tokens).toContain('prefers-color-scheme: light');
    const base = read('src/styles/base.css');
    expect(base).toContain('min-height: 44px');
    expect(base).toContain('height: 100vh');
    expect(base).toContain('.tabbar');
    const pages = read('src/styles/pages.css');
    expect(pages).toContain('.msg-row');
    expect(pages).toContain('.file-card');
    expect(pages).toContain('.preview-table');
    expect(pages).toContain('.sas-code');
    const components = read('src/styles/components.css');
    expect(components).toContain('.modal-panel');
    expect(components).toContain('.toast-item');
    expect(components).toContain('.app-nav');
    const index = read('src/styles/index.css');
    expect(index).toContain("./tokens.css");
    expect(index).toContain("./base.css");
    expect(index).toContain("./components.css");
    expect(index).toContain("./pages.css");
  });
});
