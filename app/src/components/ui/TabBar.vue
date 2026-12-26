<script setup lang="ts">
import { computed } from 'vue';
import { t } from '@/i18n';
import { useChannelStore } from '@/stores';
import { formatUnread } from './labels';
import UiIcon from './UiIcon.vue';

type TabKey = 'chat' | 'connect' | 'personal' | 'settings';

const props = defineProps<{ active: TabKey }>();
const channels = useChannelStore();
const chatBadge = computed(() => formatUnread(channels.unreadTotal));

const items: Array<{ key: TabKey; icon: string; label: string; url: string }> = [
  { key: 'chat', icon: 'message', label: 'nav.chats', url: '/pages/chat/index' },
  { key: 'connect', icon: 'wifi', label: 'nav.connect', url: '/pages/connect/index' },
  { key: 'personal', icon: 'folder', label: 'nav.personal', url: '/pages/personal/index' },
  { key: 'settings', icon: 'settings', label: 'nav.settings', url: '/pages/settings/index' },
];

function go(key: TabKey, url: string): void {
  if (key === props.active) return;
  uni.reLaunch({ url });
}
</script>

<template>
  <view class="tabbar">
    <view
      v-for="item in items"
      :key="item.key"
      class="tabbar__item"
      :class="{ 'tabbar__item--active': item.key === active }"
      role="button"
      :aria-label="t(item.label)"
      @tap="go(item.key, item.url)"
    >
      <view class="tabbar__icon">
        <UiIcon :name="item.icon" :size="22" :stroke-width="item.key === active ? 2.1 : 1.7" />
        <text v-if="item.key === 'chat' && chatBadge" class="unread-badge tabbar__badge">{{ chatBadge }}</text>
      </view>
      <text>{{ t(item.label) }}</text>
    </view>
  </view>
</template>
