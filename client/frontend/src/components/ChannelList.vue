<script setup lang="ts">
/**
 * 左侧会话列表（280px）：当前信道的群聊 + 成员单聊入口（不再承载信道创建/导入）。
 * 顶部信道切换器直接切换当前信道；信道管理/导入在连接页完成。
 */
import { ChevronDown, Hash, VolumeX } from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';

import type { Channel, Member } from '@/bridge/types';
import { t } from '@/i18n';
import { formatListTime, formatUnread } from '@/utils/format';

import TerminalBadge from './TerminalBadge.vue';

const props = defineProps<{
  channels: Channel[];
  activeChannelId: string | null;
  members: Member[];
  activePeerId: string | null;
}>();

const emit = defineEmits<{
  selectChannel: [channelId: string];
  selectGroup: [];
  selectPeer: [memberId: string];
  openConnect: [];
}>();

const query = ref('');
const menuOpen = ref(false);
const rootEl = ref<HTMLElement | null>(null);

const activeChannel = computed<Channel | null>(
  () => props.channels.find((channel) => channel.id === props.activeChannelId) ?? null,
);

const switchableChannels = computed<Channel[]>(() =>
  props.channels.filter((channel) => !channel.archived),
);

const keyword = computed(() => query.value.trim().toLowerCase());
const otherChannelUnreadTotal = computed<number>(() =>
  switchableChannels.value
    .filter((channel) => channel.id !== props.activeChannelId)
    .reduce((sum, channel) => sum + channelUnreadTotal(channel), 0),
);

const groupVisible = computed(() => {
  const channel = activeChannel.value;
  if (!channel) return false;
  if (keyword.value === '') return true;
  return channel.name.toLowerCase().includes(keyword.value);
});

const otherMembers = computed<Member[]>(() => {
  const list = props.members.filter((member) => !member.isSelf);
  if (keyword.value === '') return list;
  return list.filter((member) => member.displayName.toLowerCase().includes(keyword.value));
});

function previewOf(channel: Channel): string {
  const last = channel.lastMessage;
  if (!last) return t('暂无消息');
  if (last.text) return last.text;
  return last.kind === 2 || last.kind === 3 ? t('[文件]') : t('[消息]');
}

/** 信道总未读 = 群聊未读 + 所有单聊未读合计（与 RailNav 总未读口径一致）。 */
function channelUnreadTotal(channel: Channel): number {
  return Math.max(0, channel.unread) + Math.max(0, channel.dmUnread ?? 0);
}

function statusLabel(member: Member): string {
  switch (member.status) {
    case 'online':
      return t('在线');
    case 'away':
      return t('离开');
    default:
      return t('离线');
  }
}

function pickChannel(channelId: string): void {
  menuOpen.value = false;
  if (channelId === props.activeChannelId) return;
  emit('selectChannel', channelId);
}

function onDocPointer(event: MouseEvent): void {
  if (!menuOpen.value) return;
  const target = event.target as Node | null;
  if (rootEl.value !== null && target !== null && rootEl.value.contains(target)) return;
  menuOpen.value = false;
}

function onDocKey(event: KeyboardEvent): void {
  if (event.key === 'Escape') menuOpen.value = false;
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocPointer);
  document.addEventListener('keydown', onDocKey);
});

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointer);
  document.removeEventListener('keydown', onDocKey);
});
</script>

