import { describe, expect, it } from 'vitest';
import {
  parseUpdateRepo,
  compareVersions,
  pickInstallerAsset,
  buildUpdateInfo,
  checkForUpdate,
  withAccessToken,
  UPDATE_MESSAGES,
  type GiteeRelease,
} from '@/core/update/update';
import { UPDATE_CONFIG } from '@/config/update';
import { WireError, WIRE_CODE } from '@/core/protocol/errors';

const RELEASE: GiteeRelease = {
  tag_name: 'v0.2.3',
  name: '归墟 0.2.3',
  body: '修复若干问题\n新增预览白名单',
  created_at: '2026-12-19T08:00:00+08:00',
  html_url: 'https://gitee.com/cryhub/cryhub/releases/tag/v0.2.3',
  assets: [
    { name: 'notes.txt', size: 12, browser_download_url: 'https://gitee.com/cryhub/cryhub/releases/download/v0.2.3/notes.txt' },
    { name: 'CryHub-Mobile-0.2.3.apk', size: 12_345_678, browser_download_url: 'https://gitee.com/cryhub/cryhub/releases/download/v0.2.3/CryHub-Mobile-0.2.3.apk' },
  ],
};

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

describe('版本比较与仓库解析', () => {
  it('compareVersions（去 v 前缀，数值段比较，预发布低于正式版）', () => {
    expect(compareVersions('v1.2.3', '1.2.3')).toBe(0);
    expect(compareVersions('1.2.10', '1.2.9')).toBe(1);
    expect(compareVersions('0.2.3', '0.2.2')).toBe(1);
    expect(compareVersions('0.2.0', '0.1.99')).toBe(1);
    expect(compareVersions('0.1.0', '0.1.0')).toBe(0);
    expect(compareVersions('0.1.0', '0.2.0')).toBe(-1);
    expect(compareVersions('1.0.0', '1.0.0-beta')).toBe(1);
    expect(compareVersions('1.0.0-beta', '1.0.0')).toBe(-1);
    expect(compareVersions('1.0.0-alpha', '1.0.0-beta')).toBe(-1);
    expect(compareVersions('V2.0', 'v2.0.0')).toBe(0);
  });

  it('parseUpdateRepo 支持 owner/repo 与完整链接', () => {
    expect(parseUpdateRepo('cryhub/cryhub')).toEqual({ owner: 'cryhub', repo: 'cryhub' });
    expect(parseUpdateRepo('https://gitee.com/cryhub/cryhub')).toEqual({ owner: 'cryhub', repo: 'cryhub' });
    expect(parseUpdateRepo('https://gitee.com/cryhub/cryhub.git/')).toEqual({ owner: 'cryhub', repo: 'cryhub' });
    expect(parseUpdateRepo('  gitee.com/cryhub/cryhub  ')).toEqual({ owner: 'gitee.com', repo: 'cryhub' });
    expect(() => parseUpdateRepo('')).toThrow(UPDATE_MESSAGES.notConfigured);
    expect(() => parseUpdateRepo('onlyowner')).toThrow();
  });
});

describe('安装包选择与 UpdateInfo 构造', () => {
  it('Android 选择 .apk（优先含 cryhub），H5 不自动安装', () => {
    const apk = pickInstallerAsset(RELEASE.assets, 'android');
    expect(apk?.name).toBe('CryHub-Mobile-0.2.3.apk');
    expect(pickInstallerAsset(RELEASE.assets, 'ios')).toBeNull();
    expect(pickInstallerAsset([], 'android')).toBeNull();
    expect(
      pickInstallerAsset(
        [
          { name: 'other.apk', size: 1, browser_download_url: 'https://x/other.apk' },
          { name: 'CryHub-Setup-0.3.apk', size: 2, browser_download_url: 'https://x/cryhub.apk' },
        ],
        'android',
      )?.name,
    ).toBe('CryHub-Setup-0.3.apk');
  });

  it('buildUpdateInfo：有更新 / 无更新 / canInstall 规则', () => {
    const now = 1700000000123;
    const android = buildUpdateInfo('0.1.0', RELEASE, 'android', now);
    expect(android.info.currentVersion).toBe('0.1.0');
    expect(android.info.latestVersion).toBe('v0.2.3');
    expect(android.info.hasUpdate).toBe(true);
    expect(android.info.title).toBe('归墟 0.2.3');
    expect(android.info.notes).toContain('预览白名单');
    expect(android.info.publishedAt).toBe('2026-12-19T08:00:00+08:00');
    expect(android.info.assetName).toBe('CryHub-Mobile-0.2.3.apk');
    expect(android.info.assetSize).toBe(12_345_678);
    expect(android.info.canInstall).toBe(true);
    expect(android.info.checkedAt).toBe(now);
    expect(android.downloadUrl).toContain('.apk');
    expect(android.releaseUrl).toContain('/releases/tag/v0.2.3');

    const h5 = buildUpdateInfo('0.1.0', RELEASE, 'h5', now);
    expect(h5.info.hasUpdate).toBe(true);
    expect(h5.info.canInstall).toBe(false);
    expect(h5.info.assetName).toBe('CryHub-Mobile-0.2.3.apk');

    const same = buildUpdateInfo('0.2.3', { ...RELEASE, tag_name: 'v0.2.3' }, 'android', now);
    expect(same.info.hasUpdate).toBe(false);
    expect(same.info.canInstall).toBe(false);

    const noAsset = buildUpdateInfo('0.1.0', { ...RELEASE, assets: [] }, 'android', now);
    expect(noAsset.info.hasUpdate).toBe(true);
    expect(noAsset.info.canInstall).toBe(false);
    expect(noAsset.info.assetName).toBe('');
    expect(noAsset.downloadUrl).toBeNull();

    expect(() => buildUpdateInfo('0.1.0', { ...RELEASE, tag_name: '  ' }, 'android', now)).toThrow(UPDATE_MESSAGES.badResponse);
  });

  it('withAccessToken 仅追加只读令牌且幂等', () => {
    expect(withAccessToken('https://gitee.com/a/b.apk', '')).toBe('https://gitee.com/a/b.apk');
    expect(withAccessToken('https://gitee.com/a/b.apk', 'tok')).toBe('https://gitee.com/a/b.apk?access_token=tok');
    expect(withAccessToken('https://gitee.com/a/b.apk?x=1', 'tok')).toBe('https://gitee.com/a/b.apk?x=1&access_token=tok');
  });
});

