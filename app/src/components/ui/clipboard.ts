import { getBridge } from '@/api';
import { t } from '@/i18n';
import type { AppError } from '@/api';
import { useToastStore } from '@/stores';
import { uiLabel } from './labels';

/** 通过桥接层写入剪贴板（敏感内容自动清除），并弹出结果 Toast。 */
export async function copyText(
  text: string,
  sensitive = false,
  successMessage?: string,
): Promise<boolean> {
  const toast = useToastStore();
  try {
    if (!text) {
      toast.push({ code: 'INTERNAL', message: uiLabel('没有可复制的内容', 'Nothing to copy') }, 'info');
      return false;
    }
    await getBridge().system.clipboardCopy(text, sensitive);
    toast.success(successMessage ?? t('toast.copied'));
    return true;
  } catch (err) {
    const e = (err ?? {}) as Partial<AppError>;
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
    return false;
  }
}
