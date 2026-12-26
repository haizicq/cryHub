<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { EMOJI_GROUPS, recordEmojiUsage, topEmoji } from '@/utils/emoji';
import UiIcon from './ui/UiIcon.vue';
import { uiLabel } from './ui/labels';

const props = withDefaults(defineProps<{ open: boolean; disabled?: boolean }>(), { disabled: false });
const emit = defineEmits<{
  (e: 'select', emoji: string): void;
  (e: 'close'): void;
}>();

const groups = computed(() =>
  (EMOJI_GROUPS ?? [])
    .filter((g) => Array.isArray(g.emojis) && g.emojis.length > 0)
    .map((g) => ({ ...g, displayLabel: groupLabel(g.key, g.label) })),
);
const topUsed = ref<string[]>([]);
watch(
  () => props.open,
  (open) => {
    if (open) topUsed.value = topEmoji(10);
  },
  { immediate: true },
);

const GROUP_LABELS: Record<string, [string, string]> = {
  smileys: ['表情', 'Emoji'],
  gestures: ['手势', 'Gestures'],
  hearts: ['心形', 'Hearts'],
  objects: ['物件', 'Objects'],
  animals: ['动物', 'Animals'],
  food: ['食物', 'Food'],
};

function groupLabel(key: string, fallback: string): string {
  const pair = GROUP_LABELS[key];
  return pair ? uiLabel(pair[0], pair[1]) : fallback;
}

function pick(emoji: string): void {
  if (props.disabled) return;
  recordEmojiUsage(emoji);
  emit('select', emoji);
  emit('close');
}
</script>

<template>
  <template v-if="open">
    <view class="emoji-mask" aria-hidden="true" @tap="emit('close')" />
    <view
      class="emoji-picker"
      role="dialog"
      :aria-label="uiLabel('选择表情', 'Pick emoji')"
      @tap.stop
    >
      <view class="emoji-picker__head">
        <text class="emoji-picker__title">{{ uiLabel('选择表情', 'Pick emoji') }}</text>
        <view
          class="icon-btn icon-btn--plain emoji-picker__close"
          role="button"
          :aria-label="uiLabel('关闭', 'Close')"
          :title="uiLabel('关闭', 'Close')"
          @tap.stop="emit('close')"
        >
          <UiIcon name="close" :size="16" />
        </view>
      </view>
      <scroll-view scroll-y class="emoji-picker__scroll">
        <view v-if="topUsed.length > 0" class="emoji-group">
          <text class="emoji-group__label">{{ uiLabel('常用', 'Frequently used') }}</text>
          <view class="emoji-grid">
            <view
              v-for="emoji in topUsed"
              :key="`top-${emoji}`"
              class="emoji-item"
              role="button"
              :aria-label="`${uiLabel('表情', 'Emoji')} ${emoji}`"
              :title="emoji"
              @tap.stop="pick(emoji)"
            >
              <text class="emoji-item__char">{{ emoji }}</text>
            </view>
          </view>
        </view>
        <view v-for="group in groups" :key="group.key" class="emoji-group">
          <text class="emoji-group__label">{{ group.displayLabel }}</text>
          <view class="emoji-grid">
            <view
              v-for="emoji in group.emojis"
              :key="emoji"
              class="emoji-item"
              role="button"
              :aria-label="`${uiLabel('表情', 'Emoji')} ${emoji}`"
              :title="emoji"
              @tap.stop="pick(emoji)"
            >
              <text class="emoji-item__char">{{ emoji }}</text>
            </view>
          </view>
        </view>
      </scroll-view>
    </view>
  </template>
</template>

<style scoped>
.emoji-mask {
  position: fixed;
  inset: 0;
  z-index: 40;
  background: transparent;
}

.emoji-picker {
  position: absolute;
  left: 8px;
  right: 8px;
  bottom: calc(100% + 6px);
  z-index: 60;
  display: flex;
  flex-direction: column;
  max-height: 264px;
  border-radius: 16px;
  background: var(--surface-card-strong, var(--bg-panel));
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel, 0 12px 32px rgba(0, 0, 0, 0.28));
  overflow: hidden;
}

.emoji-picker__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 8px 4px 12px;
  flex-shrink: 0;
}

.emoji-picker__title {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.emoji-picker__close {
  width: 32px;
  height: 32px;
  min-width: 32px;
  min-height: 32px;
}

.emoji-picker__scroll {
  height: 176px;
  max-height: 220px;
  padding: 0 8px 10px;
  box-sizing: border-box;
}

.emoji-group {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 4px 2px 6px;
}

.emoji-group__label {
  font-size: 11px;
  font-weight: 600;
  color: var(--text-muted);
  padding-left: 2px;
}

.emoji-grid {
  display: grid;
  grid-template-columns: repeat(10, minmax(0, 1fr));
  gap: 2px;
}

.emoji-item {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 34px;
  border-radius: 8px;
  touch-action: manipulation;
}

.emoji-item:active {
  background: var(--hover);
}

.emoji-item__char {
  font-size: 21px;
  line-height: 1.1;
}
</style>