<template>
  <aside ref="rootEl" class="channel-list" :aria-label="t('会话列表')">
    <div class="switcher">
      <button
        type="button"
        class="switch-btn"
        :disabled="switchableChannels.length === 0"
        :aria-expanded="menuOpen"
        aria-haspopup="listbox"
        :aria-label="t('切换信道')"
        @click="menuOpen = !menuOpen"
      >
        <Hash class="hash" :class="{ on: activeChannel !== null }" aria-hidden="true" />
        <span class="switch-name">{{ activeChannel?.name ?? t('选择信道') }}</span>
        <span v-if="otherChannelUnreadTotal > 0" class="switch-badge">
          {{ formatUnread(otherChannelUnreadTotal) }}
        </span>
        <ChevronDown class="chev" aria-hidden="true" />
      </button>

      <div v-if="menuOpen" class="menu" role="listbox" :aria-label="t('切换信道')">
        <button
          v-for="channel in switchableChannels"
          :key="channel.id"
          type="button"
          class="menu-item"
          :class="{ active: channel.id === activeChannelId }"
          role="option"
          :aria-selected="channel.id === activeChannelId"
          @click="pickChannel(channel.id)"
        >
          <span class="menu-name">{{ channel.name }}</span>
          <span class="menu-meta">
            <span
              v-if="channel.id !== activeChannelId && channelUnreadTotal(channel) > 0"
              class="unread"
              :aria-label="t('{count} 条未读', { count: channelUnreadTotal(channel) })"
            >
              {{ formatUnread(channelUnreadTotal(channel)) }}
            </span>
            <span class="menu-id mono">{{ channel.id.slice(-4) }}</span>
          </span>
        </button>
      </div>
    </div>

    <template v-if="activeChannel !== null">
      <div class="search">
        <input
          v-model="query"
          type="search"
          class="search-input"
          :placeholder="t('搜索会话…')"
          :aria-label="t('搜索会话')"
          spellcheck="false"
        />
      </div>

      <ul class="list">
        <li v-if="groupVisible">
          <button
            type="button"
            class="row"
            :class="{ active: activePeerId === null }"
            :aria-current="activePeerId === null ? 'true' : undefined"
            @click="emit('selectGroup')"
          >
            <span class="left">
              <Hash class="hash" :class="{ on: activePeerId === null }" aria-hidden="true" />
            </span>

            <span class="main">
              <span class="line-1">
                <span class="name">{{ t('信道群聊') }}</span>
                <span class="time">
                  {{ formatListTime(activeChannel.lastMessage?.ts ?? activeChannel.lastActiveAt) }}
                </span>
              </span>
              <span class="line-2">
                <span class="preview">{{ previewOf(activeChannel) }}</span>
                <span class="flags">
                  <VolumeX v-if="activeChannel.muted" class="mute" :aria-label="t('已静音')" />
                  <span
                    v-if="activeChannel.unread > 0"
                    class="unread"
                    :aria-label="t('{count} 条未读', { count: activeChannel.unread })"
                  >
                    {{ formatUnread(activeChannel.unread) }}
                  </span>
                </span>
              </span>
            </span>
          </button>
        </li>

        <li class="section-title">{{ t('成员') }}</li>

        <li v-for="member in otherMembers" :key="member.id">
          <button
            type="button"
            class="row member-row"
            :class="{ active: activePeerId === member.id }"
            :aria-current="activePeerId === member.id ? 'true' : undefined"
            @click="emit('selectPeer', member.id)"
          >
            <span class="left">
              <span class="avatar" aria-hidden="true">{{ member.displayName.slice(0, 1) }}</span>
              <span
                class="dot"
                :class="member.status"
                role="img"
                :aria-label="statusLabel(member)"
              />
            </span>

            <span class="main">
              <span class="line-1">
                <span class="name">{{ member.displayName }}</span>
                <TerminalBadge :type="member.terminalType" compact />
                <span
                  v-if="(member.unread ?? 0) > 0"
                  class="unread"
                  :aria-label="t('{count} 条单聊未读', { count: member.unread ?? 0 })"
                >
                  {{ formatUnread(member.unread ?? 0) }}
                </span>
              </span>
              <span class="line-2">
                <span class="preview">{{ statusLabel(member) }}</span>
              </span>
            </span>
          </button>
        </li>

        <li v-if="otherMembers.length === 0">
          <p class="empty-line">{{ t('暂无其他成员') }}</p>
        </li>
      </ul>
    </template>

    <div v-else class="empty">
      <p class="empty-text">{{ t('还没有信道') }}</p>
      <button type="button" class="empty-btn" @click="emit('openConnect')">
        {{ t('去连接页') }}
      </button>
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
  background: transparent;
  border: 0;
}

