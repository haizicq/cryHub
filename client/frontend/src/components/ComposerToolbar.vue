<script setup lang="ts">
/**
 * 输入框上方工具栏：附件（从输入行迁入）| emoji 弹层 | 阅后即焚开关 + 1..30 秒滑杆。
 */
import { Paperclip, Smile, Timer } from 'lucide-vue-next';
import { computed, nextTick, ref } from 'vue';

import { t } from '@/i18n';

import EmojiPicker from './EmojiPicker.vue';
import IconButton from './IconButton.vue';

const props = withDefaults(
  defineProps<{
    disabled?: boolean;
    allowAttach?: boolean;
    ephemeralSec?: number;
  }>(),
  { disabled: false, allowAttach: true, ephemeralSec: 0 },
);

const emit = defineEmits<{
  attach: [];
  selectEmoji: [emoji: string];
  toggleEphemeral: [on: boolean];
  setEphemeralSec: [sec: number];
}>();

const pickerOpen = ref(false);
const emojiAnchor = ref<HTMLElement | null>(null);

const ephemeralOn = computed(() => props.ephemeralSec > 0);
const ttlValue = computed(() => Math.min(30, Math.max(1, Math.round(props.ephemeralSec || 5))));
const attachDisabled = computed(() => props.disabled || !props.allowAttach);

function togglePicker(): void {
  if (props.disabled) return;
  pickerOpen.value = !pickerOpen.value;
}

function closePicker(): void {
  if (!pickerOpen.value) return;
  pickerOpen.value = false;
  const active = document.activeElement as HTMLElement | null;
  const anchor = emojiAnchor.value;
  const trigger = anchor?.querySelector('button') ?? null;
  // 仅当焦点在弹层/触发按钮上（Esc 或开关切换）时归还焦点；点外部不抢焦点。
  if (anchor !== null && (anchor.contains(active) || active === document.body || active === null)) {
    void nextTick(() => {
      if (trigger !== null) trigger.focus();
    });
  }
}

function onSelectEmoji(emoji: string): void {
  emit('selectEmoji', emoji);
}

function onToggleEphemeral(): void {
  if (props.disabled) return;
  emit('toggleEphemeral', !ephemeralOn.value);
}

function onRangeInput(event: Event): void {
  const raw = Number((event.target as HTMLInputElement | null)?.value ?? 5);
  if (!Number.isFinite(raw)) return;
  emit('setEphemeralSec', Math.min(30, Math.max(1, Math.round(raw))));
}
</script>

<template>
  <div class="composer-toolbar" role="toolbar" :aria-label="t('输入工具栏')" :class="{ disabled }">
    <div class="toolbar-row">
      <IconButton
        :label="t('添加附件')"
        :tip="t('附件')"
        :disabled="attachDisabled"
        @click="emit('attach')"
      >
        <Paperclip />
      </IconButton>

      <span ref="emojiAnchor" class="emoji-anchor">
        <IconButton
          :label="t('表情')"
          :tip="t('表情')"
          :disabled="disabled"
          :pressed="pickerOpen"
          data-emoji-trigger
          @mousedown.prevent
          @click="togglePicker"
        >
          <Smile />
        </IconButton>
        <EmojiPicker
          :open="pickerOpen"
          :anchor="emojiAnchor"
          @select="onSelectEmoji"
          @close="closePicker"
        />
      </span>

      <IconButton
        :label="t('阅后即焚')"
        :tip="t('阅后即焚')"
        :disabled="disabled"
        :pressed="ephemeralOn"
        @click="onToggleEphemeral"
      >
        <Timer />
      </IconButton>

      <div v-if="ephemeralOn" class="ttl-control">
        <Timer class="ttl-glyph" aria-hidden="true" />
        <input
          class="ttl-range"
          type="range"
          min="1"
          max="30"
          step="1"
          :value="ttlValue"
          :disabled="disabled"
          :aria-label="t('阅后即焚时长（秒）')"
          :aria-valuetext="t('{n} 秒后销毁', { n: ttlValue })"
          @input="onRangeInput"
        />
        <output class="ttl-value" aria-live="polite">{{ ttlValue }}s</output>
      </div>
    </div>
  </div>
</template>

<style scoped>
.composer-toolbar {
  display: flex;
  align-items: center;
  padding: 0 2px;
  overflow-x: auto;
  overflow-y: visible;
  scrollbar-width: none;
  --wails-draggable: no-drag;
}
.composer-toolbar::-webkit-scrollbar {
  display: none;
}
.toolbar-row {
  display: flex;
  align-items: center;
  gap: 2px;
  flex-wrap: nowrap;
  min-height: 34px;
  position: relative;
}
.composer-toolbar.disabled {
  opacity: 0.65;
}
.emoji-anchor {
  position: relative;
  display: inline-flex;
}
.ttl-control {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px 0 4px;
  height: 28px;
  border-radius: 999px;
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-secondary);
  flex: 0 0 auto;
}
.ttl-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
  color: var(--accent);
  flex: 0 0 auto;
}
.ttl-range {
  width: 110px;
  height: 4px;
  accent-color: var(--accent);
  cursor: pointer;
  flex: 0 0 auto;
}
.ttl-value {
  min-width: 26px;
  text-align: right;
  font-size: var(--fs-badge);
  font-variant-numeric: tabular-nums;
  color: var(--text-primary);
}
@media (max-width: 1099px) {
  .composer-toolbar {
    overflow-x: auto;
  }
}
</style>
