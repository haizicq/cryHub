<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { Channel } from '@/api';
import { t } from '@/i18n';
import { useChannelStore, useRelayStore, useToastStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import EmptyState from './ui/EmptyState.vue';
import { eventChecked } from './ui/events';
import { uiLabel } from './ui/labels';

const props = defineProps<{ visible: boolean }>();
const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'created', channel: Channel): void;
}>();

const channels = useChannelStore();
const relay = useRelayStore();
const toast = useToastStore();

const name = ref('');
const networkId = ref('');
const busy = ref(false);
const error = ref('');
const creatableNetworks = computed(() => relay.networks.filter((n) => !n.private || n.owned));
/** 新建信道时是否启用消息水印（默认开启；可随邀请导出/导入携带）。 */
const watermarkOn = ref(true);
const rsaPrivatePem = ref('');
const rsaPublicPem = ref('');
const rsaBusy = ref(false);
const rsaError = ref('');
let rsaSeq = 0;

async function generateRSAKeys(): Promise<void> {
  const seq = ++rsaSeq;
  rsaBusy.value = true;
  rsaError.value = '';
  try {
    const keys = await channels.generateRSAKeys();
    if (seq !== rsaSeq) return;
    rsaPrivatePem.value = keys.privateKeyPem;
    rsaPublicPem.value = keys.publicKeyPem;
  } catch (err) {
    if (seq !== rsaSeq) return;
    const e = err as { message?: string };
    rsaError.value = e.message ?? uiLabel('生成 RSA 密钥失败', 'Failed to generate RSA keys');
  } finally {
    if (seq === rsaSeq) rsaBusy.value = false;
  }
}

watch(
  () => props.visible,
  async (open) => {
    if (!open) return;
    name.value = '';
    error.value = '';
    watermarkOn.value = true;
    rsaPrivatePem.value = '';
    rsaPublicPem.value = '';
    void generateRSAKeys();
    try {
      if (relay.networks.length === 0) await relay.load();
    } catch {
      // 忽略加载错误，由空态提示
    }
    networkId.value = creatableNetworks.value.find((n) => n.id === relay.activeNetworkId)?.id ?? creatableNetworks.value[0]?.id ?? '';
  },
);

function selectNetwork(id: string): void {
  networkId.value = id;
}

function onWatermarkChange(e: Event): void {
  watermarkOn.value = eventChecked(e);
}

async function submit(): Promise<void> {
  if (busy.value) return;
  const clean = name.value.trim();
  if (!clean) {
    error.value = uiLabel('请输入信道名称', 'Enter a channel name');
    return;
  }
  if (!networkId.value || !creatableNetworks.value.some((n) => n.id === networkId.value)) {
    error.value = uiLabel('没有可用的公开连接或本人创建的私密连接', 'No usable public/owned private connection');
    return;
  }
  if (rsaBusy.value) return;
  if (!rsaPrivatePem.value || !rsaPublicPem.value) {
    error.value = uiLabel('RSA 密钥尚未生成，请点击重新随机生成', 'RSA keys not ready; regenerate first');
    return;
  }
  busy.value = true;
  error.value = '';
  try {
    const ch = await channels.create(clean, networkId.value, {
      privateKeyPem: rsaPrivatePem.value,
      publicKeyPem: rsaPublicPem.value,
      watermarkEnabled: watermarkOn.value,
    });
    toast.success(uiLabel(`信道「${ch.name}」已创建`, `Channel "${ch.name}" created`));
    emit('created', ch);
    emit('close');
  } catch (err) {
    const e = err as { code?: string; message?: string };
    error.value = e.message ?? t('error.INTERNAL');
    toast.pushError({ code: e.code ?? 'INTERNAL', message: error.value });
  } finally {
    busy.value = false;
  }
}
</script>

