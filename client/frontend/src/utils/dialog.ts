/**
 * 弹层焦点管理（docs/06 §12）：
 *  - 打开时记录触发元素并把焦点移入弹层；
 *  - Tab / Shift+Tab 在弹层内首尾循环（焦点陷阱）；
 *  - 关闭后焦点归还触发元素。
 */
import { nextTick, onBeforeUnmount, watch } from 'vue';
import type { Ref } from 'vue';

const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

function focusableIn(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
    (element) => element.getClientRects().length > 0 && element.getAttribute('aria-hidden') !== 'true',
  );
}

export function trapTab(event: KeyboardEvent, container: HTMLElement | null): void {
  if (event.key !== 'Tab' || container === null) return;
  const items = focusableIn(container);
  if (items.length === 0) {
    event.preventDefault();
    container.focus();
    return;
  }
  const first = items[0]!;
  const last = items[items.length - 1]!;
  const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  if (event.shiftKey) {
    if (active === first || active === null || !container.contains(active)) {
      event.preventDefault();
      last.focus();
    }
  } else if (active === last || active === null || !container.contains(active)) {
    event.preventDefault();
    first.focus();
  }
}

export function useDialogFocus(
  open: () => boolean,
  container: Ref<HTMLElement | null>,
  initial?: Ref<HTMLElement | null>,
): { onTab: (event: KeyboardEvent) => void } {
  let trigger: HTMLElement | null = null;

  watch(
    open,
    async (isOpen) => {
      if (isOpen) {
        const active = document.activeElement;
        trigger = active instanceof HTMLElement ? active : null;
        await nextTick();
        const items = container.value === null ? [] : focusableIn(container.value);
        const target = initial?.value ?? items[0] ?? container.value;
        target?.focus();
      } else {
        const restore = trigger;
        trigger = null;
        await nextTick();
        if (restore !== null && document.contains(restore)) restore.focus();
      }
    },
    { immediate: true },
  );

  onBeforeUnmount(() => {
    if (trigger !== null && document.contains(trigger)) trigger.focus();
  });

  return {
    onTab(event: KeyboardEvent): void {
      trapTab(event, container.value);
    },
  };
}
