<script setup lang="ts">
/** 64px 图标栏（docs/06 §2、§5 RailNav）：选中项左侧 2px 主色条。 */
import { FolderDown, FolderLock, Lock, MessageSquare, Search, Settings, Wifi } from 'lucide-vue-next';
import { computed } from 'vue';
import type { Component } from 'vue';

import { t } from '@/i18n';
import { formatUnread } from '@/utils/format';
import type { RailView } from '@/utils/nav';

import IconButton from './IconButton.vue';

defineProps<{
  active: RailView;
  unreadTotal: number;
}>();

const emit = defineEmits<{
  select: [view: RailView];
  lock: [];
}>();

interface RailItem {
  view: RailView;
  label: string;
  icon: Component;
}

const items = computed<RailItem[]>(() => [
  { view: 'messages', label: t('消息'), icon: MessageSquare },
  { view: 'connect', label: t('连接'), icon: Wifi },
  { view: 'files', label: t('文件'), icon: FolderDown },
  { view: 'personal', label: t('个人文件'), icon: FolderLock },
  { view: 'search', label: t('搜索'), icon: Search },
  { view: 'settings', label: t('设置'), icon: Settings },
]);
</script>

<template>
  <nav class="rail" :aria-label="t('主导航')">
    <div class="top">
      <div v-for="item in items" :key="item.view" class="slot">
        <span v-if="active === item.view" class="indicator" aria-hidden="true" />
        <IconButton
          :label="item.view === 'search' ? t('全局搜索（Ctrl+F）') : item.label"
          :tip="item.view === 'search' ? t('搜索 Ctrl+F') : item.label"
          :pressed="active === item.view"
          @click="emit('select', item.view)"
        >
          <component :is="item.icon" />
        </IconButton>
        <span
          v-if="item.view === 'messages' && unreadTotal > 0"
          class="badge"
          role="status"
          :aria-label="t('{count} 条未读', { count: unreadTotal })"
        >
          {{ formatUnread(unreadTotal) }}
        </span>
      </div>
    </div>

    <div class="bottom">
      <IconButton :label="t('立即锁定（Ctrl+L）')" :tip="t('锁定 Ctrl+L')" @click="emit('lock')">
        <Lock />
      </IconButton>
    </div>
  </nav>
</template>

<style scoped>
.rail {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  width: var(--rail-width);
  flex: 0 0 var(--rail-width);
  padding: 10px 0;
  background: transparent;
  border: 0;
}

.top,
.bottom {
  gap: 6px;
}

.top,
.bottom {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  align-items: center;
}

.slot {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
}

.indicator {
  position: absolute;
  left: 3px;
  top: 50%;
  width: 3px;
  height: 22px;
  transform: translateY(-50%);
  border-radius: 999px;
  background: linear-gradient(180deg, var(--accent), var(--accent-2));
  box-shadow: 0 0 14px var(--accent-soft-strong);
}

.badge {
  position: absolute;
  top: 3px;
  right: 7px;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: 999px;
  background: linear-gradient(135deg, var(--badge-unread-bg), var(--badge-unread-bg-strong));
  color: var(--badge-unread-fg);
  font-size: var(--fs-numeric);
  font-weight: 650;
  line-height: 16px;
  text-align: center;
  box-shadow: 0 2px 10px var(--badge-unread-shadow);
}

@media (max-width: 1099px) {
  .rail {
    width: var(--rail-narrow-width);
    flex-basis: var(--rail-narrow-width);
  }
}
</style>
