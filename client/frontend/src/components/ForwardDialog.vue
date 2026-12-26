<script setup lang="ts">
/**
 * 转发弹层：选择目标信道（docs/06 §6 Forward）。
 * 只负责选择；发送由状态层的 forwardMessage/forwardTransfer 完成。
 */
import { Hash, LoaderCircle, Search } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import type { Channel } from '@/bridge/types';
import { t } from '@/i18n';
import { useDialogFocus } from '@/utils/dialog';

const props = withDefaults(
  defineProps<{
    open: boolean;
    channels: Channel[];
    source: string;
    busy?: boolean;
  }>(),
  { busy: false },
);

const emit = defineEmits<{
  close: [];
  pick: [channelId: string];
}>();

const query = ref('');
const field = ref<HTMLInputElement | null>(null);
const dialog = ref<HTMLElement | null>(null);
const { onTab } = useDialogFocus(() => props.open, dialog, field);

const filtered = computed<Channel[]>(() => {
  const keyword = query.value.trim().toLowerCase();
  if (keyword === '') return props.channels;
  return props.channels.filter((channel) => channel.name.toLowerCase().includes(keyword));
});

watch(
  () => props.open,
  async (open) => {
    if (!open) return;
    query.value = '';
    await nextTick();
    field.value?.focus();
  },
);
</script>

<template>
  <div v-if="open" class="overlay" @click.self="emit('close')">
    <div
      ref="dialog"
      class="dialog"
      role="dialog"
      aria-modal="true"
      :aria-label="t('转发')"
      @keydown.esc.prevent="emit('close')"
      @keydown.tab="onTab"
    >
      <header class="head">
        <span class="title">{{ t('转发到') }}</span>
        <span class="source">{{ source }}</span>
      </header>

      <div class="field">
        <Search class="glyph" aria-hidden="true" />
        <input
          ref="field"
          v-model="query"
          class="input"
          type="text"
          :placeholder="t('搜索…')"
          :aria-label="t('搜索目标信道')"
          autocomplete="off"
          spellcheck="false"
        />
      </div>

      <ul v-if="filtered.length > 0" class="list" role="listbox" :aria-label="t('目标信道')">
        <li v-for="channel in filtered" :key="channel.id">
          <button
            type="button"
            class="item"
            role="option"
            :aria-selected="false"
            :disabled="busy"
            @click="emit('pick', channel.id)"
          >
            <Hash class="glyph" aria-hidden="true" />
            <span class="name">{{ channel.name }}</span>
            <span class="hint">{{ t('{online}/{total} 人', { online: channel.onlineCount, total: channel.memberCount }) }}</span>
            <LoaderCircle v-if="busy" class="glyph spin" aria-hidden="true" />
          </button>
        </li>
      </ul>
      <p v-else class="none">{{ t('无匹配') }}</p>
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
  padding-top: 14vh;
  background: var(--overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
  z-index: var(--z-overlay);
}

.dialog {
  width: min(420px, 90vw);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  overflow: hidden;
  animation: fade-up var(--dur-fast) var(--ease-out);
}

.head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-3) var(--space-2);
}

.title {
  font-size: var(--fs-title);
  font-weight: 600;
}

.source {
  max-width: 55%;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.field {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0 var(--space-3) var(--space-2);
  padding: 0 var(--space-2);
  height: 36px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.input {
  flex: 1;
  min-width: 0;
  font-size: var(--fs-compact);
}

.input::placeholder {
  color: var(--text-muted);
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
  color: var(--text-muted);
  flex: 0 0 auto;
}

.list {
  max-height: 300px;
  overflow-y: auto;
  padding: var(--space-1) var(--space-2) var(--space-2);
}

.item {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  height: 38px;
  padding: 0 var(--space-2);
  border-radius: var(--radius-control);
  text-align: left;
}

.item:hover:not(:disabled) {
  background: var(--hover);
}

.name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--fs-compact);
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
</style>
