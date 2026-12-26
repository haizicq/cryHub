<script setup lang="ts">
import { ref, watch } from 'vue';
import UiIcon from './ui/UiIcon.vue';
import EmojiPicker from './EmojiPicker.vue';
import { uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    disabled?: boolean;
    allowAttach?: boolean;
    ephemeralSec?: number;
    uploading?: boolean;
  }>(),
  { disabled: false, allowAttach: true, ephemeralSec: 0, uploading: false },
);

const emit = defineEmits<{
  (e: 'attach'): void;
  (e: 'pickImages'): void;
  (e: 'selectEmoji', emoji: string): void;
  (e: 'toggleEphemeral', on: boolean): void;
  (e: 'setEphemeralSec', sec: number): void;
}>();

const pickerOpen = ref(false);
const attachDisabled = () => props.disabled || !props.allowAttach || props.uploading;

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) pickerOpen.value = false;
  },
);

function onAttach(): void {
  if (attachDisabled()) return;
  pickerOpen.value = false;
  emit('attach');
}

function onPickImages(): void {
  if (attachDisabled()) return;
  pickerOpen.value = false;
  emit('pickImages');
}

function togglePicker(): void {
  if (props.disabled) return;
  pickerOpen.value = !pickerOpen.value;
}

function onPickerSelect(emoji: string): void {
  if (props.disabled) return;
  emit('selectEmoji', emoji);
}

function toggleBurn(): void {
  if (props.disabled) return;
  pickerOpen.value = false;
  const on = props.ephemeralSec <= 0;
  emit('toggleEphemeral', on);
  if (on && props.ephemeralSec <= 0) emit('setEphemeralSec', 5);
}

function clampSec(sec: number): number {
  if (!Number.isFinite(sec)) return 5;
  return Math.min(30, Math.max(1, Math.round(sec)));
}

function step(delta: number): void {
  if (props.disabled) return;
  const base = props.ephemeralSec > 0 ? props.ephemeralSec : 5;
  emit('setEphemeralSec', clampSec(base + delta));
}

const secs = () => props.ephemeralSec || 5;
</script>

<template>
  <view class="composer-toolbar-wrap">
    <EmojiPicker
      :open="pickerOpen && !disabled"
      :disabled="disabled"
      @select="onPickerSelect"
      @close="pickerOpen = false"
    />
    <view class="composer-toolbar">
      <view class="composer-toolbar__tools">
        <view
          class="tool-btn"
          :class="{ 'tool-btn--disabled': attachDisabled() }"
          role="button"
          :aria-label="uiLabel('选择图片', 'Pick images')"
          :title="uiLabel('图片', 'Images')"
          :aria-disabled="attachDisabled()"
          @tap="onPickImages"
        >
          <UiIcon name="image" :size="19" />
        </view>

        <view
          class="tool-btn"
          :class="{ 'tool-btn--disabled': attachDisabled() }"
          role="button"
          :aria-label="uiLabel('选择文件', 'Pick files')"
          :title="uiLabel('文件', 'Files')"
          :aria-disabled="attachDisabled()"
          @tap="onAttach"
        >
          <view v-if="uploading" class="spinner spinner--sm" />
          <UiIcon v-else name="file" :size="19" />
        </view>

        <view
          class="tool-btn"
          :class="{ 'tool-btn--active': pickerOpen, 'tool-btn--disabled': disabled }"
          role="button"
          :aria-label="uiLabel('表情', 'Emoji')"
          :title="uiLabel('表情', 'Emoji')"
          :aria-expanded="pickerOpen"
          @tap="togglePicker"
        >
          <UiIcon name="smile" :size="19" />
        </view>

        <view
          class="tool-btn tool-btn--burn"
          :class="{ 'tool-btn--active': ephemeralSec > 0, 'tool-btn--disabled': disabled }"
          role="button"
          :aria-label="uiLabel('阅后即焚', 'Burn after reading')"
          :title="uiLabel('阅后即焚', 'Burn after reading')"
          :aria-pressed="ephemeralSec > 0"
          @tap="toggleBurn"
        >
          <UiIcon name="timer" :size="19" />
        </view>

        <view v-if="ephemeralSec > 0" class="burn-stepper">
          <view
            class="burn-step"
            :class="{ 'tool-btn--disabled': disabled || ephemeralSec <= 1 }"
            role="button"
            :aria-label="uiLabel('减少秒数', 'Decrease seconds')"
            @tap="step(-1)"
          >
            <UiIcon name="minus" :size="14" />
          </view>
          <text
            class="burn-stepper__value"
            role="spinbutton"
            :aria-label="uiLabel('阅后即焚时长（秒）', 'Burn timer (seconds)')"
            :aria-valuenow="secs()"
            aria-valuemin="1"
            aria-valuemax="30"
          >{{ secs() }}s</text>
          <view
            class="burn-step"
            :class="{ 'tool-btn--disabled': disabled || ephemeralSec >= 30 }"
            role="button"
            :aria-label="uiLabel('增加秒数', 'Increase seconds')"
            @tap="step(1)"
          >
            <UiIcon name="plus" :size="14" />
          </view>
        </view>
      </view>
    </view>
  </view>
</template>

<style scoped>
.composer-toolbar-wrap {
  position: relative;
  padding: 2px 10px 0;
}

.composer-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 40px;
  overflow-x: auto;
  flex-wrap: nowrap;
  -webkit-overflow-scrolling: touch;
  scrollbar-width: none;
}

.composer-toolbar::-webkit-scrollbar {
  display: none;
}

.composer-toolbar__tools {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.tool-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  min-width: 38px;
  height: 36px;
  padding: 0 9px;
  border-radius: 10px;
  color: var(--text-secondary);
  background: transparent;
  touch-action: manipulation;
  transition: background var(--dur-fast) var(--ease-out), color var(--dur-fast) var(--ease-out);
}

.tool-btn:active {
  background: var(--hover);
}

.tool-btn--active {
  color: var(--accent-text);
  background: var(--accent-soft);
}

.tool-btn--disabled {
  opacity: 0.38;
  pointer-events: none;
}

.tool-btn--burn {
  padding: 0;
  min-width: 38px;
}

.tool-btn__label {
  font-size: 12px;
  font-weight: 600;
  white-space: nowrap;
}

.burn-stepper {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 34px;
  padding: 0 2px;
  border-radius: 10px;
  background: var(--bg-input);
  border: 1px solid var(--border-subtle);
  flex-shrink: 0;
}

.burn-step {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: 8px;
  color: var(--text-secondary);
  touch-action: manipulation;
}

.burn-step:active {
  background: var(--hover);
  color: var(--text-primary);
}

.burn-stepper__value {
  min-width: 38px;
  text-align: center;
  font-size: 12px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  color: var(--accent-text);
}
</style>
