import { ref } from 'vue';

/** 当前界面语言。'zh-CN' = 中文（产品名归墟），'en' = English（产品名 CryHub）。 */
export type Language = 'zh-CN' | 'en';

export const language = ref<Language>('zh-CN');

export function normalizeLanguage(value: unknown): Language {
  return value === 'en' ? 'en' : 'zh-CN';
}

export function setLanguage(next: Language): void {
  language.value = next;
  if (typeof document !== 'undefined') {
    document.documentElement.lang = next;
    document.documentElement.dataset.lang = next;
    document.title = appName();
  }
}

/** 产品名随语言变化：中文归墟，英文 CryHub。 */
export function appName(): string {
  return language.value === 'zh-CN' ? '归墟' : 'CryHub';
}
