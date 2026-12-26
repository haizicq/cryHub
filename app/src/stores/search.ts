import { defineStore } from 'pinia';
import { ref } from 'vue';
import { getBridge, parseAppError, type MessageHit } from '@/api';

export const useSearchStore = defineStore('search', () => {
  const query = ref('');
  const results = ref<MessageHit[]>([]);
  const loading = ref(false);
  const lastError = ref<string | null>(null);
  const scope = ref<{ channelId: string; peerId: string | null } | null>(null);

  async function search(nextQuery: string, limit = 50): Promise<MessageHit[]> {
    query.value = nextQuery;
    scope.value = null;
    lastError.value = null;
    if (!nextQuery.trim()) {
      results.value = [];
      return [];
    }
    loading.value = true;
    try {
      results.value = await getBridge().messages.search(nextQuery, limit);
      return results.value;
    } catch (err) {
      const e = parseAppError(err);
      lastError.value = e.message;
      results.value = [];
      return [];
    } finally {
      loading.value = false;
    }
  }

  async function searchInConversation(channelId: string, peerId: string | null, nextQuery: string, limit = 50): Promise<MessageHit[]> {
    query.value = nextQuery;
    scope.value = { channelId: channelId.toUpperCase(), peerId: peerId ? peerId.toLowerCase() : null };
    lastError.value = null;
    if (!nextQuery.trim()) {
      results.value = [];
      return [];
    }
    loading.value = true;
    try {
      results.value = await getBridge().messages.searchInConversation(channelId, peerId, nextQuery, limit);
      return results.value;
    } catch (err) {
      const e = parseAppError(err);
      lastError.value = e.message;
      results.value = [];
      return [];
    } finally {
      loading.value = false;
    }
  }

  function clear(): void {
    query.value = '';
    results.value = [];
    lastError.value = null;
    scope.value = null;
  }

  return { query, results, loading, lastError, scope, search, searchInConversation, clear };
});
