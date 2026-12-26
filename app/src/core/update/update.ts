/**
 * 版本更新检查（Gitee Releases API v5）——纯函数解析与比较，可注入 fetch 做单测。
 * 下载/安装由 app/src/api 的服务层按平台（Android plus.runtime / H5 跳转）编排。
 */
import { UPDATE_CONFIG, type UpdateConfig } from '../../config/update';
import { WireError, WIRE_CODE } from '../protocol/errors';

export interface UpdateInfo {
  currentVersion: string;
  latestVersion: string;
  hasUpdate: boolean;
  title: string;
  notes: string;
  publishedAt: string;
  assetName: string;
  assetSize: number;
  canInstall: boolean;
  checkedAt: number;
  /** 发行页地址（H5 手动下载跳转用，不含令牌）。 */
  releaseUrl?: string | null;
}

export interface GiteeAsset {
  name?: string;
  size?: number;
  browser_download_url?: string;
}

export interface GiteeRelease {
  tag_name?: string;
  name?: string;
  body?: string;
  created_at?: string;
  prerelease?: boolean;
  html_url?: string;
  assets?: GiteeAsset[];
}

export interface UpdateCheckResult {
  info: UpdateInfo;
  /** 仅服务层内部持有，不得写日志或直接回传 UI。 */
  downloadUrl: string | null;
  releaseUrl: string;
}

export const UPDATE_MESSAGES = {
  notConfigured: '尚未配置更新仓库地址，请在 app/src/config/update.ts 填写 android.repo',
  network: '无法连接 Gitee 更新服务，请检查网络后重试',
  unauthorized: 'Gitee 令牌无效或无权访问更新仓库',
  notFound: '未找到更新仓库或尚未发布正式版本',
  rateLimited: 'Gitee 请求过于频繁，请稍后再试',
  badResponse: '无法解析 Gitee 返回的版本信息',
  upToDate: '当前已是最新版本，无需更新',
  assetMissing: '该版本暂未提供 Android 安装包',
  downloadBusy: '更新正在下载中，请稍候',
  downloadFail: '下载更新失败，请稍后重试',
  incomplete: '更新安装包下载不完整，请重试',
  installUnsupported: '当前平台不支持自动安装，请前往发行页手动下载',
} as const;

/** 解析 Gitee 仓库配置（支持完整链接或 owner/repo）。 */
export function parseUpdateRepo(raw: string): { owner: string; repo: string } {
  const value0 = (raw ?? '').trim().replace(/\/+$/, '');
  if (!value0) throw new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.notConfigured);
  let value = value0.replace(/\.git$/i, '');
  if (value.includes('://')) {
    let path = value;
    try {
      const parsed = new URL(value);
      path = parsed.pathname;
    } catch {
      // 支持 gitee.com/owner/repo 无协议形式
      const idx = value.indexOf('://');
      path = value.slice(idx + 3);
      const slash = path.indexOf('/');
      path = slash >= 0 ? path.slice(slash) : '';
    }
    value = path.replace(/^\/+|\/+$/g, '').replace(/\.git$/i, '');
  }
  const parts = value.split('/').filter((p) => p.trim() !== '');
  if (parts.length < 2) {
    throw new WireError(WIRE_CODE.INTERNAL, '更新仓库地址格式无效（应类似 https://gitee.com/owner/repo）');
  }
  return { owner: parts[0]!.trim(), repo: parts[1]!.trim() };
}

function splitVersion(version: string): { nums: number[]; prerelease: string } {
  let value = (version ?? '').trim();
  if (value.startsWith('v') || value.startsWith('V')) value = value.slice(1);
  let prerelease = '';
  const idx = value.search(/[-+]/);
  if (idx >= 0) {
    prerelease = value.slice(idx + 1);
    value = value.slice(0, idx);
  }
  const nums = value.split('.').map((part) => {
    let digits = '';
    for (const ch of part) {
      if (ch < '0' || ch > '9') break;
      digits += ch;
    }
    return digits ? Number.parseInt(digits, 10) : 0;
  });
  return { nums, prerelease };
}

/** 对齐 Go compareVersions：a>b 返回 1，a<b 返回 -1，相等返回 0。 */
export function compareVersions(a: string, b: string): number {
  const coreA = splitVersion(a);
  const coreB = splitVersion(b);
  const n = Math.max(coreA.nums.length, coreB.nums.length);
  for (let i = 0; i < n; i += 1) {
    const ai = coreA.nums[i] ?? 0;
    const bi = coreB.nums[i] ?? 0;
    if (ai !== bi) return ai > bi ? 1 : -1;
  }
  if (coreA.prerelease === coreB.prerelease) return 0;
  if (coreA.prerelease === '') return 1;
  if (coreB.prerelease === '') return -1;
  return coreA.prerelease > coreB.prerelease ? 1 : -1;
}

export type UpdatePlatform = 'android' | 'ios' | 'h5';