<template>
  <AppModal :visible="visible" :title="t('connect.newChannel')" @close="emit('close')">
    <view class="sheet-stack">
      <EmptyState
        v-if="creatableNetworks.length === 0"
        icon="wifi"
        :title="uiLabel('没有可用于新建信道的连接', 'No connection available')"
        :description="uiLabel('私密连接仅创建者可选；请先新增公开连接或邀请创建者操作。', 'Private connections are creator-only; add a public one or ask its creator.')"
      />
      <template v-else>
        <view class="field">
          <text class="field-label">{{ t('connect.channelName') }}</text>
          <view class="input-wrap">
            <input v-model="name" class="input-el" type="text" :maxlength="32" :placeholder="uiLabel('例如：家庭群、项目组', 'e.g. Family, Project')" @confirm="submit" />
          </view>
        </view>
        <view class="field">
          <text class="field-label">{{ uiLabel('绑定网络', 'Bind network') }}</text>
          <view class="network-picker">
            <view
              v-for="net in creatableNetworks"
              :key="net.id"
              class="network-chip"
              :class="{ 'network-chip--active': networkId === net.id }"
              role="button"
              @tap="selectNetwork(net.id)"
            >
              <UiIcon :name="networkId === net.id ? 'check' : 'wifi'" :size="15" />
              <text>{{ net.name }}{{ net.private ? ` · ${uiLabel('私密服务', 'Private')}` : '' }}</text>
            </view>
          </view>
          <text class="field-hint">{{ uiLabel('生成独立密钥与聊天 RSA 密钥，仅本设备可解密。', 'Gets its own channel key and chat RSA key, decryptable only here.') }}</text>
        </view>
        <view class="field">
          <view class="rsa-head">
            <text class="field-label">{{ uiLabel('聊天 RSA 密钥对', 'Chat RSA key pair') }}</text>
            <view
              class="btn btn--ghost btn--xs rsa-regen"
              :class="{ 'btn--disabled': rsaBusy || busy }"
              role="button"
              :aria-label="uiLabel('重新随机生成 RSA 密钥', 'Regenerate RSA keys')"
              @tap="!rsaBusy && !busy && generateRSAKeys()"
            >
              <view v-if="rsaBusy" class="spinner spinner--sm" />
              <UiIcon v-else name="refresh" :size="14" />
              <text>{{ uiLabel('重新随机生成', 'Regenerate') }}</text>
            </view>
          </view>
          <text v-if="rsaError" class="field-hint" style="color: var(--danger)">{{ rsaError }}</text>
          <text class="field-label">{{ uiLabel('公钥', 'Public key') }}</text>
          <textarea class="input-el rsa-key" :value="rsaPublicPem" :maxlength="-1" disabled :placeholder="rsaBusy ? uiLabel('生成中…', 'Generating…') : ''" />
          <text class="field-label">{{ uiLabel('私钥', 'Private key') }}</text>
          <textarea class="input-el rsa-key" :value="rsaPrivatePem" :maxlength="-1" disabled :placeholder="rsaBusy ? uiLabel('生成中…', 'Generating…') : ''" />
        </view>
        <view class="field">
          <view class="watermark-row">
            <view class="watermark-row__main">
              <view class="watermark-row__title">
                <UiIcon name="shield" :size="16" />
                <text>{{ uiLabel('消息水印（昵称+追溯码）', 'Watermark (name + trace code)') }}</text>
              </view>
              <text class="field-hint">{{ uiLabel('截图可追溯至成员，请勿外传', 'Screenshots are traceable') }}</text>
            </view>
            <switch
              :checked="watermarkOn"
              color="var(--accent)"
              :aria-label="uiLabel('消息水印（昵称+追溯码）', 'Watermark (name + trace code)')"
              @change="onWatermarkChange"
            />
          </view>
        </view>
        <view v-if="error" class="notice notice--danger">
          <view class="notice__icon"><UiIcon name="alert" :size="16" /></view>
          <text class="flex-1 fs-compact">{{ error }}</text>
        </view>
      </template>
    </view>
    <template #footer>
      <view class="btn btn--ghost" role="button" @tap="emit('close')">{{ t('common.cancel') }}</view>
      <view
        class="btn btn--primary"
        :class="{ 'btn--loading': busy, 'btn--disabled': creatableNetworks.length === 0 || rsaBusy || !rsaPrivatePem || !rsaPublicPem }"
        role="button"
        @tap="submit"
      >
        <view v-if="busy" class="spinner spinner--sm spinner--light" />
        <UiIcon v-else name="plus" :size="17" />
        <text>{{ uiLabel('创建信道', 'Create') }}</text>
      </view>
    </template>
  </AppModal>
</template>

<style scoped>
.rsa-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.rsa-key {
  width: 100%;
  box-sizing: border-box;
  min-height: 62px;
  height: 72px;
  margin: 4px 0 8px;
  padding: 6px 8px;
  font-family: var(--font-mono, monospace);
  font-size: 10px;
  line-height: 1.35;
  background: var(--bg-input);
  border: 1px solid var(--border-subtle);
  border-radius: 8px;
  color: var(--text-secondary);
}
</style>
