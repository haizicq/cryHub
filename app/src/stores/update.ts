import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, parseAppError, type UpdateInfo, type UpdateProgress } from '@/api';

export const useUpdateStore = defineStore('update', () => {
  const info = ref<UpdateInfo | null>(null);
  const progress = ref<UpdateProgress | null>(null);
  const checking = ref(false);
  const downloading = ref(false);
  const error = ref<string | null>(null);

  const hasUpdate = computed(() => !!info.value?.hasUpdate);
  const releaseUrl = computed(() => info.value?.releaseUrl ?? null);
  const percent = computed(() => progress.value?.percent ?? 0);

  function applyProgress(p: UpdateProgress): void {
    progress.value = p;
  }

  async function check(): Promise<UpdateInfo | null> {
    checking.value = true;
    error.value = null;
    try {
      info.value = await getBridge().system.checkUpdate();
      return info.value;
    } catch (err) {
      const e = parseAppError(err);
      error.value = e.message;
      return null;
    } finally {
      checking.value = false;
    }
  }

  async function download(): Promise<boolean> {
    if (downloading.value) return false;
    downloading.value = true;
    error.value = null;
    progress.value = { phase: 'downloading', downloaded: 0, total: info.value?.assetSize ?? 0, percent: 0 };
    try {
      await getBridge().system.downloadUpdate();
      return true;
    } catch (err) {
      const e = parseAppError(err);
      error.value = e.message;
      progress.value = null;
      return false;
    } finally {
      downloading.value = false;
    }
  }

  function reset(): void {
    info.value = null;
    progress.value = null;
    error.value = null;
  }

  return { info, progress, checking, downloading, error, hasUpdate, releaseUrl, percent, applyProgress, check, download, reset };
});
