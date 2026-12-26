// 把根级 manifest.json / pages.json（量油宝同构布局）同步到 src/，
// 满足 @dcloudio/vite-plugin-uni 默认从 src/ 读取配置的要求。
// 根级文件是唯一权威来源；每次 dev/build 前自动执行。
import { copyFileSync, existsSync, mkdirSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
for (const name of ['manifest.json', 'pages.json']) {
  const from = resolve(root, name);
  const to = resolve(root, 'src', name);
  if (!existsSync(from)) {
    console.warn(`[sync-uni-config] 缺少 ${name}，跳过`);
    continue;
  }
  mkdirSync(dirname(to), { recursive: true });
  copyFileSync(from, to);
}
