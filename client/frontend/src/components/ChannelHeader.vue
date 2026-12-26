<script setup lang="ts">
/** 信道头部（瘦身）：名称 + 成员数 + 信道标识 + 密钥版本只读 + 连接状态/重连 + 成员面板（docs/06 §5）。
 * 2.3：个人聊天（direct）改为展示对方个人信息（头像/昵称/状态/指纹/冲突告警）与自己的昵称。
 */
import { Copy, KeyRound, LoaderCircle, Search, ShieldAlert, UserRound, Users, Wifi, WifiOff } from 'lucide-vue-next';
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';

import type { Channel, Member, RelayState } from '@/bridge/types';
import { t } from '@/i18n';
import { shortFingerprint } from '@/utils/format';

import IconButton from './IconButton.vue';
import TerminalBadge from './TerminalBadge.vue';

const props = withDefaults(
  defineProps<{
    channel: Channel | null;
    relay: RelayState;
    memberPanelOpen: boolean;
    /** 2.3：是否个人聊天（单聊）；为真时展示 peer 个人信息而非信道名称。 */
    direct?: boolean;
    /** 2.3：单聊对象（activePeer）。 */
    peer?: Member | null;
    /** 2.3：当前信道的有效个人昵称（effectiveNickname）。 */
    selfName?: string | null;
  }>(),
  { direct: false, peer: null, selfName: null },
);

const emit = defineEmits<{
  toggleMembers: [];
  reconnect: [];
  copyChannelId: [channelId: string];
  copyFingerprint: [fingerprint: string];
  openSearch: [];
}>();

const keyOpen = ref(false);
const headerEl = ref<HTMLElement | null>(null);
const keyShort = computed(() => props.channel?.keyId.slice(-4) ?? '');
/** 2.1：信道短标识（完整 16 位在成员面板/邀请弹层展示可复制）。 */
const channelShort = computed(() => {
  const id = props.channel?.id ?? '';
  if (id.length <= 8) return id;
  return `${id.slice(0, 4)}…${id.slice(-4)}`;
});

function relayText(): string {
  switch (props.relay.state) {
    case 'active':
      return t('已连接');
    case 'connecting':
      return t('连接中');
    case 'handshaking':
      return t('握手中');
    case 'backoff':
      return t('退避重连');
    default:
      return t('已断开');
  }
}

function toggleKey(): void {
  keyOpen.value = !keyOpen.value;
}

const peerName = computed<string>(() => {
  const name = props.peer?.displayName?.trim();
  return name ? name : t('单聊');
});
const peerInitial = computed<string>(() => Array.from(peerName.value)[0] ?? '?');
const peerStatus = computed<Member['status']>(() => props.peer?.status ?? 'offline');
const peerStatusText = computed<string>(() => {
  switch (peerStatus.value) {
    case 'online':
      return t('在线');
    case 'away':
      return t('离开');
    default:
      return t('离线');
  }
});
const peerConflict = computed<boolean>(
  () => props.peer !== null && (props.peer.trust === 'conflict' || props.peer.keyChanged),
);
const fingerprintShort = computed<string>(() =>
  props.peer ? shortFingerprint(props.peer.fingerprint) : '',
);
const selfLabel = computed<string>(() => (props.selfName ?? '').trim() || t('我'));

function onDocPointer(event: MouseEvent): void {
  const target = event.target as Node | null;
  if (headerEl.value !== null && target !== null && headerEl.value.contains(target)) return;
  keyOpen.value = false;
}

