<script setup lang="ts">
import { computed, ref } from 'vue';
import { onLoad, onUnload } from '@dcloudio/uni-app';
import '@/styles/index.css';
import type { MessageHit } from '@/api';
import { t } from '@/i18n';
import { useChannelStore, useSearchStore, useVaultStore } from '@/stores';
import AppNav from '@/components/ui/AppNav.vue';
import EmptyState from '@/components/ui/EmptyState.vue';
import SegmentedTabs from '@/components/ui/SegmentedTabs.vue';
import ToastHost from '@/components/ui/ToastHost.vue';
import UiIcon from '@/components/ui/UiIcon.vue';
import { useVaultGuard } from '@/components/ui/useVaultGuard';
import { navigateBackOr, useBackPress } from '@/components/ui/useBackPress';
import { eventValue } from '@/components/ui/events';
import {
  formatDateTime,
  highlightSegments,
  shortId,
  uiLabel,
} from '@/components/ui/labels';

useVaultGuard();

const vault = useVaultStore();
const searchStore = useSearchStore();
const channels = useChannelStore();

const query = ref('');
const scope = ref<'conversation' | 'global'>('global');
const contextChannelId = ref('');
const contextPeerId = ref<string | null>(null);
const searched = ref(false);
const localError = ref('');
let debounceTimer: ReturnType<typeof setTimeout> | null = null;

const hasContext = computed(() => !!contextChannelId.value);
const scopeItems = computed(() => [
  { key: 'conversation', label: t('search.inConversation') },
  { key: 'global', label: t('search.global') },
]);
const contextLabel = computed(() => {
  if (!contextChannelId.value) return '';
  const ch = channels.channels.find((c) => c.id === contextChannelId.value);
  const name = ch?.name ?? shortId(contextChannelId.value, 4);
  if (!contextPeerId.value) return `${name} · ${uiLabel('群聊', 'Group')}`;
  const member = (channels.membersByChannel[contextChannelId.value] ?? []).find(
    (m) => m.id === contextPeerId.value,
  );
  return `${name} · ${uiLabel('单聊', 'Direct')} · ${member?.displayName ?? shortId(contextPeerId.value, 4)}`;
});
const results = computed<MessageHit[]>(() => searchStore.results);
const loading = computed(() => searchStore.loading);
const activeError = computed(() => localError.value || searchStore.lastError || '');

onLoad(async (params?: Record<string, unknown>) => {
  const st = await vault.init().catch(() => null);
  if (!st || st.state !== 'unlocked') return;
  contextChannelId.value = String(params?.channelId ?? '').toUpperCase();
  contextPeerId.value = params?.peerId ? String(params.peerId).toLowerCase() : null;
  scope.value = contextChannelId.value ? 'conversation' : 'global';
  try {
    if (channels.channels.length === 0) await channels.load();
    if (contextChannelId.value) await channels.loadMembers(contextChannelId.value).catch(() => undefined);
  } catch {
    // ignore
  }
  searchStore.clear();
  searched.value = false;
});

onUnload(() => {
  if (debounceTimer) clearTimeout(debounceTimer);
  searchStore.clear();
});

function scheduleSearch(): void {
  if (debounceTimer) clearTimeout(debounceTimer);
  debounceTimer = setTimeout(() => {
    void runSearch();
  }, 260);
}

function onInput(e: Event): void {
  query.value = eventValue(e);
  localError.value = '';
  if (!query.value.trim()) {
    if (debounceTimer) clearTimeout(debounceTimer);
    searchStore.clear();
    searched.value = false;
    return;
  }
  scheduleSearch();
}

function clearQuery(): void {
  query.value = '';
  if (debounceTimer) clearTimeout(debounceTimer);
  searchStore.clear();
  searched.value = false;
  localError.value = '';
}

async function runSearch(): Promise<void> {
  if (debounceTimer) {
    clearTimeout(debounceTimer);
    debounceTimer = null;
  }
  const q = query.value.trim();
  localError.value = '';
  if (!q) {
    searchStore.clear();
    searched.value = false;
    return;
  }
  searched.value = true;
  if (scope.value === 'conversation' && contextChannelId.value) {
    await searchStore.searchInConversation(contextChannelId.value, contextPeerId.value, q, 50);
  } else {
    await searchStore.search(q, 50);
  }
  if (searchStore.lastError) localError.value = searchStore.lastError;
}

async function onScopeChange(next: string): Promise<void> {
  if (next !== 'conversation' && next !== 'global') return;
  scope.value = next;
  if (query.value.trim()) await runSearch();
}

