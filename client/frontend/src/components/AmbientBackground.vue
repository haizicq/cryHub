<script setup lang="ts">
/** 全窗环境光背景：应用态为极光光斑 + 细网格 + 暗角；锁屏态随机加载一张 PC 背景图并压暗。纯装饰，不参与交互。 */
withDefaults(defineProps<{ variant?: 'app' | 'lock' }>(), { variant: 'app' });

const LOCK_PHOTOS = [
  '/bg/pc1.webp',
  '/bg/pc2.webp',
  '/bg/pc3.webp',
  '/bg/pc4.webp',
  '/bg/pc5.webp',
] as const;
const lockPhoto = LOCK_PHOTOS[Math.floor(Math.random() * LOCK_PHOTOS.length)]!;
</script>

<template>
  <div class="ambient" :class="`ambient-${variant}`" :data-photo="variant === 'lock' ? lockPhoto : undefined" aria-hidden="true">
    <template v-if="variant === 'lock'">
      <span class="photo" :style="{ backgroundImage: `url(${lockPhoto})` }" />
      <span class="photo-scrim" />
      <span class="frame" />
      <span class="vignette" />
    </template>
    <template v-else>
      <span class="orb orb-a" />
      <span class="orb orb-b" />
      <span class="orb orb-c" />
      <span class="grid" />
      <span class="vignette" />
    </template>
  </div>
</template>

<style scoped>
.ambient {
  position: absolute;
  inset: 0;
  overflow: hidden;
  pointer-events: none;
  z-index: 0;
}

.orb {
  position: absolute;
  border-radius: 50%;
  filter: blur(12px);
  opacity: 0.9;
  will-change: transform;
}

.orb-a {
  width: 52vw;
  height: 52vw;
  left: -18vw;
  top: -26vw;
  background: radial-gradient(circle at 35% 35%, var(--ambient-a), transparent 68%);
  animation: ambient-drift 18s var(--ease-in-out) infinite;
}

.orb-b {
  width: 46vw;
  height: 46vw;
  right: -16vw;
  top: -18vw;
  background: radial-gradient(circle at 50% 50%, var(--ambient-b), transparent 70%);
  animation: ambient-drift-slow 22s var(--ease-in-out) infinite;
}

.orb-c {
  width: 38vw;
  height: 38vw;
  left: 30vw;
  bottom: -26vw;
  background: radial-gradient(circle at 50% 50%, var(--ambient-c), transparent 72%);
  animation: ambient-drift 26s var(--ease-in-out) infinite reverse;
}

.grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(var(--grid-line) 1px, transparent 1px),
    linear-gradient(90deg, var(--grid-line) 1px, transparent 1px);
  background-size: 48px 48px;
  mask-image: radial-gradient(ellipse 80% 70% at 50% 30%, #000 20%, transparent 80%);
  opacity: 0.55;
}

.vignette {
  position: absolute;
  inset: 0;
  background: radial-gradient(ellipse 120% 100% at 50% 40%, transparent 42%, rgba(0, 0, 0, 0.26) 100%);
}

/* ---- 锁屏态：随机 PC 背景图（cover）+ 压暗/晕影保证可读 ---- */
.ambient-lock {
  background: #04090c;
}

.photo {
  position: absolute;
  inset: 0;
  background-position: center;
  background-size: cover;
  background-repeat: no-repeat;
  opacity: 0;
  animation: lock-photo-in 700ms var(--ease-out) forwards;
}

.photo-scrim {
  position: absolute;
  inset: 0;
  background:
    linear-gradient(
      180deg,
      rgba(3, 9, 13, 0.66) 0%,
      rgba(3, 9, 13, 0.3) 32%,
      rgba(3, 8, 12, 0.42) 64%,
      rgba(2, 6, 9, 0.82) 100%
    ),
    radial-gradient(ellipse 82% 74% at 50% 46%, rgba(5, 14, 18, 0.12) 0%, rgba(2, 7, 10, 0.5) 100%);
}

.frame {
  position: absolute;
  inset: 16px;
  border: 1px solid rgba(178, 234, 246, 0.12);
  border-radius: 16px;
  box-shadow: inset 0 0 0 1px rgba(0, 0, 0, 0.22), 0 0 32px rgba(0, 0, 0, 0.18);
}

.ambient-lock .vignette {
  background: radial-gradient(
    ellipse 108% 96% at 50% 44%,
    transparent 38%,
    rgba(0, 0, 0, 0.34) 76%,
    rgba(0, 0, 0, 0.68) 100%
  );
}

@keyframes lock-photo-in {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

@media (max-width: 900px) {
  .orb {
    opacity: 0.65;
  }
}

@media (max-width: 720px) {
  .frame {
    inset: 10px;
    border-radius: 12px;
  }
}
</style>
