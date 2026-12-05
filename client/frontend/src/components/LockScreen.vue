<script setup lang="ts">
/** 锁屏 / 建库（docs/06 §7.1）：独立整页，不做遮罩层。 */
import { ArrowRight, Eye, EyeOff, LoaderCircle, TriangleAlert } from 'lucide-vue-next';
import { computed, nextTick, ref, watch } from 'vue';

import type { AppError, VaultState } from '@/bridge/types';

const props = withDefaults(
  defineProps<{
    vault: VaultState;
    busy?: boolean;
    error?: AppError | null;
  }>(),
  { busy: false, error: null },
);

const emit = defineEmits<{
  unlock: [password: string];
  create: [password: string];
}>();

const createMode = computed(() => props.vault.state === 'uninitialized');
const password = ref('');
const confirmation = ref('');
const reveal = ref(false);
const shake = ref(false);
const firstField = ref<HTMLInputElement | null>(null);

const score = computed<number>(() => {
  const value = password.value;
  let points = 0;
  if (value.length >= 8) points += 1;
  if (value.length >= 12) points += 1;
  if (/[0-9]/.test(value) && /[a-zA-Z]/.test(value)) points += 1;
  if (/[^0-9a-zA-Z]/.test(value)) points += 1;
  return points;
});

const mismatch = computed(
  () => createMode.value && confirmation.value !== '' && confirmation.value !== password.value,
);

const canSubmit = computed(() => {
  if (props.busy) return false;
  if (password.value === '') return false;
  if (!createMode.value) return true;
  return password.value.length >= 8 && confirmation.value === password.value;
});

watch(
  () => props.error,
  async (error) => {
    if (!error) return;
    shake.value = true;
    password.value = '';
    confirmation.value = '';
    await nextTick();
    firstField.value?.focus();
    window.setTimeout(() => {
      shake.value = false;
    }, 240);
  },
);

function submit(): void {
  if (!canSubmit.value) return;
  if (createMode.value) emit('create', password.value);
  else emit('unlock', password.value);
}

function onKeydown(event: KeyboardEvent): void {
  if (event.key === 'Enter') {
    event.preventDefault();
    submit();
    return;
  }
  if (event.key === 'Escape') {
    password.value = '';
    confirmation.value = '';
  }
}

const segments = [0, 1, 2, 3];
</script>

<template>
  <div class="lock" @keydown="onKeydown">
    <div class="card" :class="{ shake }">
      <div class="brand">
        <span class="mark" aria-hidden="true">◈</span>
        <span>CryHub</span>
      </div>

      <p class="lead">{{ createMode ? '创建密码' : '输入密码解锁' }}</p>

      <div class="field" :class="{ invalid: error !== null }">
        <input
          ref="firstField"
          v-model="password"
          class="input"
          :type="reveal ? 'text' : 'password'"
          :placeholder="createMode ? '设置密码（至少 8 位）' : '密码'"
          aria-label="密码"
          autocomplete="off"
          spellcheck="false"
          :disabled="busy"
        />
        <button
          type="button"
          class="eye"
          :aria-label="reveal ? '隐藏密码' : '显示密码'"
          @click="reveal = !reveal"
        >
          <EyeOff v-if="reveal" class="glyph" aria-hidden="true" />
          <Eye v-else class="glyph" aria-hidden="true" />
        </button>
      </div>

      <div v-if="createMode" class="field">
        <input
          v-model="confirmation"
          class="input"
          :type="reveal ? 'text' : 'password'"
          placeholder="再次输入"
          aria-label="确认密码"
          autocomplete="off"
          spellcheck="false"
          :disabled="busy"
        />
      </div>

      <div v-if="createMode" class="strength" :aria-label="`密码强度 ${score}/4`">
        <span
          v-for="segment in segments"
          :key="segment"
          class="seg"
          :class="{ on: segment < score, weak: score === 1, mid: score === 2, strong: score >= 3 }"
        />
      </div>

      <p v-if="mismatch" class="hint danger">两次输入不一致</p>
      <p v-else-if="error" class="hint danger">
        <TriangleAlert class="glyph" aria-hidden="true" />
        {{ error.message }}
      </p>
      <p v-else-if="createMode" class="hint">密码无法找回</p>

      <button type="button" class="submit" :disabled="!canSubmit" @click="submit">
        <LoaderCircle v-if="busy" class="glyph spin" aria-hidden="true" />
        <ArrowRight v-else class="glyph" aria-hidden="true" />
        <span class="sr-only">{{ createMode ? '创建' : '解锁' }}</span>
      </button>

      <p class="foot">本地库仅存在于本机，密码不落盘</p>
    </div>
  </div>
</template>

<style scoped>
.lock {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-base);
  -webkit-app-region: drag;
  app-region: drag;
  --wails-draggable: drag;
  z-index: var(--z-overlay);
}

.card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-3);
  width: 320px;
  padding: var(--space-6) var(--space-4);
  border-radius: var(--radius-card);
  background: var(--bg-panel);
  border: 1px solid var(--border-subtle);
}

.card.shake {
  animation: shake-x var(--dur-shake) var(--ease-in-out) 2;
}

.brand {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--fs-title);
  font-weight: 600;
  letter-spacing: 0.5px;
}

.mark {
  color: var(--accent);
}

.lead {
  color: var(--text-secondary);
  font-size: var(--fs-compact);
}

.field {
  display: flex;
  align-items: center;
  width: 100%;
  height: 40px;
  padding-right: var(--space-1);
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
  --wails-draggable: no-drag;
}

.field.invalid {
  border-color: var(--danger);
}

.input {
  flex: 1;
  height: 100%;
  padding: 0 var(--space-3);
  color: var(--text-primary);
  font-size: var(--fs-body);
  letter-spacing: 2px;
}

.input::placeholder {
  color: var(--text-muted);
  letter-spacing: 0;
}

.eye {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--radius-control);
  color: var(--text-muted);
}

.eye:hover {
  background: var(--hover);
}

.glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.strength {
  display: flex;
  gap: 4px;
  width: 100%;
}

.seg {
  flex: 1;
  height: 4px;
  border-radius: 2px;
  background: var(--border-strong);
}

.seg.on.weak {
  background: var(--danger);
}

.seg.on.mid {
  background: var(--warning);
}

.seg.on.strong {
  background: var(--success);
}

.hint {
  display: flex;
  align-items: center;
  gap: 4px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.hint.danger {
  color: var(--danger);
}

.submit {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 44px;
  height: 44px;
  margin-top: var(--space-1);
  border-radius: 50%;
  background: var(--accent);
  color: #fff;
  transition: opacity var(--dur-fast) var(--ease-out);
}

.submit:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.foot {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

@keyframes shake-x {
  0%,
  100% {
    transform: translateX(0);
  }
  25% {
    transform: translateX(-4px);
  }
  75% {
    transform: translateX(4px);
  }
}
</style>
