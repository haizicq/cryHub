import { readonly, ref } from 'vue';

export type ToastTone = 'success' | 'danger' | 'warning' | 'info';

/** 可选动作：用于「新消息通知」点击定位到信道/消息（docs/06 §7.6）。 */
export interface ToastAction {
  label: string;
  run: () => void;
}

export interface ToastItem {
  id: number;
  tone: ToastTone;
  message: string;
  action?: ToastAction;
}

const items = ref<ToastItem[]>([]);
const timers = new Map<number, number>();
let nextId = 0;

export const toasts = readonly(items);

export function dismissToast(id: number): void {
  const timer = timers.get(id);
  if (timer !== undefined) {
    window.clearTimeout(timer);
    timers.delete(id);
  }
  items.value = items.value.filter((item) => item.id !== id);
}

/** 顶部居中，2s 自动消失（docs/06 §5 Toast）。同一文案在可见期内不重复堆积。 */
export function pushToast(
  message: string,
  tone: ToastTone = 'info',
  ttlMs = 2000,
  action?: ToastAction,
): number {
  const existing = items.value.find((item) => item.message === message && item.tone === tone);
  if (existing) return existing.id;

  nextId += 1;
  const id = nextId;
  const item: ToastItem = action === undefined ? { id, tone, message } : { id, tone, message, action };
  items.value = [...items.value, item].slice(-3);

  if (ttlMs > 0) {
    timers.set(id, window.setTimeout(() => dismissToast(id), ttlMs));
  }
  return id;
}

/** 点击 Toast：有动作先执行再关闭，否则直接关闭。 */
export function activateToast(id: number): void {
  const item = items.value.find((entry) => entry.id === id);
  dismissToast(id);
  item?.action?.run();
}
