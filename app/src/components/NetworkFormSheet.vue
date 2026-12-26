<script setup lang="ts">
import { ref, watch } from 'vue';
import type { NetworkProfile, NetworkProfileInput } from '@/api';
import { t } from '@/i18n';
import { useRelayStore, useToastStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import { eventChecked } from './ui/events';
import { uiLabel } from './ui/labels';

const props = withDefaults(
  defineProps<{
    visible: boolean;
    network?: NetworkProfile | null;
  }>(),
  { network: null },
);

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'saved', network: NetworkProfile): void;
}>();

const relay = useRelayStore();
const toast = useToastStore();

const id = ref('');
const name = ref('');
const host = ref('');
const port = ref('9443');
const wsPort = ref('9444');
const channelId = ref('');
const insecure = ref(false);
const serverName = ref('');
const tlsCaFile = ref('');
const privateMode = ref(false);
const error = ref('');
const saving = ref(false);
const testing = ref(false);
const testOk = ref<boolean | null>(null);
const testMessage = ref('');

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    const n = props.network;
    id.value = n?.id ?? '';
    name.value = n?.name ?? '';
    host.value = n ? n.host : '127.0.0.1';
    port.value = n ? String(n.port) : '9443';
    wsPort.value = n ? String(n.wsPort || (n.port === 9443 ? 9444 : Math.min(65535, n.port + 1))) : '9444';
    channelId.value = n?.channelId ?? '';
    insecure.value = n ? n.insecure : true;
    serverName.value = n?.serverName ?? '';
    tlsCaFile.value = n?.tlsCaFile ?? '';
    privateMode.value = n?.private === true;
    error.value = '';
    testOk.value = null;
    testMessage.value = '';
  },
);

function buildInput(): NetworkProfileInput | null {
  const cleanName = name.value.trim();
  if (!cleanName) {
    error.value = uiLabel('请填写网络名称', 'Enter a network name');
    return null;
  }
  const cleanHost = host.value.trim();
  if (!cleanHost) {
    error.value = uiLabel('请填写服务器地址', 'Enter a server host');
    return null;
  }
  const portNum = Number(port.value);
  if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
    error.value = uiLabel('gRPC 端口需为 1–65535 的整数', 'gRPC port must be an integer between 1 and 65535');
    return null;
  }
  const wsPortNum = Number(wsPort.value);
  if (!Number.isInteger(wsPortNum) || wsPortNum < 1 || wsPortNum > 65535) {
    error.value = uiLabel('WS 端口需为 1–65535 的整数', 'WebSocket port must be an integer between 1 and 65535');
    return null;
  }
  const chId = channelId.value.trim().toUpperCase();
  if (chId && !/^[0-9A-HJKMNP-TV-Z]{16}$/.test(chId)) {
    error.value = uiLabel('信道 ID 应为 16 位 Crockford 字符', 'Channel ID must be 16 Crockford characters');
    return null;
  }
  error.value = '';
  return {
    id: id.value,
    name: cleanName,
    host: cleanHost,
    port: portNum,
    wsPort: wsPortNum,
    channelId: chId,
    insecure: insecure.value,
    serverName: serverName.value.trim(),
    tlsCaFile: tlsCaFile.value.trim(),
    private: privateMode.value,
  };
}

async function test(): Promise<void> {
  if (testing.value) return;
  const input = buildInput();
  if (!input) return;
  testing.value = true;
  testOk.value = null;
  testMessage.value = '';
  try {
    const res = await relay.testNetwork(input);
    testOk.value = res.ok;
    testMessage.value = res.ok ? t('connect.testOk', { ms: res.latencyMs }) : t('connect.testFail', { message: res.message });
  } catch (err) {
    const e = err as { message?: string };
    testOk.value = false;
    testMessage.value = t('connect.testFail', { message: e.message ?? t('error.INTERNAL') });
  } finally {
    testing.value = false;
  }
}

async function save(): Promise<void> {
  if (saving.value) return;
  const input = buildInput();
  if (!input) return;
  saving.value = true;
  try {
    const saved = await relay.upsertNetwork(input);
    toast.success(uiLabel('网络已保存', 'Network saved'));
    emit('saved', saved);
    emit('close');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    saving.value = false;
  }
}

function onInsecureChange(e: Event): void {
  insecure.value = eventChecked(e);
}

function onPrivateChange(e: Event): void {
  privateMode.value = eventChecked(e);
}
</script>

