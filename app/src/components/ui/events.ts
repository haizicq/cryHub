/** uni-app / 原生事件兼容取值（H5 与 App webview 的事件结构不同）。 */
export function eventValue(e: unknown): string {
  const ev = (e ?? {}) as {
    detail?: { value?: unknown };
    target?: { value?: unknown };
  };
  const raw = ev.detail?.value !== undefined ? ev.detail.value : ev.target?.value;
  if (raw === undefined || raw === null) return '';
  return typeof raw === 'string' ? raw : String(raw);
}

export function eventChecked(e: unknown): boolean {
  const ev = (e ?? {}) as {
    detail?: { value?: unknown };
    target?: { checked?: unknown };
  };
  if (ev.detail?.value !== undefined) return !!ev.detail.value;
  return !!ev.target?.checked;
}
