<script setup lang="ts">
/** 归墟 / CryHub 品牌标记：直接引用 public/icon.svg（与 client/assets/icon-master.png 同源）。 */
withDefaults(defineProps<{ size?: number }>(), { size: 26 });
</script>

<template>
  <img
    class="brand-mark"
    src="/icon.svg"
    :width="size"
    :height="size"
    alt=""
    draggable="false"
    decoding="async"
    aria-hidden="true"
  />
</template>

<style scoped>
.brand-mark {
  display: block;
  flex: 0 0 auto;
  object-fit: contain;
  border-radius: 22%;
  filter: drop-shadow(0 5px 14px rgba(0, 0, 0, 0.34));
  user-select: none;
}
</style>