.switcher {
  position: relative;
  padding: 14px 14px 8px;
}

.switch-btn {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  height: var(--input-height);
  padding: 0 10px 0 12px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  font-weight: 600;
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
  transition: border-color var(--dur-fast) var(--ease-out), box-shadow var(--dur-fast) var(--ease-out);
}

.switch-btn:hover:not(:disabled) {
  border-color: var(--border-strong);
}

.switch-badge {
  flex: 0 0 auto;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--danger);
  color: var(--on-danger, #fff);
  font-size: 10px;
  font-weight: 700;
  line-height: 18px;
  text-align: center;
}

.switch-btn:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}

.switch-btn:disabled {
  opacity: 0.55;
  cursor: default;
}

.switch-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: left;
}

.chev {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.menu {
  position: absolute;
  left: 14px;
  right: 14px;
  top: calc(100% - 4px);
  padding: var(--space-1);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
  z-index: var(--z-panel);
  max-height: 280px;
  overflow-y: auto;
}

.menu-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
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

.menu-item.active {
  background: var(--accent-soft);
}

.menu-name {
  min-width: 0;
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.menu-meta {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
}

.menu-id {
  flex: 0 0 auto;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.search {
  padding: 0 14px 8px;
}

.search-input {
  width: 100%;
  height: var(--input-height);
  padding: 0 14px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
  transition: border-color var(--dur-fast) var(--ease-out), box-shadow var(--dur-fast) var(--ease-out);
}

.search-input:focus {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft), 0 1px 0 var(--surface-highlight) inset;
}

.search-input::placeholder {
  color: var(--text-muted);
}

.list {
  flex: 1;
  overflow-y: auto;
  padding: 0 var(--space-2) var(--space-2);
  min-height: 0;
}

.section-title {
  padding: 12px 10px 4px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  letter-spacing: 0.3px;
}

.row {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-height: var(--row-height);
  padding: 9px 10px 9px 8px;
  border-radius: var(--radius-card);
  border: 1px solid transparent;
  text-align: left;
  transition: background var(--dur-list) var(--ease-out), border-color var(--dur-list) var(--ease-out);
}

.row:hover {
  background: var(--hover);
  border-color: var(--surface-border);
}

.row.active {
  background: linear-gradient(135deg, var(--accent-soft), transparent 70%);
  border-color: var(--surface-border);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.row.active::before {
  content: '';
  position: absolute;
  left: 0;
  top: 16px;
  bottom: 16px;
  width: 3px;
  border-radius: 999px;
  background: linear-gradient(180deg, var(--accent), var(--accent-2));
}

.left {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  flex: 0 0 26px;
  color: var(--text-muted);
}

.hash {
  width: 15px;
  height: 15px;
  stroke-width: 1.75;
}

.hash.on {
  color: var(--accent);
}

.avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  font-weight: 600;
}

.dot {
  position: absolute;
  right: 0;
  bottom: 0;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  border: 1.5px solid var(--surface-1);
  background: var(--text-muted);
}

.dot.online {
  background: var(--success);
}

.dot.away {
  background: var(--warning);
}

.dot.offline {
  background: var(--text-muted);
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
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: linear-gradient(135deg, var(--badge-unread-bg), var(--badge-unread-bg-strong));
  color: var(--badge-unread-fg);
  font-size: var(--fs-numeric);
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  line-height: 18px;
  text-align: center;
  box-shadow: 0 2px 8px var(--badge-unread-shadow);
}

.empty-line {
  padding: 12px 12px;
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  padding: var(--space-6) var(--space-4);
}

.empty-text {
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.empty-btn {
  height: 32px;
  padding: 0 14px;
  border-radius: var(--radius-control);
  background: var(--accent);
  color: var(--on-accent);
  font-size: var(--fs-compact);
  font-weight: 600;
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