function hitContext(hit: MessageHit): string {
  const channelName = hit.channelName || channels.channels.find((c) => c.id === hit.message.channelId)?.name || shortId(hit.message.channelId, 4);
  if (hit.conversation === 'direct') {
    const peer = hit.peerName || (hit.peerId ? shortId(hit.peerId, 4) : uiLabel('成员', 'Member'));
    return `${channelName} · ${uiLabel('单聊', 'Direct')} · ${peer}`;
  }
  return `${channelName} · ${uiLabel('群聊', 'Group')}`;
}

function openHit(hit: MessageHit): void {
  const chId = hit.message.channelId.toUpperCase();
  let peer: string | null = null;
  if (hit.conversation === 'direct') {
    peer = hit.peerId ?? (chId === contextChannelId.value ? contextPeerId.value : null);
  }
  const peerQuery = peer ? `&peerId=${peer}` : '';
  uni.navigateTo({
    url: `/pages/chat/index?channelId=${chId}${peerQuery}&messageId=${hit.message.id}`,
  });
}

/** 返回时优先回到触发搜索的原聊天会话（栈无法返回时也可回到原会话）。 */
const backFallback = computed(() => {
  if (!contextChannelId.value) return '/pages/chat/index';
  const peer = contextPeerId.value ? `&peerId=${contextPeerId.value}` : '&group=1';
  return `/pages/chat/index?channelId=${contextChannelId.value}${peer}`;
});

useBackPress(() => {
  navigateBackOr(backFallback.value);
  return true;
});
</script>

<template>
  <view class="page">
    <AppNav :title="t('search.title')" :fallback="backFallback" />

    <view class="search-bar">
      <view class="search-bar__icon">
        <UiIcon name="search" :size="19" />
      </view>
      <input
        class="search-bar__input"
        type="text"
        :value="query"
        :placeholder="t('search.placeholder')"
        confirm-type="search"
        :focus="true"
        @input="onInput"
        @confirm="runSearch"
      />
      <view v-if="query" class="icon-btn icon-btn--plain" role="button" :aria-label="uiLabel('清空', 'Clear')" @tap="clearQuery">
        <UiIcon name="close" :size="17" />
      </view>
    </view>

    <view v-if="hasContext" class="search-scope">
      <SegmentedTabs :model-value="scope" :items="scopeItems" small @update:model-value="onScopeChange" />
      <text class="block fs-compact faint mt-1">
        {{ scope === 'conversation' ? contextLabel : uiLabel('全部会话', 'All conversations') }}
      </text>
    </view>

    <scroll-view scroll-y class="page-body">
      <view class="page-content pt-2">
        <view v-if="loading" class="flex items-center justify-center gap-2" style="padding: 28px 0">
          <view class="spinner" />
          <text class="muted fs-compact">{{ uiLabel('搜索中…', 'Searching…') }}</text>
        </view>

        <EmptyState
          v-else-if="activeError"
          icon="alert"
          tone="danger"
          :title="uiLabel('搜索失败', 'Search failed')"
          :description="activeError"
        >
          <view class="btn btn--soft btn--sm" role="button" @tap="runSearch">
            <UiIcon name="refresh" :size="15" />
            <text>{{ t('common.retry') }}</text>
          </view>
        </EmptyState>

        <template v-else-if="searched">
          <view v-if="results.length > 0" class="search-meta mb-2">
            <text>{{ t('search.results', { n: results.length }) }}</text>
          </view>
          <EmptyState
            v-if="results.length === 0"
            icon="search"
            :title="t('search.empty')"
            :description="uiLabel('可尝试更短的关键词或切换范围', 'Try shorter keywords or another scope')"
          />
          <view v-else class="stack">
            <view
              v-for="hit in results"
              :key="hit.message.id"
              class="card search-result"
              @tap="openHit(hit)"
            >
              <view class="search-result__head">
                <UiIcon :name="hit.conversation === 'direct' ? 'user' : 'users'" :size="14" />
                <text class="tag" :class="hit.conversation === 'direct' ? 'tag--accent' : 'tag--muted'">{{ hitContext(hit) }}</text>
                <text class="search-result__sender">{{ hit.message.senderName }}</text>
                <text class="faint">{{ formatDateTime(hit.message.ts) }}</text>
              </view>
              <text class="search-result__snippet">
                <text
                  v-for="(seg, si) in highlightSegments(hit.snippet, query)"
                  :key="si"
                  :class="{ hl: seg.match }"
                >{{ seg.text }}</text>
              </text>
            </view>
          </view>
        </template>

        <EmptyState
          v-else
          icon="search"
          :title="uiLabel('搜索会话消息', 'Search messages')"
          :description="hasContext
            ? uiLabel('支持会话内搜索与全局搜索', 'Search in this conversation or globally')
            : uiLabel('在全部群聊与单聊的本地密文中搜索', 'Search across all local encrypted chats')"
        />
      </view>
    </scroll-view>
    <ToastHost />
  </view>
</template>
