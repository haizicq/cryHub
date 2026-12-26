<script setup lang="ts">
/**
 * emoji 选择弹层：数据来自静态 `utils/emoji.ts`（无网络、无图片、无外部依赖）。
 * 行为：Esc/点击外部关闭；不抢 textarea 焦点（容器 mousedown.prevent）。
 * 使用 Teleport 挂到 body + fixed 定位，避免被输入工具栏的横向滚动容器裁剪。
 */
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';

import { t } from '@/i18n';
import { EMOJI_GROUPS, recordEmojiUsage, topEmoji } from '@/utils/emoji';

const props = withDefaults(
  defineProps<{
    open: boolean;
    anchor?: HTMLElement | null;
  }>(),
  { anchor: null },
);

const emit = defineEmits<{
  select: [emoji: string];
  close: [];
}>();

const root = ref<HTMLElement | null>(null);
const pos = ref({ left: 0, bottom: 0 });
const topUsed = ref<string[]>([]);

function updatePosition(): void {
  const anchor = props.anchor;
  if (!anchor) return;
  const rect = anchor.getBoundingClientRect();
  const width = Math.min(360, Math.max(240, window.innerWidth - 16));
  const left = Math.max(8, Math.min(rect.left, window.innerWidth - width - 8));
  const bottom = Math.max(8, window.innerHeight - rect.top + 8);
  pos.value = { left, bottom };
}

function onResize(): void {
  if (props.open) updatePosition();
}

function onKeydown(event: KeyboardEvent): void {
  if (!props.open) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    emit('close');
  }
}

function onPointerDown(event: PointerEvent | MouseEvent): void {
  if (!props.open) return;
  const target = event.target as HTMLElement | null;
  if (root.value && target && root.value.contains(target)) return;
  // 点击 emoji 触发按钮由 ComposerToolbar 自己处理切换，不在这里抢先关闭。
  if (target?.closest('.emoji-anchor')) return;
  emit('close');
}

function choose(emoji: string): void {
  recordEmojiUsage(emoji);
  emit('select', emoji);
  emit('close');
}

onMounted(() => {
  document.addEventListener('keydown', onKeydown);
  document.addEventListener('pointerdown', onPointerDown, true);
  window.addEventListener('resize', onResize);
});

onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown);
  document.removeEventListener('pointerdown', onPointerDown, true);
  window.removeEventListener('resize', onResize);
});

watch(
  () => props.open,
  (open) => {
    if (!open) return;
    topUsed.value = topEmoji(10);
    updatePosition();
    void nextTick(updatePosition);
  },
  { immediate: true },
);
</script>

<template>
  <Teleport to="body">
    <div
      v-if="open"
      ref="root"
      class="emoji-picker"
      role="dialog"
      :aria-label="t('选择表情')"
      :style="{ left: `${pos.left}px`, bottom: `${pos.bottom}px` }"
      @mousedown.prevent
    >
      <div class="emoji-scroll">
        <section v-if="topUsed.length > 0" class="emoji-group">
          <h3 class="emoji-group-label">{{ t('常用') }}</h3>
          <div class="emoji-grid">
            <button
              v-for="emoji in topUsed"
              :key="`top-${emoji}`"
              type="button"
              class="emoji-btn"
              :aria-label="`${t('表情')} ${emoji}`"
              :title="emoji"
              @mousedown.prevent
              @click="choose(emoji)"
            >
              {{ emoji }}
            </button>
          </div>
        </section>
        <section v-for="group in EMOJI_GROUPS" :key="group.key" class="emoji-group">
          <h3 class="emoji-group-label">{{ t(group.label) }}</h3>
          <div class="emoji-grid">
            <button
              v-for="emoji in group.emojis"
              :key="emoji"
              type="button"
              class="emoji-btn"
              :aria-label="`${t('表情')} ${emoji}`"
              :title="emoji"
              @mousedown.prevent
              @click="choose(emoji)"
            >
              {{ emoji }}
            </button>
          </div>
        </section>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.emoji-picker {
  position: fixed;
  width: 360px;
  max-width: calc(100vw - 16px);
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
  z-index: 200;
  overflow: hidden;
}
.emoji-scroll {
  height: 172px;
  overflow-y: auto;
  padding: 8px 10px 10px;
  scrollbar-width: thin;
}
.emoji-group + .emoji-group {
  margin-top: 8px;
}
.emoji-group-label {
  margin: 0 0 4px;
  font-size: var(--fs-badge);
  color: var(--text-muted);
  font-weight: 600;
}
.emoji-grid {
  display: grid;
  grid-template-columns: repeat(10, minmax(0, 1fr));
  gap: 2px;
}
.emoji-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  aspect-ratio: 1;
  min-height: 30px;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  font-size: 20px;
  line-height: 1;
  cursor: pointer;
}
.emoji-btn:hover,
.emoji-btn:focus-visible {
  background: rgba(255, 255, 255, 0.08);
  outline: none;
}
.emoji-btn:focus-visible {
  box-shadow: 0 0 0 2px var(--accent);
}
</style>
