<script setup lang="ts">
/** 空状态：大号淡色图标 + 一行短句（docs/06 §10，≤14 个汉字）。 */
import { MessageSquare } from 'lucide-vue-next';
import type { Component } from 'vue';

withDefaults(
  defineProps<{
    text: string;
    icon?: Component;
  }>(),
  { icon: () => MessageSquare },
);
</script>

<template>
  <div class="empty" role="status">
    <component :is="icon" class="glyph" aria-hidden="true" />
    <p class="text">{{ text }}</p>
  </div>
</template>

<style scoped>
.empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  padding: var(--space-8) var(--space-4);
  color: var(--text-muted);
}

.glyph {
  width: 44px;
  height: 44px;
  stroke-width: 1.25;
  opacity: 0.45;
}

.text {
  font-size: var(--fs-compact);
}
</style>
