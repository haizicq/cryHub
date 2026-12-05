<script setup lang="ts">
/** 会话列表 280px（docs/06 §2、§5 ChannelList）。 */
import { ChevronDown, Hash, Plus, VolumeX } from 'lucide-vue-next';
import { computed, ref } from 'vue';

import type { Channel } from '@/bridge/types';
import { formatListTime, formatUnread } from '@/utils/format';

import EmptyState from './EmptyState.vue';
import IconButton from './IconButton.vue';

const props = defineProps<{
  channels: Channel[];
  activeId: string | null;
}>();

const emit = defineEmits<{
  select: [channelId: string];
  create: [];
  importInvite: [];
}>();

const query = ref('');
const menuOpen = ref(false);

const filtered = computed<Channel[]>(() => {
  const keyword = query.value.trim().toLowerCase();
  const list = props.channels.filter((channel) => !channel.archived);
  if (keyword === '') return list;
  return list.filter((channel) => channel.name.toLowerCase().includes(keyword));
});

function previewOf(channel: Channel): string {
  const last = channel.lastMessage;
  if (!last) return '暂无消息';
  if (last.text) return last.text;
  return last.kind === 2 || last.kind === 3 ? '[文件]' : '[消息]';
}

function pick(channelId: string): void {
  emit('select', channelId);
}

function choose(action: 'create' | 'importInvite'): void {
  menuOpen.value = false;
  if (action === 'create') emit('create');
  else emit('importInvite');
}
</script>

<template>
  <aside class="channel-list" aria-label="会话列表">
    <div class="search">
      <input
        v-model="query"
        type="search"
        class="search-input"
        placeholder="搜索…"
        aria-label="搜索信道"
        spellcheck="false"
      />
    </div>

    <ul v-if="filtered.length > 0" class="list">
      <li v-for="channel in filtered" :key="channel.id">
        <button
          type="button"
          class="row"
          :class="{ active: channel.id === activeId }"
          :aria-current="channel.id === activeId ? 'true' : undefined"
          @click="pick(channel.id)"
        >
          <span class="left">
            <Hash class="hash" :class="{ on: channel.id === activeId }" aria-hidden="true" />
          </span>

          <span class="main">
            <span class="line-1">
              <span class="name">{{ channel.name }}</span>
              <span class="time">{{ formatListTime(channel.lastMessage?.ts ?? channel.lastActiveAt) }}</span>
            </span>
            <span class="line-2">
              <span class="preview">{{ previewOf(channel) }}</span>
              <span class="flags">
                <VolumeX v-if="channel.muted" class="mute" aria-label="已静音" />
                <span v-if="channel.unread > 0" class="unread" :aria-label="`${channel.unread} 条未读`">
                  {{ formatUnread(channel.unread) }}
                </span>
              </span>
            </span>
          </span>
        </button>
      </li>
    </ul>

    <EmptyState v-else text="还没有信道" />

    <div class="footer">
      <IconButton label="新建信道" tip="新建信道" @click="emit('create')">
        <Plus />
      </IconButton>
      <IconButton
        label="更多新建选项"
        tip="导入邀请"
        :pressed="menuOpen"
        @click="menuOpen = !menuOpen"
      >
        <ChevronDown />
      </IconButton>

      <div v-if="menuOpen" class="menu">
        <button type="button" class="menu-item" @click="choose('create')">新建信道</button>
        <button type="button" class="menu-item" @click="choose('importInvite')">导入邀请</button>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.channel-list {
  position: relative;
  display: flex;
  flex-direction: column;
  width: var(--channel-list-width);
  flex: 0 0 var(--channel-list-width);
  background: var(--bg-panel);
  border-right: 1px solid var(--border-subtle);
}

.search {
  padding: var(--space-3) var(--space-3) var(--space-2);
}

.search-input {
  width: 100%;
  height: var(--input-height);
  padding: 0 var(--space-3);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.search-input::placeholder {
  color: var(--text-muted);
}

.list {
  flex: 1;
  overflow-y: auto;
  padding: 0 var(--space-2) var(--space-2);
}

.row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: var(--row-height);
  padding: var(--space-2) var(--space-2) var(--space-2) var(--space-1);
  border-radius: var(--radius-card);
  text-align: left;
  transition: background var(--dur-list) var(--ease-out);
}

.row:hover {
  background: var(--hover);
}

.row.active {
  background: var(--accent-soft);
}

.left {
  display: flex;
  align-items: flex-start;
  padding-top: 6px;
  width: 18px;
  color: var(--text-muted);
}

.hash {
  width: 14px;
  height: 14px;
  stroke-width: 1.75;
}

.hash.on {
  color: var(--accent);
}

.main {
  min-width: 0;
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.line-1,
.line-2 {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-2);
  min-width: 0;
}

.name {
  font-size: var(--fs-body);
  font-weight: 600;
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.time {
  flex: 0 0 auto;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.preview {
  color: var(--text-secondary);
  font-size: var(--fs-compact);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.flags {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
}

.mute {
  width: 13px;
  height: 13px;
  stroke-width: 1.75;
  color: var(--text-muted);
}

.unread {
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--accent);
  color: #fff;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  line-height: 18px;
  text-align: center;
}

.footer {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-1);
  padding: var(--space-2) var(--space-3);
  border-top: 1px solid var(--border-subtle);
}

.menu {
  position: absolute;
  right: var(--space-3);
  bottom: calc(100% + 4px);
  min-width: 132px;
  padding: var(--space-1);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
  z-index: var(--z-panel);
}

.menu-item {
  display: block;
  width: 100%;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-control);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  text-align: left;
}

.menu-item:hover {
  background: var(--hover);
}

@media (max-width: 1099px) {
  .channel-list {
    width: var(--channel-list-width);
    flex-basis: var(--channel-list-width);
    position: absolute;
    left: var(--rail-narrow-width);
    top: var(--titlebar-height);
    bottom: 0;
    z-index: var(--z-panel);
    box-shadow: var(--shadow-panel);
  }
}
</style>
