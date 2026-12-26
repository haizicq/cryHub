<script setup lang="ts">
/**
 * 文件面板：当前信道全部传输（进行中 / 待接收 / 已完成 / 已取消）。
 * 动作：接收/拒绝、取消、预览、转发、另存为（docs/06 §5 FileCard、§7.2）。
 */
import { ArrowDownToLine, ArrowUpFromLine, FileDown, FolderDown } from 'lucide-vue-next';
import { computed, ref } from 'vue';

import type { Channel, Transfer } from '@/bridge/types';
import { t } from '@/i18n';

import EmptyState from './EmptyState.vue';
import FileCard from './FileCard.vue';

const props = withDefaults(
  defineProps<{
    channel: Channel | null;
    transfers: Transfer[];
    /** 单聊（由当前会话过滤后的传输）不显示转发入口。 */
    allowForward?: boolean;
  }>(),
  { allowForward: true },
);

const emit = defineEmits<{
  accept: [transferId: string];
  reject: [transferId: string];
  cancel: [transferId: string];
  save: [transferId: string];
  forward: [transferId: string];
  preview: [transferId: string];
  /** 2.3：非内联预览类型调用本地软件打开。 */
  openLocal: [transferId: string];
}>();

type Filter = 'all' | 'in' | 'out';

const filter = ref<Filter>('all');

const activeStates = new Set(['queued', 'offering', 'transferring', 'paused', 'verifying']);

const visible = computed<Transfer[]>(() => {
  const list = props.transfers.filter(
    (transfer) => filter.value === 'all' || transfer.direction === filter.value,
  );
  const rank = (transfer: Transfer): number => {
    if (activeStates.has(transfer.state)) return 0;
    if (transfer.state === 'done') return 1;
    return 2;
  };
  return [...list].sort((a, b) => rank(a) - rank(b));
});

const activeCount = computed(
  () => props.transfers.filter((transfer) => activeStates.has(transfer.state)).length,
);

function progressOf(transfer: Transfer): number | null {
  if (!activeStates.has(transfer.state)) return null;
  if (transfer.bytesTotal <= 0) return 0;
  return transfer.bytesDone / transfer.bytesTotal;
}
</script>

<template>
  <section class="files" :aria-label="t('文件传输')">
    <header class="head">
      <span class="title">
        <FolderDown class="glyph" aria-hidden="true" />
        {{ t('文件') }}
        <span v-if="activeCount > 0" class="active-count" :aria-label="t('{count} 个传输进行中', { count: activeCount })">
          {{ activeCount }}
        </span>
      </span>

      <div class="filters" role="group" :aria-label="t('文件筛选')">
        <button
          type="button"
          class="filter"
          :class="{ on: filter === 'all' }"
          :aria-pressed="filter === 'all'"
          @click="filter = 'all'"
        >
          {{ t('全部') }}
        </button>
        <button
          type="button"
          class="filter"
          :class="{ on: filter === 'in' }"
          :aria-pressed="filter === 'in'"
          @click="filter = 'in'"
        >
          <ArrowDownToLine class="filter-glyph" aria-hidden="true" />
          {{ t('接收') }}
        </button>
        <button
          type="button"
          class="filter"
          :class="{ on: filter === 'out' }"
          :aria-pressed="filter === 'out'"
          @click="filter = 'out'"
        >
          <ArrowUpFromLine class="filter-glyph" aria-hidden="true" />
          {{ t('发送') }}
        </button>
      </div>
    </header>

    <div class="body">
      <EmptyState v-if="visible.length === 0" :text="t('暂无文件')" :icon="FileDown" />

      <ul v-else class="list">
        <li v-for="transfer in visible" :key="transfer.id" class="row">
          <span
            class="dir"
            :class="transfer.direction"
            :aria-label="transfer.direction === 'in' ? t('接收') : t('发送')"
          >
            <ArrowDownToLine v-if="transfer.direction === 'in'" class="dir-glyph" aria-hidden="true" />
            <ArrowUpFromLine v-else class="dir-glyph" aria-hidden="true" />
          </span>

          <FileCard
            class="card"
            :file="transfer.file"
            :state="transfer.state"
            :direction="transfer.direction"
            :progress="progressOf(transfer)"
            :done="transfer.state === 'done'"
            :allow-forward="props.allowForward"
            @accept="emit('accept', transfer.id)"
            @reject="emit('reject', transfer.id)"
            @cancel="emit('cancel', transfer.id)"
            @download="emit('save', transfer.id)"
            @forward="emit('forward', transfer.id)"
            @preview="emit('preview', transfer.id)"
            @open-local="emit('openLocal', transfer.id)"
          />
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.files {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
  height: 64px;
  padding: 0 20px;
  border-bottom: 1px solid var(--surface-border);
  background: var(--titlebar-bg);
  backdrop-filter: blur(18px) saturate(120%);
}

.title {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--fs-compact);
  font-weight: 600;
  color: var(--text-secondary);
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.active-count {
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fs-numeric);
  line-height: 18px;
  text-align: center;
}

.filters {
  display: inline-flex;
  gap: 3px;
  padding: 3px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
}

.filter {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 var(--space-2);
  border-radius: 6px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.filter:hover {
  color: var(--text-primary);
}

.filter.on {
  background: var(--accent-soft-strong);
  color: var(--accent);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.filter-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
}

.body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3) var(--space-4);
}

.list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.dir {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  color: var(--text-muted);
  flex: 0 0 auto;
}

.dir.in {
  color: var(--accent);
}

.dir-glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.card {
  flex: 1;
  min-width: 0;
}
</style>
