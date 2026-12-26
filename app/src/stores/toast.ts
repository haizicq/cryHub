import { defineStore } from 'pinia';
import { ref } from 'vue';
import type { AppError } from '@/api/types';

export interface ToastItem {
  id: number;
  code: string;
  message: string;
  kind: 'error' | 'success' | 'info';
  createdAt: number;
  /** 可选：点击 Toast 时执行的动作（如跳转会话）。 */
  action?: () => void;
}

let seq = 0;

export const useToastStore = defineStore('toast', () => {
  const items = ref<ToastItem[]>([]);
  const timers = new Map<number, ReturnType<typeof setTimeout>>();

  function push(
    input: { code?: string; message: string },
    kind: ToastItem['kind'] = 'error',
    durationMs = 5000,
    action?: () => void,
  ): ToastItem {
    const code = input.code ?? 'INTERNAL';
    const now = Date.now();
    // 同 code+message 5s 内去重
    const dup = items.value.find((t) => t.code === code && t.message === input.message && now - t.createdAt < 5000);
    if (dup) return dup;
    const item: ToastItem = { id: ++seq, code, message: input.message, kind, createdAt: now, ...(action ? { action } : {}) };
    items.value = [...items.value, item];
    if (durationMs > 0) {
      const timer = setTimeout(() => remove(item.id), durationMs);
      timers.set(item.id, timer);
    }
    return item;
  }

  function remove(id: number): void {
    const timer = timers.get(id);
    if (timer) {
      clearTimeout(timer);
      timers.delete(id);
    }
    items.value = items.value.filter((t) => t.id !== id);
  }

  function pushError(err: AppError | { code?: string; message?: string } | null | undefined): ToastItem | null {
    if (!err) return null;
    return push({ code: err.code ?? 'INTERNAL', message: err.message ?? '未知错误' }, 'error');
  }

  function success(message: string): ToastItem {
    return push({ code: 'OK', message }, 'success', 3000);
  }

  function info(message: string): ToastItem {
    return push({ code: 'INFO', message }, 'info', 3000);
  }

  function clear(): void {
    for (const timer of timers.values()) clearTimeout(timer);
    timers.clear();
    items.value = [];
  }

  return { items, push, pushError, success, info, remove, clear };
});