<template>
  <AppModal :visible="visible" :title="network ? t('connect.editNetwork') : t('connect.newNetwork')" @close="emit('close')">
    <view class="sheet-stack">
      <view class="field">
        <text class="field-label">{{ t('connect.networkName') }}</text>
        <view class="input-wrap">
          <input v-model="name" class="input-el" type="text" :maxlength="32" :placeholder="uiLabel('例如：家中中继', 'e.g. Home relay')" />
        </view>
      </view>

      <view class="field-row">
        <view class="field-row__main">
          <text class="field-row__title">{{ uiLabel('私密连接', 'Private connection') }}</text>
          <text class="field-row__desc">{{ uiLabel('仅创建者可见地址/端口并可在其下新建信道；受邀成员只看名称和私密标记', 'Only creator sees endpoint and creates channels; invitees see name + private badge only') }}</text>
        </view>
        <switch :checked="privateMode" color="var(--accent)" :aria-label="uiLabel('私密连接', 'Private connection')" @change="onPrivateChange" />
      </view>

      <view class="flex gap-3">
        <view class="field flex-1">
          <text class="field-label">{{ t('connect.host') }}</text>
          <view class="input-wrap">
            <input v-model="host" class="input-el" type="text" :placeholder="uiLabel('中继服务器地址', 'Relay host')" />
          </view>
        </view>
        <view class="field port-field">
          <text class="field-label">{{ uiLabel('gRPC 端口', 'gRPC port') }}</text>
          <view class="input-wrap">
            <input v-model="port" class="input-el" type="number" :maxlength="5" placeholder="9443" />
          </view>
        </view>
        <view class="field port-field">
          <text class="field-label">{{ uiLabel('WS 端口', 'WS port') }}</text>
          <view class="input-wrap">
            <input v-model="wsPort" class="input-el" type="number" :maxlength="5" placeholder="9444" />
          </view>
        </view>
      </view>

      <view class="field">
        <text class="field-label">{{ uiLabel('信道 ID（可选）', 'Channel ID (optional)') }}</text>
        <view class="input-wrap">
          <input v-model="channelId" class="input-el mono" type="text" :maxlength="16" :placeholder="uiLabel('16 位信道 ID，可稍后绑定', '16-char channel ID; can bind later')" />
        </view>
        <text class="field-hint">{{ uiLabel('桌面端用 gRPC 端口，移动端用 WS 端口；邀请包同时携带两个端口。', 'gRPC port for desktop, WS port for mobile; invites carry both.') }}</text>
      </view>

      <view class="field-row">
        <view class="field-row__main">
          <text class="field-row__title">{{ t('connect.insecure') }}</text>
          <text class="field-row__desc">{{ uiLabel('仅本地开发或自签 TLS 调试', 'Local dev or self-signed TLS only') }}</text>
        </view>
        <switch :checked="insecure" color="var(--accent)" :aria-label="t('connect.insecure')" @change="onInsecureChange" />
      </view>

      <view class="field">
        <text class="field-label">{{ t('connect.serverName') }}</text>
        <view class="input-wrap">
          <input v-model="serverName" class="input-el" type="text" :placeholder="uiLabel('TLS 证书中的服务器名称', 'TLS server name')" />
        </view>
      </view>

      <view class="field">
        <text class="field-label">{{ t('connect.tlsCaFile') }}</text>
        <view class="input-wrap">
          <input v-model="tlsCaFile" class="input-el" type="text" :placeholder="uiLabel('CA 文件路径（留空使用系统信任）', 'CA file path (empty = system trust)')" />
        </view>
      </view>

      <view v-if="testOk !== null" class="test-result" :class="testOk ? 'test-result--ok' : 'test-result--fail'">
        <UiIcon :name="testOk ? 'check' : 'alert'" :size="16" />
        <text class="flex-1">{{ testMessage }}</text>
      </view>
      <view v-if="error" class="notice notice--danger">
        <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
        <text class="flex-1 fs-compact">{{ error }}</text>
      </view>

      <view class="btn btn--ghost btn--block" :class="{ 'btn--loading': testing }" role="button" @tap="test">
        <view v-if="testing" class="spinner spinner--sm" />
        <UiIcon v-else name="wifi" :size="17" />
        <text>{{ testing ? t('connect.testing') : t('connect.test') }}</text>
      </view>
    </view>
    <template #footer>
      <view class="btn btn--ghost" role="button" @tap="emit('close')">{{ t('common.cancel') }}</view>
      <view class="btn btn--primary" :class="{ 'btn--loading': saving }" role="button" @tap="save">
        <view v-if="saving" class="spinner spinner--sm spinner--light" />
        <UiIcon v-else name="check" :size="17" />
        <text>{{ t('common.save') }}</text>
      </view>
    </template>
  </AppModal>
</template>

<style scoped>
.port-field {
  width: 88px;
}
</style>
