<script setup lang="ts">
/** 64px 图标栏（docs/06 §2、§5 RailNav）：选中项左侧 2px 主色条。 */
import { FolderDown, Lock, MessageSquare, Search, Settings } from 'lucide-vue-next';
import type { Component } from 'vue';

import { formatUnread } from '@/utils/format';
import type { RailView } from '@/utils/nav';

import IconButton from './IconButton.vue';

defineProps<{
  active: RailView;
  unreadTotal: number;
}>();

const emit = defineEmits<{
  select: [view: RailView];
  search: [];
  lock: [];
}>();

interface RailItem {
  view: RailView;
  label: string;
  icon: Component;
}

const items: RailItem[] = [
  { view: 'messages', label: '消息', icon: MessageSquare },
  { view: 'files', label: '文件', icon: FolderDown },
  { view: 'settings', label: '设置', icon: Settings },
];
</script>

<template>
  <nav class="rail" aria-label="主导航">
    <div class="top">
      <div v-for="item in items" :key="item.view" class="slot">
        <span v-if="active === item.view" class="indicator" aria-hidden="true" />
        <IconButton
          :label="item.label"
          :tip="item.label"
          :pressed="active === item.view"
          @click="emit('select', item.view)"
        >
          <component :is="item.icon" />
        </IconButton>
        <span v-if="item.view === 'messages' && unreadTotal > 0" class="badge" aria-hidden="true">
          {{ formatUnread(unreadTotal) }}
        </span>
      </div>

      <div class="slot">
        <IconButton label="搜索（Ctrl+K）" tip="搜索 Ctrl+K" @click="emit('search')">
          <Search />
        </IconButton>
      </div>
    </div>

    <div class="bottom">
      <IconButton label="立即锁定（Ctrl+L）" tip="锁定 Ctrl+L" @click="emit('lock')">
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
  padding: var(--space-2) 0;
  background: var(--bg-base);
  border-right: 1px solid var(--border-subtle);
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
  left: 0;
  top: 50%;
  width: 2px;
  height: 20px;
  transform: translateY(-50%);
  border-radius: 0 2px 2px 0;
  background: var(--accent);
}

.badge {
  position: absolute;
  top: 2px;
  right: 6px;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: 8px;
  background: var(--accent);
  color: #fff;
  font-size: 10px;
  line-height: 16px;
  text-align: center;
}

@media (max-width: 1099px) {
  .rail {
    width: var(--rail-narrow-width);
    flex-basis: var(--rail-narrow-width);
  }
}
</style>