function onDocKey(event: KeyboardEvent): void {
  if (event.key === 'Escape') keyOpen.value = false;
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
  <header ref="headerEl" class="header">
    <div v-if="direct" class="title peer-title" :aria-label="t('个人聊天的对方信息')">
      <span class="avatar" :class="peerStatus" aria-hidden="true">{{ peerInitial }}</span>
      <div class="peer-main">
        <div class="peer-line">
          <h1 class="name" :title="peerName">{{ peerName }}</h1>
          <span class="peer-status" :class="peerStatus" :aria-label="t('对方在线状态')">
            <span class="status-dot" :class="peerStatus" aria-hidden="true" />
            {{ peerStatusText }}
          </span>
          <TerminalBadge v-if="peer" :type="peer.terminalType" />
          <button
            v-if="peer"
            type="button"
            class="fp-chip mono"
            :aria-label="t('指纹：{fp}', { fp: peer.fingerprint })"
            :title="t('复制指纹')"
            @click="emit('copyFingerprint', peer.fingerprint)"
          >
            {{ fingerprintShort }}
            <Copy class="fp-copy" aria-hidden="true" />
          </button>
          <ShieldAlert
            v-if="peerConflict"
            class="conflict-glyph"
            :aria-label="t('公钥冲突')"
            :title="t('公钥已变更，请带外核对')"
          />
        </div>
        <div class="peer-sub">
          <span class="self-chip">
            <UserRound class="self-glyph" aria-hidden="true" />
            {{ t('我：{name}', { name: selfLabel }) }}
          </span>
          <span v-if="channel" class="peer-channel mono">{{ channelShort }}</span>
        </div>
      </div>
    </div>

    <div v-else class="title">
      <h1 class="name">{{ channel?.name ?? t('未选择信道') }}</h1>
      <span v-if="channel" class="members">
        <Users class="glyph" aria-hidden="true" />
        {{ t('{online}/{total} 人', { online: channel.onlineCount, total: channel.memberCount }) }}
      </span>
      <button
        v-if="channel"
        type="button"
        class="chan-id mono"
        :aria-label="t('复制信道 ID')"
        :title="t('信道标识：{id}', { id: channel.id })"
        @click="emit('copyChannelId', channel.id)"
      >
        {{ channelShort }}
      </button>
      <button
        v-if="channel"
        type="button"
        class="key mono"
        :aria-label="t('当前密钥版本 #{key}', { key: channel.keyId })"
        :title="t('当前密钥版本 #{key}', { key: channel.keyId })"
        :aria-expanded="keyOpen"
        aria-haspopup="dialog"
        @click="toggleKey"
      >
        <KeyRound class="glyph" aria-hidden="true" />
        #{{ keyShort }}
      </button>
    </div>

    <div class="actions">
      <span class="relay" :class="relay.state">
        <LoaderCircle
          v-if="relay.state === 'connecting' || relay.state === 'handshaking'"
          class="glyph spin"
          aria-hidden="true"
        />
        <Wifi v-else-if="relay.state === 'active'" class="glyph" aria-hidden="true" />
        <WifiOff v-else class="glyph" aria-hidden="true" />
        {{ relayText() }}
      </span>

      <IconButton
        v-if="relay.state !== 'active'"
        :label="t('重新连接中继')"
        :tip="t('重新连接')"
        @click="emit('reconnect')"
      >
        <LoaderCircle />
      </IconButton>

      <IconButton
        :label="t('搜索聊天记录')"
        :tip="t('搜索聊天记录')"
        :disabled="channel === null"
        @click="emit('openSearch')"
      >
        <Search />
      </IconButton>

      <IconButton
        :label="t('成员面板')"
        :tip="t('成员')"
        :pressed="memberPanelOpen"
        :disabled="channel === null"
        @click="emit('toggleMembers')"
      >
        <Users />
      </IconButton>
    </div>

    <div v-if="!direct && keyOpen && channel" class="key-pop" role="dialog" :aria-label="t('密钥版本')">
      <span class="key-pop-main">
        <span class="key-pop-label">{{ t('当前密钥版本') }}</span>
        <span class="key-pop-id mono">#{{ channel.keyId }}</span>
      </span>
      <span class="key-pop-note">{{ t('密钥版本只读；轮换请在连接页操作') }}</span>
    </div>
  </header>
</template>

<style scoped>
.header {
  position: relative;
  z-index: 5;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  height: 64px;
  padding: 0 14px 0 20px;
  border-bottom: 1px solid var(--surface-border);
  background: var(--titlebar-bg);
  backdrop-filter: blur(18px) saturate(120%);
}

.title {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.peer-title {
  gap: 10px;
}

.avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 38px;
  height: 38px;
  flex: 0 0 auto;
  border-radius: 50%;
  background: var(--accent-soft);
  border: 1px solid color-mix(in srgb, var(--accent) 32%, transparent);
  color: var(--accent);
  font-size: 16px;
  font-weight: 650;
  line-height: 1;
}

.avatar.online {
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--success) 52%, transparent);
}

.avatar.away {
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--warning) 52%, transparent);
}

.peer-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.peer-line {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.peer-status {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.peer-status.online {
  color: var(--success);
}

.peer-status.away {
  color: var(--warning);
}

.status-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--text-muted);
}

.status-dot.online {
  background: var(--success);
}

.status-dot.away {
  background: var(--warning);
}

.fp-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 7px;
  border-radius: 999px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
  transition: color var(--dur-fast) var(--ease-out), border-color var(--dur-fast) var(--ease-out);
}

.fp-chip:hover {
  color: var(--text-primary);
  border-color: var(--border-strong);
}

.fp-copy {
  width: 11px;
  height: 11px;
  stroke-width: 1.75;
}

.conflict-glyph {
  width: 15px;
  height: 15px;
  flex: 0 0 auto;
  color: var(--danger);
  stroke-width: 1.75;
}

.peer-sub {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  line-height: 1.25;
}

.self-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 240px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.self-glyph {
  width: 12px;
  height: 12px;
  flex: 0 0 auto;
  stroke-width: 1.75;
}

.peer-channel {
  opacity: 0.8;
  white-space: nowrap;
}

.name {
  max-width: min(420px, 42vw);
  font-size: var(--fs-title);
  font-weight: 650;
  letter-spacing: -0.15px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.members,
.key {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 9px;
  border-radius: 999px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.key {
  color: var(--text-muted);
  cursor: pointer;
  transition: border-color var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out);
}

.key:hover,
.key[aria-expanded='true'] {
  color: var(--text-primary);
  border-color: var(--border-strong);
}

.chan-id {
  display: inline-flex;
  align-items: center;
  height: 24px;
  padding: 0 8px;
  border-radius: 999px;
  background: var(--accent-soft);
  border: 1px solid color-mix(in srgb, var(--accent) 30%, transparent);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  letter-spacing: 0.4px;
  white-space: nowrap;
}

.chan-id:hover {
  color: var(--text-primary);
  border-color: var(--accent);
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
  gap: 5px;
  margin-right: var(--space-1);
  padding: 4px 9px;
  border-radius: 999px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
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

.key-pop {
  position: absolute;
  left: 20px;
  top: calc(100% - 6px);
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  animation: fade-up var(--dur-fast) var(--ease-out);
  z-index: var(--z-panel);
}

.key-pop-main {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.key-pop-label {
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.key-pop-id {
  color: var(--text-primary);
}

.key-pop-note {
  color: var(--text-muted);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

@media (max-width: 1279px) {
  .members {
    display: none;
  }
}
</style>
