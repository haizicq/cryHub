import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, type FailedMessage } from '@/api';

/** 发送失败消息列表（跨信道/单聊，右上角铃铛徽标与失败列表弹层共用）。 */
export const useFailedStore = defineStore('failed', () => {
  const items = ref<FailedMessage[]>([]);
  const loading = ref(false);
  const count = computed(() => items.value.length);

  async function load(): Promise<void> {
    if (loading.value) return;
    loading.value = true;
    try {
      items.value = await getBridge().messages.failed();
    } catch {
      // 忽略失败列表加载错误，保留上次结果
    } finally {
      loading.value = false;
    }
  }

  function clear(): void {
    items.value = [];
    loading.value = false;
  }

  async function removeItem(channelId: string, messageId: string): Promise<void> {
    try {
      await getBridge().messages.deleteFailed(channelId, messageId);
      items.value = items.value.filter((item) => item.id !== messageId);
    } catch {
      // 保留当前列表，下次刷新重试
    }
  }

  async function clearAll(): Promise<void> {
    try {
      await getBridge().messages.clearFailed();
      items.value = [];
    } catch {
      // 保留当前列表，下次刷新重试
    }
  }

  return { items, loading, count, load, clear, removeItem, clearAll };
});
