import 'fake-indexeddb/auto';
import { describe, expect, it, beforeAll } from 'vitest';
import {
  initCrypto,
  randomBytes,
  bytesToHex,
  CHUNK_SIZE,
} from '@/core/crypto';
import {
  classifyPreview,
  previewKindOf,
  buildPreviewFromBytes,
  parseCsv,
  renderMarkdownSafe,
  mimeForFileName,
  PREVIEW_UNSUPPORTED_MESSAGE,
  PREVIEW_TOO_LARGE_MESSAGE,
} from '@/utils/preview';
import { createVaultHead } from '@/core/storage';
import { SpaceStorage } from '@/core/storage';
import { PersonalFileStore, PersonalError } from '@/core/personal/personal';

beforeAll(async () => {
  await initCrypto();
});

describe('预览白名单', () => {
  it('允许 png/jpg/jpeg/gif/bmp/webp/txt/csv/md/markdown，其余明确拒绝', () => {
    for (const ext of ['png', 'jpg', 'jpeg', 'gif', 'bmp', 'webp']) {
      const c = classifyPreview(`photo.${ext}`, 1024);
      expect(c.kind).toBe('image');
      expect(c.previewable).toBe(true);
      expect(mimeForFileName(`a.${ext}`)).toMatch(/^image\//);
    }
    expect(previewKindOf('a.TXT')).toBe('text');
    expect(previewKindOf('a.csv')).toBe('csv');
    expect(previewKindOf('a.md')).toBe('markdown');
    expect(previewKindOf('a.markdown')).toBe('markdown');
    for (const name of ['a.pdf', 'b.doc', 'c.docx', 'd.zip', 'e.mp4', 'f.exe', 'g.html', 'h.js', 'i.svg', 'noext', 'j.webp2']) {
      const c = classifyPreview(name, 100);
      expect(c.kind).toBe('unsupported');
      expect(c.previewable).toBe(false);
      expect(c.reason).toBe(PREVIEW_UNSUPPORTED_MESSAGE);
    }
    const big = classifyPreview('big.png', 20 * 1024 * 1024 + 1);
    expect(big.previewable).toBe(false);
    expect(big.reason).toBe(PREVIEW_TOO_LARGE_MESSAGE);
    expect(classifyPreview('exact.png', 20 * 1024 * 1024).previewable).toBe(true);
    expect(() => buildPreviewFromBytes('x.pdf', 'application/pdf', new Uint8Array([1]))).toThrow(PREVIEW_UNSUPPORTED_MESSAGE);
  });

  it('图片 dataUrl / 文本 1 MiB 截断 / CSV / Markdown 安全渲染', () => {
    const img = buildPreviewFromBytes('a.png', null, new Uint8Array([0x89, 0x50, 0x4e, 0x47]));
    expect(img.kind).toBe('image');
    expect(img.dataUrl?.startsWith('data:image/png;base64,')).toBe(true);
    expect(img.text).toBeNull();

    const text = buildPreviewFromBytes('a.txt', null, new Uint8Array(1024 * 1024 + 10).fill(0x61));
    expect(text.kind).toBe('text');
    expect(text.truncated).toBe(true);
    expect(text.text?.length).toBe(1024 * 1024);

    const csv = parseCsv('name,value\n"a,b",1\n"say ""hi""",2\n');
    expect(csv.rows.length).toBeGreaterThanOrEqual(3);
    expect(csv.rows[1]?.[0]).toBe('a,b');
    expect(csv.rows[2]?.[0]).toBe('say "hi"');

    const html = renderMarkdownSafe('# Title\n<script>alert(1)</script>\n**bold** [ok](https://example.com) [bad](javascript:alert(1))');
    expect(html).toContain('<h1>Title</h1>');
    expect(html).not.toContain('<script>');
    expect(html).toContain('&lt;script&gt;');
    expect(html).toContain('<strong>bold</strong>');
    expect(html).toContain('href="https://example.com"');
    expect(html).not.toContain('javascript:');
  });
});

describe('个人加密文件库', () => {
  it('目录 / 上传 / 预览 / 重命名 / 移动 / 递归删除，块与元数据密文落盘', async () => {
    const prefix = `test-${bytesToHex(randomBytes(6))}`;
    const { keys } = await createVaultHead('pw', 'default', { argon: { memoryKiB: 1024, time: 1, threads: 1 } });
    const storage = await SpaceStorage.open('default', { storeKey: keys.storeKey, blobKey: keys.blobKey }, { dbPrefix: prefix });
    const store = new PersonalFileStore(storage);

    const docs = await store.createDir('文档', null);
    const sub = await store.createDir('子目录', docs.id);
    expect((await store.dirs()).map((d) => d.id)).toEqual(expect.arrayContaining([docs.id, sub.id]));
    await expect(store.createDir('文档', null)).rejects.toBeInstanceOf(PersonalError);
    const renamed = await store.renameDir(sub.id, '子目录改名');
    expect(renamed.name).toBe('子目录改名');
    await expect(store.moveDir(docs.id, docs.id)).rejects.toThrow();
    await expect(store.moveDir(docs.id, sub.id)).rejects.toThrow(); // 子目录检测（此时 sub 仍在 docs 下）
    const moved = await store.moveDir(sub.id, null);
    expect(moved.parentId).toBeNull();

    const marker = 'PERSONAL_SECRET_TEXT_5d8f';
    const textBytes = new TextEncoder().encode(`# 个人笔记\n${marker}`);
    const note = await store.importBytes(docs.id, { name: 'note.md', bytes: textBytes });
    expect(note.previewKind).toBe('markdown');
    expect(note.previewable).toBe(true);
    await expect(store.importBytes(docs.id, { name: 'note.md', bytes: textBytes })).rejects.toMatchObject({ code: 'CONFLICT' });

    const imgBytes = new Uint8Array(CHUNK_SIZE + 77);
    imgBytes.fill(0x42);
    imgBytes.set([0x89, 0x50, 0x4e, 0x47], 0);
    const img = await store.importBytes(docs.id, { name: 'photo.png', bytes: imgBytes });
    expect(img.totalChunks).toBe(2);
    expect((await store.listFiles(docs.id)).map((f) => f.name).sort()).toEqual(['note.md', 'photo.png']);

    // 预览（仅内存）
    const pvMd = await store.previewFile(note.id);
    expect(pvMd.kind).toBe('markdown');
    expect(pvMd.text).toContain(marker);
    expect(pvMd.encryption).toEqual({ atRest: 'encrypted', preview: 'memory-only' });
    const pvImg = await store.previewFile(img.id);
    expect(pvImg.kind).toBe('image');
    expect(pvImg.dataUrl?.startsWith('data:image/png;base64,')).toBe(true);

    const zip = await store.importBytes(docs.id, { name: 'pack.zip', bytes: new Uint8Array([1, 2, 3]) });
    expect(zip.previewKind).toBe('unsupported');
    expect(zip.previewable).toBe(false);
    await expect(store.previewFile(zip.id)).rejects.toMatchObject({ code: 'UNSUPPORTED', message: PREVIEW_UNSUPPORTED_MESSAGE });

    // 重命名 / 移动 / 删除
    const ren = await store.renameFile(note.id, 'note2.md');
    expect(ren.name).toBe('note2.md');
    const movedFile = await store.moveFile(note.id, null);
    expect(movedFile.dirId).toBeNull();
    expect((await store.listFiles(null)).map((f) => f.name)).toContain('note2.md');
    await expect(store.deleteDir(docs.id, false)).rejects.toMatchObject({ code: 'CONFLICT' });
    await store.deleteDir(docs.id, true); // 递归删除 docs 及其中 photo/zip
    await expect(store.listFiles(docs.id)).rejects.toMatchObject({ code: 'NOT_FOUND' });
    // 根目录文件仍在，目录内文件已删
    expect((await store.listFiles(null)).map((f) => f.name).sort()).toEqual(['note2.md']);
    expect((await store.dirs()).some((d) => d.id === docs.id)).toBe(false);

    // 原始 personal_blobs / personal_meta 扫描无明文
    const blobEntries = await storage.rawEntries('personal_blobs');
    for (const e of blobEntries) {
      const bytes = e.value as Uint8Array;
      expect(bytes.length).toBeGreaterThan(16); // 密文块存在
      expect(new TextDecoder('utf-8', { fatal: false }).decode(bytes)).not.toContain(marker);
    }
    const metaEntries = await storage.rawEntries('personal_meta');
    const metaJson = JSON.stringify(metaEntries);
    expect(metaJson).not.toContain(marker);
    expect(metaJson).not.toContain('note2.md');
    expect(metaEntries.length).toBeGreaterThan(0);

    // 字节往返
    expect(new TextDecoder().decode(await store.readBytes(note.id))).toContain(marker);
    storage.close();
  });
});
