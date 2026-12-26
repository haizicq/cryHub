// 将移动端打包为 Android APK：
//   uni-app H5 构建（dist/build/h5）→ 复制到 android/app/src/main/assets/www
//   → 注入 web-shim.js → Gradle assembleRelease → dist/installer/CryHub-Mobile-<version>.apk
//
// 用法（在 app/ 下）：
//   npm run build:apk              # 完整构建（H5 + APK）
//   npm run build:apk -- --skip-h5 # 复用已有 dist/build/h5
import { existsSync, mkdirSync, readFileSync, writeFileSync, rmSync, cpSync, copyFileSync, statSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const appRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const repoRoot = resolve(appRoot, '..');
const androidRoot = resolve(appRoot, 'android');
const args = new Set(process.argv.slice(2));

function log(msg) {
  console.log(`[build-apk] ${msg}`);
}

function fail(msg) {
  console.error(`[build-apk] 失败：${msg}`);
  process.exit(1);
}

function run(cmd, cmdArgs, options = {}) {
  const needsShell =
    options.shell ??
    (process.platform === 'win32' && (cmd === 'gradle' || /\.(bat|cmd)$/i.test(cmd)));
  const result = spawnSync(cmd, cmdArgs, {
    cwd: options.cwd ?? appRoot,
    stdio: 'inherit',
    shell: needsShell,
    env: { ...process.env, ...(options.env ?? {}) },
  });
  if (result.error) fail(`${cmd} 启动失败：${result.error.message}`);
  if (result.status !== 0) fail(`${cmd} ${cmdArgs.join(' ')} 退出码 ${result.status}`);
}

// ---------- 版本信息（以 app/manifest.json 为准） ----------
const manifest = JSON.parse(readFileSync(resolve(appRoot, 'manifest.json'), 'utf8'));
const versionName = String(manifest.versionName ?? '0.1.0');
const versionCode = String(manifest.versionCode ?? '100');
log(`版本 ${versionName} (versionCode=${versionCode})`);

// ---------- 定位 Android SDK / JDK / Gradle ----------
function findSdk() {
  const candidates = [
    process.env.ANDROID_HOME,
    process.env.ANDROID_SDK_ROOT,
    'D:\\soft\\android-sdk',
    process.env.LOCALAPPDATA ? join(process.env.LOCALAPPDATA, 'Android', 'Sdk') : undefined,
  ].filter(Boolean);
  for (const dir of candidates) {
    if (existsSync(join(dir, 'platforms', 'android-34')) && existsSync(join(dir, 'build-tools'))) {
      // 本工程 compileSdk=34，要求存在对应 platform
      return dir;
    }
  }
  fail('未找到 Android SDK（需含 platforms/android-34 与 build-tools）。可设置 ANDROID_HOME 后重试。');
}

function findGradle() {
  const candidates = [
    process.env.CRYHUB_GRADLE,
    'gradle',
    'D:\\soft\\gradle\\gradle-8.7\\bin\\gradle.bat',
  ].filter(Boolean);
  for (const candidate of candidates) {
    if (candidate === 'gradle') {
      const probe = spawnSync('gradle', ['--version'], { stdio: 'ignore', shell: true });
      if (probe.status === 0) return 'gradle';
      continue;
    }
    if (existsSync(candidate)) return candidate;
  }
  fail('未找到 Gradle（需 Gradle 8.x + JDK 17）。可设置 CRYHUB_GRADLE 指向 gradle 可执行文件。');
}

function findKeytool() {
  if (process.env.JAVA_HOME && existsSync(join(process.env.JAVA_HOME, 'bin', 'keytool.exe'))) {
    return join(process.env.JAVA_HOME, 'bin', 'keytool.exe');
  }
  return 'keytool';
}

const sdkDir = findSdk();
const gradleCmd = findGradle();
log(`Android SDK: ${sdkDir}`);
log(`Gradle: ${gradleCmd}`);

// ---------- 签名 keystore（不存在时自动生成） ----------
const props = readFileSync(resolve(androidRoot, 'gradle.properties'), 'utf8');
const propValue = (key, fallback) => {
  const m = new RegExp(`^${key}=(.*)$`, 'm').exec(props);
  return m ? m[1].trim() : fallback;
};
const storeRel = propValue('CRYHUB_STORE_FILE', 'signing/cryhub-mobile.p12');
const storeFile = resolve(androidRoot, storeRel);
const storePass = propValue('CRYHUB_STORE_PASSWORD', 'cryhub-mobile-2026');
const keyAlias = propValue('CRYHUB_KEY_ALIAS', 'cryhub');
const keyPass = propValue('CRYHUB_KEY_PASSWORD', storePass);

if (!existsSync(storeFile)) {
  mkdirSync(dirname(storeFile), { recursive: true });
  log('未找到签名 keystore，自动生成 pkcs12 证书…');
  run(findKeytool(), [
    '-genkeypair',
    '-v',
    '-storetype', 'PKCS12',
    '-keystore', storeFile,
    '-storepass', storePass,
    '-keypass', keyPass,
    '-alias', keyAlias,
    '-keyalg', 'RSA',
    '-keysize', '2048',
    '-validity', '10000',
    '-dname', 'CN=CryHubMobile,OU=CryHub,O=CryHub,L=Local,ST=Local,C=CN',
  ]);
}

// ---------- 1. H5 构建 ----------
if (!args.has('--skip-h5')) {
  log('执行 uni-app H5 构建…');
  run(process.execPath, [resolve(appRoot, 'scripts', 'build-h5.mjs')]);
}
const h5Dir = resolve(appRoot, 'dist', 'build', 'h5');
if (!existsSync(join(h5Dir, 'index.html'))) {
  fail(`未找到 H5 构建产物：${join(h5Dir, 'index.html')}`);
}

// ---------- 2. 同步资源到 Android assets/www 并注入下载 shim ----------
const wwwDir = resolve(androidRoot, 'app', 'src', 'main', 'assets', 'www');
rmSync(wwwDir, { recursive: true, force: true });
mkdirSync(wwwDir, { recursive: true });
cpSync(h5Dir, wwwDir, { recursive: true });
copyFileSync(resolve(androidRoot, 'web-shim.js'), join(wwwDir, 'web-shim.js'));
const indexHtmlPath = join(wwwDir, 'index.html');
let indexHtml = readFileSync(indexHtmlPath, 'utf8');
if (!indexHtml.includes('web-shim.js')) {
  indexHtml = indexHtml.replace('</head>', '    <script src="./web-shim.js"></script>\n  </head>');
  writeFileSync(indexHtmlPath, indexHtml, 'utf8');
}
log(`已同步 H5 产物到 ${wwwDir} 并注入 web-shim.js`);

// ---------- 3. local.properties ----------
writeFileSync(
  resolve(androidRoot, 'local.properties'),
  `sdk.dir=${sdkDir.replace(/\\/g, '\\\\')}\n`,
  'utf8',
);

// ---------- 4. Gradle 构建 ----------
log('执行 Gradle assembleRelease…');
run(
  gradleCmd,
  [
    'assembleRelease',
    '--console=plain',
    `-PcryhubVersionName=${versionName}`,
    `-PcryhubVersionCode=${versionCode}`,
  ],
  {
    cwd: androidRoot,
    env: {
      ANDROID_HOME: sdkDir,
      ANDROID_SDK_ROOT: sdkDir,
    },
  },
);

// ---------- 5. 输出 APK ----------
const builtApk = resolve(androidRoot, 'app', 'build', 'outputs', 'apk', 'release', 'app-release.apk');
if (!existsSync(builtApk)) fail(`未找到构建产物：${builtApk}`);
const outDir = resolve(repoRoot, 'dist', 'installer');
mkdirSync(outDir, { recursive: true });
const outApk = join(outDir, `CryHub-Mobile-${versionName}.apk`);
copyFileSync(builtApk, outApk);
const bytes = statSync(outApk).size;
const sha256 = createHash('sha256').update(readFileSync(outApk)).digest('hex').toUpperCase();
log(`APK 已生成：${outApk}`);
log(`大小：${bytes} 字节（${(bytes / 1024 / 1024).toFixed(2)} MB）`);
log(`SHA256：${sha256}`);
