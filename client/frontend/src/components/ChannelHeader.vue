<script setup lang="ts">
/** 信道头部：名称 + 成员数 + keyID + 连接状态（docs/06 §5 ChannelHeader）。 */
import { Ellipsis, KeyRound, LoaderCircle, Users, Wifi, WifiOff } from 'lucide-vue-next';
import { ref } from 'vue';

import type { Channel, RelayState } from '@/bridge/types';

import IconButton from './IconButton.vue';

const props = defineProps<{
  channel: Channel | null;
  relay: RelayState;
  memberPanelOpen: boolean;
}>();

const emit = defineEmits<{
  toggleMembers: [];
  rotateKey: [channelId: string];
  leave: [channelId: string];
  reconnect: [];
}>();

const menuOpen = ref(false);

function relayText(): string {
  switch (props.relay.state) {
    case 'active':
      return '已连接';
    case 'connecting':
      return '连接中';
    case 'handshaking':
      return '握手中';
    case 'backoff':
      return '退避重连';
    default:
      return '已断开';
  }
}

function onRotate(): void {
  menuOpen.value = false;
  if (props.channel) emit('rotateKey', props.channel.id);
}

function onLeave(): void {
  menuOpen.value = false;
  if (props.channel) emit('leave', props.channel.id);
}
</script>

<template>
  <header class="header">
    <div class="title">
      <h1 class="name">{{ channel?.name ?? '未选择信道' }}</h1>
      <span v-if="channel" class="members">
        <Users class="glyph" aria-hidden="true" />
        {{ channel.onlineCount }}/{{ channel.memberCount }} 人
      </span>
      <span v-if="channel" class="key mono" :title="`当前密钥版本 #${channel.keyId}`">
        <KeyRound class="glyph" aria-hidden="true" />
        #{{ channel.keyId }}
      </span>
    </div>

    <div class="actions">
      <span class="relay" :class="relay.state">
        <LoaderCircle v-if="relay.state === 'connecting' || relay.state === 'handshaking'" class="glyph spin" aria-hidden="true" />
        <Wifi v-else-if="relay.state === 'active'" class="glyph" aria-hidden="true" />
        <WifiOff v-else class="glyph" aria-hidden="true" />
        {{ relayText() }}
      </span>

      <IconButton
        v-if="relay.state !== 'active'"
        label="重新连接中继"
        tip="重新连接"
        @click="emit('reconnect')"
      >
        <LoaderCircle />
      </IconButton>

      <IconButton
        label="成员面板"
        tip="成员"
        :pressed="memberPanelOpen"
        :disabled="channel === null"
        @click="emit('toggleMembers')"
      >
        <Users />
      </IconButton>

      <IconButton
        label="更多操作"
        tip="更多"
        :pressed="menuOpen"
        :disabled="channel === null"
        @click="menuOpen = !menuOpen"
      >
        <Ellipsis />
      </IconButton>
    </div>

    <div v-if="menuOpen" class="menu">
      <button type="button" class="menu-item" @click="onRotate">轮换密钥</button>
      <button type="button" class="menu-item danger" @click="onLeave">离开信道</button>
    </div>
  </header>
</template>

<style scoped>
.header {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  height: 56px;
  padding: 0 var(--space-3) 0 var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
  background: var(--bg-base);
}

.title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.name {
  font-size: var(--fs-title);
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.members,
.key {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.key {
  color: var(--text-muted);
}

.glyph {
  width: 14px;
  height: 14px;
  stroke-width: 1.75;
}

.actions {
  display: flex;
  align-items: center;
  gap: var(--space-1);
}

.relay {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-right: var(--space-1);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.relay.active {
  color: var(--success);
}

.relay.backoff,
.relay.disconnected {
  color: var(--danger);
}

.menu {
  position: absolute;
  right: var(--space-3);
  top: calc(100% - 6px);
  min-width: 140px;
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

.menu-item.danger {
  color: var(--danger);
}

@media (max-width: 1279px) {
  .members {
    display: none;
  }
}
</style>
