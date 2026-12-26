<script setup lang="ts">
/** 顶部 40px 自定义拖拽区 + 窗口按钮（docs/06 §3、§5 TitleBar）。 */
import { Bell, Circle, ShieldAlert, WifiOff } from 'lucide-vue-next';

import { appName, t } from '@/i18n';

import BrandMark from './BrandMark.vue';
import UpdateIndicator from './UpdateIndicator.vue';
import WindowControls from './WindowControls.vue';

const props = withDefaults(
  defineProps<{
    relayOnline: boolean;
    relayLabel: string;
    networkName: string;
    hasConflict: boolean;
    updateAvailable?: boolean;
    updateDownloading?: boolean;
    updateVersion?: string;
    updateProgress?: number;
    /** 发送失败消息数量（铃铛红色徽标，最大显示 99+）。 */
    failedCount?: number;
    /** 其他连接下的未读消息数量（网络选择入口红色徽标，最大显示 99+）。 */
    networkUnread?: number;
  }>(),
  {
    updateAvailable: false,
    updateDownloading: false,
    updateVersion: '',
    updateProgress: 0,
    failedCount: 0,
    networkUnread: 0,
  },
);

const emit = defineEmits<{
  openConnect: [];
  downloadUpdate: [];
  openFailed: [];
}>();

function openConnect(): void {
  emit('openConnect');
}

</script>

<template>
  <header class="titlebar">
    <div class="brand">
      <BrandMark :size="28" />
      <span class="name">{{ appName() }}</span>
      <span class="brand-divider" aria-hidden="true" />
      <button
        type="button"
        class="network-pill"
        :title="props.networkName ? t('当前连接网络；点击打开连接页') : t('请先在连接页新增网络')"
        :aria-label="t('当前连接网络') + ': ' + (props.networkName || t('未配置网络'))"
        @click="openConnect"
      >
        <span class="network-name">{{ props.networkName || t('未配置网络') }}</span>
        <span v-if="props.networkUnread > 0" class="network-badge">
          {{ props.networkUnread > 99 ? '99+' : props.networkUnread }}
        </span>
      </button>
    </div>

    <div class="drag-fill" />

    <div class="relay" :class="{ online: relayOnline }">
      <Circle v-if="relayOnline" :size="7" :stroke-width="0" fill="currentColor" aria-hidden="true" />
      <WifiOff v-else class="relay-off-glyph" aria-hidden="true" />
      <span>{{ relayLabel }}</span>
    </div>

    <span
      v-if="hasConflict"
      class="conflict tip"
      role="status"
      :aria-label="t('公钥冲突')"
      :data-tip="t('公钥冲突')"
    >
      <ShieldAlert class="conflict-glyph" aria-hidden="true" />
    </span>

    <button
      type="button"
      class="bell tip"
      :aria-label="t('发送失败的消息') + (props.failedCount > 0 ? ` (${props.failedCount})` : '')"
      :data-tip="t('发送失败的消息')"
      @click="emit('openFailed')"
    >
      <Bell :size="15" aria-hidden="true" />
      <span v-if="props.failedCount > 0" class="bell-badge">{{ props.failedCount > 99 ? '99+' : props.failedCount }}</span>
    </button>

    <UpdateIndicator
      :show="updateAvailable"
      :downloading="updateDownloading"
      :version="updateVersion"
      :progress="updateProgress"
      @download="emit('downloadUpdate')"
    />

    <WindowControls />
  </header>
</template>

<style scoped>
.titlebar {
  position: relative;
  z-index: 5;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: var(--titlebar-height);
  padding: 0 var(--space-2) 0 var(--space-4);
  background: var(--titlebar-bg);
  border-bottom: 1px solid var(--surface-border);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
  backdrop-filter: blur(22px) saturate(125%);
  -webkit-app-region: drag;
  app-region: drag;
  /* Wails v3 拖拽约定 */
  --wails-draggable: drag;
  user-select: none;
}

.brand {
  display: flex;
  align-items: center;
  gap: 10px;
  color: var(--text-primary);
  font-size: var(--fs-compact);
  letter-spacing: 0.5px;
  -webkit-app-region: no-drag;
  app-region: no-drag;
  --wails-draggable: no-drag;
}

.name {
  font-size: 14px;
  font-weight: 650;
  letter-spacing: 0.8px;
  text-shadow: 0 1px 18px rgba(79, 140, 255, 0.18);
}

.brand-divider {
  width: 1px;
  height: 18px;
  margin: 0 2px;
  background: var(--surface-border);
}

.network-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  height: 30px;
  max-width: 210px;
  padding: 0 12px;
  border-radius: 999px;
  border: 1px solid var(--surface-border);
  background: var(--surface-2);
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
  transition: border-color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
  cursor: pointer;
}

.network-pill:hover {
  border-color: var(--border-strong);
  background: var(--surface-3);
  color: var(--text-primary);
}

.network-pill:focus-visible {
  outline: 2px solid var(--focus);
  outline-offset: 2px;
}

.network-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.network-badge {
  flex: 0 0 auto;
  min-width: 18px;
  height: 18px;
  margin-left: 5px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--danger);
  color: var(--on-danger, #fff);
  font-size: 10px;
  font-weight: 700;
  line-height: 18px;
  text-align: center;
}

.drag-fill {
  flex: 1;
  height: 100%;
}

.relay {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  margin-right: 6px;
  padding: 5px 11px;
  border-radius: 999px;
  border: 1px solid rgba(248, 113, 113, 0.26);
  background: rgba(248, 113, 113, 0.08);
  color: var(--danger);
  font-size: var(--fs-badge);
  white-space: nowrap;
}

.relay.online {
  color: var(--success);
  border-color: rgba(52, 211, 153, 0.22);
  background: rgba(52, 211, 153, 0.08);
}

.relay-off-glyph {
  width: 13px;
  height: 13px;
  stroke-width: var(--icon-stroke);
}

.conflict {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 999px;
  border: 1px solid rgba(248, 113, 113, 0.3);
  background: var(--danger-soft);
  color: var(--danger);
}

.conflict-glyph {
  width: 16px;
  height: 16px;
  stroke-width: var(--icon-stroke);
}

.bell {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 9px;
  border: 0;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}

.bell:hover {
  background: var(--hover);
  color: var(--text-primary);
}

.bell-badge {
  position: absolute;
  top: -4px;
  right: -4px;
  min-width: 16px;
  height: 16px;
  padding: 0 4px;
  border-radius: 999px;
  background: #ef4444;
  color: #fff;
  font-size: 10px;
  font-weight: 700;
  line-height: 16px;
  text-align: center;
  pointer-events: none;
}
</style>
