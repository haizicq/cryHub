/**
 * 打开发行页 / 外部下载链接（版本更新在 H5 / iOS 上仅提供跳转，不自动安装）。
 * App 壳优先使用 plus.runtime.openURL；H5 使用新窗口打开。
 */
export function openExternalUrl(url: string | null | undefined): boolean {
  const target = (url ?? '').trim();
  if (!/^https?:\/\//i.test(target)) return false;
  try {
    const plus = (globalThis as unknown as { plus?: { runtime?: { openURL?: (u: string) => void } } }).plus;
    if (plus?.runtime?.openURL) {
      plus.runtime.openURL(target);
      return true;
    }
    if (typeof window !== 'undefined' && typeof window.open === 'function') {
      window.open(target, '_blank', 'noopener,noreferrer');
      return true;
    }
  } catch {
    return false;
  }
  return false;
}
