import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, parseAppError, type PersonalPreview, type PreviewContent } from '@/api';

export type PreviewSource = 'transfer' | 'personal';

export interface ActivePreview {
  source: PreviewSource;
  id: string;
  content: PreviewContent | PersonalPreview;
}

export const usePreviewStore = defineStore('preview', () => {
  const active = ref<ActivePreview | null>(null);
  const loading = ref(false);
  const error = ref<string | null>(null);

  const kind = computed(() => active.value?.content.kind ?? null);
  const isImage = computed(() => active.value?.content.kind === 'image');
  const isTextLike = computed(
    () => active.value?.content.kind === 'text' || active.value?.content.kind === 'csv' || active.value?.content.kind === 'markdown',
  );
  const dataUrl = computed(() => (active.value?.content as PreviewContent | PersonalPreview | null)?.dataUrl ?? null);
  const text = computed(() => (active.value?.content as PreviewContent | PersonalPreview | null)?.text ?? null);
  const truncated = computed(() => !!(active.value?.content as PreviewContent | PersonalPreview | null)?.truncated);

  function close(): void {
    active.value = null;
    error.value = null;
    loading.value = false;
  }

  async function openTransfer(transferId: string): Promise<PreviewContent | null> {
    loading.value = true;
    error.value = null;
    try {
      const content = await getBridge().transfers.previewContent(transferId);
      active.value = { source: 'transfer', id: transferId, content };
      return content;
    } catch (err) {
      const e = parseAppError(err);
      error.value = e.message;
      active.value = null;
      return null;
    } finally {
      loading.value = false;
    }
  }

  async function openPersonal(fileId: string): Promise<PersonalPreview | null> {
    loading.value = true;
    error.value = null;
    try {
      const content = await getBridge().personalFiles.previewFile(fileId);
      active.value = { source: 'personal', id: fileId, content };
      return content;
    } catch (err) {
      const e = parseAppError(err);
      error.value = e.message;
      active.value = null;
      return null;
    } finally {
      loading.value = false;
    }
  }

  function clear(): void {
    active.value = null;
    error.value = null;
    loading.value = false;
  }

  return { active, loading, error, kind, isImage, isTextLike, dataUrl, text, truncated, openTransfer, openPersonal, close, clear };
});
