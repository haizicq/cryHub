// build:h5 包装：若 dev-ui 的页面文件尚未就位，临时生成占位页完成构建，并在结束后清理。
// 已存在的真实页面绝不会被覆盖或删除（只清理本次创建的、内容仍为占位模板的文件）。
import { existsSync, mkdirSync, readFileSync, rmdirSync, writeFileSync, unlinkSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const PLACEHOLDER_MARK = '<!-- CRYHUB_PLACEHOLDER_PAGE -->';
const placeholder = `${PLACEHOLDER_MARK}
<template>
  <view><text>页面占位</text></view>
</template>
`;

function readRoutes() {
  try {
    const raw = JSON.parse(readFileSync(resolve(root, 'pages.json'), 'utf8'));
    return Array.isArray(raw.pages) ? raw.pages.map((p) => p.path) : [];
  } catch {
    return [];
  }
}

const created = [];
const createdDirs = new Set();
for (const route of readRoutes()) {
  const file = resolve(root, 'src', `${route}.vue`);
  if (existsSync(file)) continue;
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, placeholder, 'utf8');
  created.push(file);
  createdDirs.add(dirname(file));
}
if (created.length > 0) {
  console.log(`[build-h5] dev-ui 页面尚未就位，临时生成 ${created.length} 个占位页（构建后自动清理）`);
}

// 同步根 manifest.json / pages.json 到 src/
spawnSync(process.execPath, [resolve(root, 'scripts/sync-uni-config.mjs')], { cwd: root, stdio: 'inherit' });

const result = spawnSync('npx', ['uni', 'build'], { cwd: root, stdio: 'inherit', shell: true });

// 清理占位页（只删除内容仍为占位模板的文件，避免误删期间 dev-ui 写入的真实页面）
if (created.length > 0) {
  for (const file of created) {
    try {
      if (existsSync(file) && readFileSync(file, 'utf8').startsWith(PLACEHOLDER_MARK)) {
        unlinkSync(file);
      }
    } catch {
      // 忽略清理错误
    }
  }
  // 由深到浅清理空的占位目录（不删除 src/ 自身）
  const srcRoot = resolve(root, 'src');
  for (const dir of [...createdDirs].sort((a, b) => b.length - a.length)) {
    let cur = dir;
    while (cur.length > srcRoot.length && cur.startsWith(srcRoot)) {
      try {
        rmdirSync(cur);
      } catch {
        break; // 目录非空（例如 dev-ui 已写入真实页面）则停止向上
      }
      cur = dirname(cur);
    }
  }
  console.log(`[build-h5] 已清理 ${created.length} 个临时占位页`);
}

process.exit(result.status ?? 1);
