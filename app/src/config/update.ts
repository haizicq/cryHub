/**
 * 版本更新配置（Gitee Releases）——移动端独立一套（Android）。
 *
 * 本文件只负责移动端（Android）更新仓库与只读令牌；PC 端 Windows / macOS Intel / macOS Apple Silicon
 * 各自独立配置见 client/internal/service/update_config.go，两端互不影响。
 *
 * 用法：
 *  1. 在 Gitee 仓库创建「发行版（Release）」，Tag 写版本号（如 v0.1.1），
 *     上传 Android 安装包附件（如 CryHub-Mobile-0.1.1.apk）。
 *  2. 把仓库填到 `android.repo`（支持 `owner/repo` 或 `https://gitee.com/owner/repo`），
 *     私有仓库填写只读令牌到 `android.token`；公开仓库可留空（APK 包内 token 可被查看）。
 *  3. 也可用构建环境变量覆盖：
 *     VITE_CRYHUB_UPDATE_ANDROID_REPO / VITE_CRYHUB_UPDATE_ANDROID_TOKEN
 *     （兼容旧变量 VITE_CRYHUB_UPDATE_REPO / VITE_CRYHUB_UPDATE_TOKEN）。
 */
export interface UpdateTargetConfig {
  /** Gitee 仓库：`owner/repo` 或完整链接；留空表示未配置。 */
  repo: string;
  /** Gitee 私人令牌（可选，私有仓库只读权限即可）。 */
  token: string;
}

export interface UpdateConfig {
  /** 移动端 Android 独立更新渠道配置。 */
  android: UpdateTargetConfig;
  /** Gitee API v5 基础地址。 */
  apiBase: string;
  /** 当前应用版本（用于比较）。 */
  currentVersion: string;
}

function envValue(key: string): string {
  try {
    const env = (import.meta as unknown as { env?: Record<string, string | undefined> }).env;
    return env?.[key] ?? '';
  } catch {
    return '';
  }
}

export const UPDATE_CONFIG: UpdateConfig = {
  android: {
    repo: envValue('VITE_CRYHUB_UPDATE_ANDROID_REPO') || envValue('VITE_CRYHUB_UPDATE_REPO') || '',
    token: envValue('VITE_CRYHUB_UPDATE_ANDROID_TOKEN') || envValue('VITE_CRYHUB_UPDATE_TOKEN') || '',
  },
  apiBase: 'https://gitee.com/api/v5',
  currentVersion: '0.1.0',
};
