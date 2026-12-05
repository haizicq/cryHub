<script setup lang="ts">
/**
 * 统一图标按钮：图标 20px / stroke 1.75（docs/06 §4.3），
 * 强制 aria-label + 自绘 tooltip（docs/06 §12）。
 */
withDefaults(
  defineProps<{
    label: string;
    tip?: string;
    disabled?: boolean;
    pressed?: boolean;
    tone?: 'default' | 'danger' | 'accent';
  }>(),
  { tip: undefined, disabled: false, pressed: undefined, tone: 'default' },
);

const emit = defineEmits<{ click: [event: MouseEvent] }>();
</script>

<template>
  <button
    type="button"
    class="icon-btn tip"
    :class="[`tone-${tone}`]"
    :aria-label="label"
    :data-tip="tip ?? label"
    :aria-pressed="pressed"
    :disabled="disabled"
    @click="emit('click', $event)"
  >
    <slot />
  </button>
</template>

<style scoped>
.icon-btn :deep(svg) {
  width: var(--icon-size);
  height: var(--icon-size);
  stroke-width: var(--icon-stroke);
}

.tone-danger {
  color: var(--danger);
}

.tone-accent {
  color: var(--accent);
}
</style>