describe('checkForUpdate（Gitee Releases API 解析）', () => {
  it('成功解析、请求地址与令牌', async () => {
    const calls: string[] = [];
    const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push(String(input));
      expect(init?.headers).toMatchObject({ Accept: 'application/json' });
      return jsonResponse(RELEASE);
    }) as typeof fetch;
    const res = await checkForUpdate({
      config: {
        android: { repo: 'https://gitee.com/cryhub/cryhub', token: 'secret-token' },
        apiBase: 'https://gitee.com/api/v5',
        currentVersion: '0.1.0',
      },
      fetchImpl,
      platform: 'android',
      now: () => 1700000000000,
    });
    expect(calls.length).toBe(1);
    expect(calls[0]).toBe('https://gitee.com/api/v5/repos/cryhub/cryhub/releases/latest?access_token=secret-token');
    expect(res.info.hasUpdate).toBe(true);
    expect(res.info.canInstall).toBe(true);
    expect(res.info.checkedAt).toBe(1700000000000);
    expect(res.info.releaseUrl).toBe('https://gitee.com/cryhub/cryhub/releases/tag/v0.2.3');
    expect(res.downloadUrl).toContain('CryHub-Mobile-0.2.3.apk');
    // UpdateInfo 不含令牌
    expect(JSON.stringify(res.info)).not.toContain('secret-token');

    // 无 token 不追加参数；H5 平台
    const calls2: string[] = [];
    const res2 = await checkForUpdate({
      config: {
        android: { repo: 'cryhub/cryhub', token: '' },
        apiBase: 'https://gitee.com/api/v5',
        currentVersion: '0.1.0',
      },
      fetchImpl: (async (input: RequestInfo | URL) => {
        calls2.push(String(input));
        return jsonResponse(RELEASE);
      }) as typeof fetch,
      platform: 'h5',
    });
    expect(calls2[0]).toBe('https://gitee.com/api/v5/repos/cryhub/cryhub/releases/latest');
    expect(res2.info.canInstall).toBe(false);
  });

  it('错误映射：未配置 / 网络失败 / 401 / 404 / 429 / 坏响应', async () => {
    await expect(
      checkForUpdate({ config: { ...UPDATE_CONFIG, android: { ...UPDATE_CONFIG.android, repo: '' } } }),
    ).rejects.toMatchObject({
      code: WIRE_CODE.INTERNAL,
      message: UPDATE_MESSAGES.notConfigured,
    });
    const make = (resp: () => Promise<Response>) =>
      checkForUpdate({
        config: {
          android: { repo: 'o/r', token: '' },
          apiBase: 'https://x/api',
          currentVersion: '0.1.0',
        },
        fetchImpl: (() => resp()) as unknown as typeof fetch,
      });
    await expect(make(() => Promise.reject(new Error('offline')))).rejects.toMatchObject({ message: UPDATE_MESSAGES.network });
    await expect(make(() => Promise.resolve(new Response('no', { status: 401 })))).rejects.toMatchObject({ message: UPDATE_MESSAGES.unauthorized });
    await expect(make(() => Promise.resolve(new Response('no', { status: 403 })))).rejects.toMatchObject({ message: UPDATE_MESSAGES.unauthorized });
    await expect(make(() => Promise.resolve(new Response('no', { status: 404 })))).rejects.toMatchObject({ message: UPDATE_MESSAGES.notFound });
    try {
      await make(() => Promise.resolve(new Response('limit', { status: 429 })));
      throw new Error('should fail');
    } catch (err) {
      expect(err).toBeInstanceOf(WireError);
      expect((err as WireError).code).toBe(WIRE_CODE.RATE_LIMITED);
      expect((err as WireError).message).toBe(UPDATE_MESSAGES.rateLimited);
    }
    await expect(make(() => Promise.resolve(jsonResponse(RELEASE, 500)))).rejects.toMatchObject({ message: expect.stringContaining('HTTP 500') });
    await expect(make(() => Promise.resolve(new Response('not json{', { status: 200 })))).rejects.toMatchObject({
      message: UPDATE_MESSAGES.badResponse,
    });
    await expect(make(() => Promise.resolve(jsonResponse({ tag_name: '' })))).rejects.toMatchObject({ message: UPDATE_MESSAGES.badResponse });
  });
});
