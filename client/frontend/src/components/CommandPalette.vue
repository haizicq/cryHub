<script setup lang="ts">
/** 命令面板（Ctrl+K）：模糊搜索信道 / 成员 / 动作（docs/06 §5 CommandPalette）。 */
import { Hash, Lock, RefreshCw, Search, Settings, Wifi } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';
import type { Component } from 'vue';

import type { Channel, Member } from '@/bridge/types';
import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';
import { shortFingerprint } from '@/utils/format';

const props = defineProps<{
  open: boolean;
  channels: Channel[];
  members: Member[];
  relayAddr: string;
}>();

const emit = defineEmits<{
  close: [];
  selectChannel: [channelId: string];
  lock: [];
  reconnect: [];
  settings: [];
}>();

interface PaletteItem {
  key: string;
  label: string;
  hint: string;
  icon: Component;
  run: () => void;
}

const query = ref('');
const cursor = ref(0);
const field = ref<HTMLInputElement | null>(null);
const dialog = ref<HTMLElement | null>(null);
const { onTab } = useDialogFocus(() => props.open, dialog, field);

const items = computed<PaletteItem[]>(() => {
  const list: PaletteItem[] = props.channels.map((channel) => ({
    key: `channel:${channel.id}`,
    label: channel.name,
    hint: t('{online}/{total} 人 · #{key}', { online: channel.onlineCount, total: channel.memberCount, key: channel.keyId }),
    icon: Hash,
    run: () => emit('selectChannel', channel.id),
  }));

  list.push(
    {
      key: 'action:reconnect',
      label: t('重新连接中继'),
      hint: props.relayAddr,
      icon: RefreshCw,
      run: () => emit('reconnect'),
    },
    {
      key: 'action:lock',
      label: t('立即锁定'),
      hint: 'Ctrl+L',
      icon: Lock,
      run: () => emit('lock'),
    },
    {
      key: 'action:settings',
      label: t('打开设置'),
      hint: 'Ctrl+,',
      icon: Settings,
      run: () => emit('settings'),
    },
  );

  const keyword = query.value.trim().toLowerCase();
  if (keyword === '') return list.slice(0, 12);

  return list
    .filter((item) => item.label.toLowerCase().includes(keyword) || item.hint.toLowerCase().includes(keyword))
    .slice(0, 12);
});

const memberHits = computed<Member[]>(() => {
  const keyword = query.value.trim().toLowerCase();
  if (keyword === '') return [];
  return props.members
    .filter(
      (member) =>
        member.displayName.toLowerCase().includes(keyword) ||
        shortFingerprint(member.fingerprint).includes(keyword),
    )
    .slice(0, 6);
});

watch(
  () => props.open,
  async (open) => {
    if (!open) return;
    query.value = '';
    cursor.value = 0;
    await nextTick();
    field.value?.focus();
  },
);

watch(query, () => {
  cursor.value = 0;
});

function move(delta: number): void {
  const total = items.value.length;
  if (total === 0) return;
  cursor.value = (cursor.value + delta + total) % total;
}

function runCurrent(): void {
  const item = items.value[cursor.value];
  if (!item) return;
  item.run();
  emit('close');
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Escape') {
    event.preventDefault();
    emit('close');
    return;
  }
  if (event.key === 'ArrowDown') {
    event.preventDefault();
    move(1);
    return;
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault();
    move(-1);
    return;
  }
  if (event.key === 'Enter') {
    event.preventDefault();
    runCurrent();
  }
}
</script>

<template>
  <div v-if="open" class="overlay" @click.self="emit('close')">
    <div
      ref="dialog"
      class="palette"
      role="dialog"
      aria-modal="true"
      :aria-label="t('命令面板')"
      @keydown="onKeydown"
      @keydown.tab="onTab"
    >
      <div class="field">
        <Search class="glyph" aria-hidden="true" />
        <input
          ref="field"
          v-model="query"
          class="input"
          type="text"
          :placeholder="t('搜索信道、成员或动作…')"
          :aria-label="t('命令面板搜索')"
          autocomplete="off"
          spellcheck="false"
          @keydown.esc.prevent="emit('close')"
        />
        <kbd class="kbd">Esc</kbd>
      </div>

      <ul v-if="items.length > 0" class="results" role="listbox" :aria-label="t('可执行项')">
        <li v-for="(item, index) in items" :key="item.key">
          <button
            type="button"
            class="item"
            :class="{ active: index === cursor }"
            role="option"
            :aria-selected="index === cursor"
            @mouseenter="cursor = index"
            @click="
              () => {
                item.run();
                emit('close');
              }
            "
          >
            <component :is="item.icon" class="glyph" aria-hidden="true" />
            <span class="label">{{ item.label }}</span>
            <span class="hint">{{ item.hint }}</span>
          </button>
        </li>
      </ul>

      <div v-else class="none">{{ t('无匹配') }}</div>

      <div v-if="memberHits.length > 0" class="members">
        <div class="members-title">{{ t('成员') }}</div>
        <div v-for="member in memberHits" :key="member.id" class="item member-row">
          <span class="dot" :class="member.status" aria-hidden="true" />
          <span class="label">{{ member.displayName }}</span>
          <span class="hint mono">{{ shortFingerprint(member.fingerprint) }}</span>
        </div>
      </div>

      <div class="foot">
        <Wifi class="glyph" aria-hidden="true" />
        <span>{{ relayAddr }}</span>
        <span class="spacer" />
        <span>{{ t('↑↓ 选择 · Enter 执行') }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: flex-start;
  justify-content: center;
  padding-top: 12vh;
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.palette {
  width: min(600px, 90vw);
  border-radius: var(--radius-card);
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  box-shadow: var(--shadow-panel), 0 1px 0 var(--surface-highlight) inset;
  backdrop-filter: blur(24px) saturate(130%);
  overflow: hidden;
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.field {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px 16px;
  border-bottom: 1px solid var(--surface-border);
  background: var(--surface-2);
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.input {
  flex: 1;
  height: 32px;
  color: var(--text-primary);
  font-size: var(--fs-body);
}

.input::placeholder {
  color: var(--text-muted);
}

.kbd {
  padding: 2px 6px;
  border-radius: 4px;
  background: var(--hover);
  color: var(--text-muted);
  font-family: var(--font-mono);
  font-size: var(--fs-numeric);
}

.results {
  padding: var(--space-1);
  max-height: 320px;
  overflow-y: auto;
}

.item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  height: 36px;
  padding: 0 var(--space-2);
  border-radius: var(--radius-control);
  text-align: left;
}

.item.active {
  background: var(--accent-soft);
}

.member-row {
  cursor: default;
}

.label {
  flex: 1;
  font-size: var(--fs-compact);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.hint {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.none {
  padding: var(--space-4);
  color: var(--text-muted);
  font-size: var(--fs-compact);
  text-align: center;
}

.members {
  padding: var(--space-1) var(--space-1) var(--space-2);
  border-top: 1px solid var(--border-subtle);
}

.members-title {
  padding: var(--space-1) var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  flex: 0 0 auto;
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

.foot {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-top: 1px solid var(--border-subtle);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.spacer {
  flex: 1;
}
</style>