/** 选择安装包：Android/H5 优先 `.apk`（可含 setup 的优先），否则 null。 */
export function pickInstallerAsset(assets: GiteeAsset[] | undefined, platform: UpdatePlatform): GiteeAsset | null {
  const list = (assets ?? []).filter((a) => a && typeof a.name === 'string' && typeof a.browser_download_url === 'string' && a.browser_download_url.trim() !== '');
  const isApk = (a: GiteeAsset): boolean => (a.name ?? '').trim().toLowerCase().endsWith('.apk');
  if (platform === 'ios') return null;
  const preferred = list.filter(isApk).find((a) => (a.name ?? '').toLowerCase().includes('cryhub')) ?? list.find(isApk);
  return preferred ?? null;
}

export function buildUpdateInfo(
  currentVersion: string,
  release: GiteeRelease,
  platform: UpdatePlatform,
  nowMs: number,
): { info: UpdateInfo; downloadUrl: string | null; releaseUrl: string } {
  const tag = (release.tag_name ?? '').trim();
  if (!tag) throw new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.badResponse);
  const hasUpdate = compareVersions(tag, currentVersion) > 0;
  const asset = pickInstallerAsset(release.assets, platform);
  const url = asset?.browser_download_url?.trim() ?? '';
  const assetName = (asset?.name ?? '').trim();
  const assetSize = typeof asset?.size === 'number' ? asset.size : 0;
  const info: UpdateInfo = {
    currentVersion,
    latestVersion: tag,
    hasUpdate,
    title: (release.name ?? '').trim(),
    notes: (release.body ?? '').trim(),
    publishedAt: (release.created_at ?? '').trim(),
    assetName,
    assetSize,
    canInstall: platform !== 'h5' && platform !== 'ios' && hasUpdate && !!url && assetName.toLowerCase().endsWith('.apk'),
    checkedAt: nowMs,
  };
  const releaseUrl = (release.html_url ?? '').trim() || '';
  return { info, downloadUrl: url || null, releaseUrl };
}

export interface CheckUpdateOptions {
  config?: Partial<UpdateConfig>;
  fetchImpl?: typeof fetch;
  platform?: UpdatePlatform;
  now?: () => number;
}

function giteeStatusError(status: number): WireError {
  if (status === 401 || status === 403) return new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.unauthorized);
  if (status === 404) return new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.notFound);
  if (status === 429) return new WireError(WIRE_CODE.RATE_LIMITED, UPDATE_MESSAGES.rateLimited);
  return new WireError(WIRE_CODE.INTERNAL, `Gitee 更新服务返回异常（HTTP ${status}）`);
}

/** 查询 Gitee 最新正式发行版并判断是否有更新。 */
export async function checkForUpdate(options: CheckUpdateOptions = {}): Promise<UpdateCheckResult> {
  const cfg: UpdateConfig = { ...UPDATE_CONFIG, ...(options.config ?? {}) };
  const fetchImpl = options.fetchImpl ?? (typeof fetch !== 'undefined' ? fetch.bind(globalThis) : null);
  if (!fetchImpl) throw new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.network);
  const { owner, repo } = parseUpdateRepo(cfg.android.repo);
  const base = cfg.apiBase.replace(/\/+$/, '');
  let endpoint = `${base}/repos/${encodeURIComponent(owner)}/${encodeURIComponent(repo)}/releases/latest`;
  const token = (cfg.android.token ?? '').trim();
  if (token) endpoint += `?access_token=${encodeURIComponent(token)}`;
  const now = options.now ?? (() => Date.now());
  const platform = options.platform ?? 'h5';

  let resp: Response;
  try {
    resp = await fetchImpl(endpoint, {
      method: 'GET',
      headers: { Accept: 'application/json', 'User-Agent': 'CryHub-Mobile' },
    });
  } catch {
    throw new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.network);
  }
  if (!resp.ok) throw giteeStatusError(resp.status);
  let release: GiteeRelease;
  try {
    release = (await resp.json()) as GiteeRelease;
  } catch {
    throw new WireError(WIRE_CODE.INTERNAL, UPDATE_MESSAGES.badResponse);
  }
  const result = buildUpdateInfo(cfg.currentVersion, release, platform, now());
  const releaseUrl = result.releaseUrl || `https://gitee.com/${encodeURIComponent(owner)}/${encodeURIComponent(repo)}/releases`;
  return {
    info: { ...result.info, releaseUrl },
    downloadUrl: result.downloadUrl,
    releaseUrl,
  };
}

/** 给下载地址追加只读令牌（仅服务层下载时使用，不暴露给 UI/日志）。 */
export function withAccessToken(url: string, token: string): string {
  const t = (token ?? '').trim();
  if (!t) return url;
  try {
    const parsed = new URL(url);
    if (!parsed.searchParams.get('access_token')) parsed.searchParams.set('access_token', t);
    return parsed.toString();
  } catch {
    return url;
  }
}
