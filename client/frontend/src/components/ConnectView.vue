<script setup lang="ts">
/**
 * 连接页：连接状态摘要 + 网络配置（编辑/切换/连通性测试）+ 信道管理（新增绑定网络/导入/导出邀请/轮换/离开）。
 * 网络与连接动作直接走 session；信道/邀请类弹层动作 emit 给 App 编排。
 */
import {
  Copy,
  Hash,
  KeyRound,
  Link2,
  LoaderCircle,
  LogOut,
  Pencil,
  PlugZap,
  Plus,
  RefreshCw,
  Trash2,
  Wifi,
  WifiOff,
  X,
} from 'lucide-vue-next';
import { computed, onBeforeUnmount, reactive, ref } from 'vue';

import type {
  AppError,
  Channel,
  NetworkProfile,
  NetworkProfileInput,
  NetworkTestResult,
  RelayState,
  VaultState,
} from '@/bridge/types';
import { t } from '@/i18n';
import { bridge } from '@/bridge';
import { useDialogFocus } from '@/utils/dialog';
import { formatUnread } from '@/utils/format';
import {
  askConfirm,
  copyText,
  createChannel,
  reconnectRelay,
  removeNetwork,
  saveNetwork,
  state,
  switchNetwork,
  testNetwork,
} from '@/state/session';

import IconButton from './IconButton.vue';

const props = defineProps<{
  vault: VaultState;
  relay: RelayState;
  networks: NetworkProfile[];
  activeNetworkId: string;
  channels: Channel[];
  activeChannelId: string | null;
  watermarkBusyId?: string;
}>();

const emit = defineEmits<{
  importInvite: [];
  exportInvite: [channelId: string];
  rotateKey: [channelId: string];
  leaveChannel: [channelId: string];
  copyChannelId: [channelId: string];
  setWatermark: [channelId: string, enabled: boolean];
}>();

const relayLabel = computed(() => {
  switch (props.relay.state) {
    case 'active':
      return t('已连接');
    case 'connecting':
      return t('连接中');
    case 'handshaking':
      return t('握手中');
    case 'backoff':
      return t('重连中');
    default:
      return t('已断开');
  }
});

const activeNetwork = computed<NetworkProfile | null>(
  () => props.networks.find((item) => item.id === props.activeNetworkId) ?? null,
);

function unreadOfChannel(channel: Channel): number {
  if (channel.id === props.activeChannelId) return 0;
  return Math.max(0, channel.unread) + Math.max(0, channel.dmUnread ?? 0);
}

function unreadOfNetwork(profile: NetworkProfile): number {
  if (profile.id === props.activeNetworkId) return 0;
  return props.channels
    .filter((channel) => channel.networkId === profile.id)
    .reduce((sum, channel) => sum + Math.max(0, channel.unread) + Math.max(0, channel.dmUnread ?? 0), 0);
}

/* ---------------------------- 网络表单 ---------------------------- */

const formOpen = ref(false);
const editingId = ref('');
const formBusy = ref(false);
const formError = ref<AppError | null>(null);
const form = reactive<NetworkProfileInput>({
  id: '',
  name: '',
  host: '127.0.0.1',
  port: 9443,
  wsPort: 9444,
  channelId: '',
  insecure: true,
  serverName: '',
  tlsCaFile: '',
  private: false,
});
const formDialog = ref<HTMLElement | null>(null);
const formFocus = useDialogFocus(() => formOpen.value, formDialog);

function emptyNetwork(): NetworkProfileInput {
  return {
    id: '',
    name: '',
    host: '127.0.0.1',
    port: 9443,
    wsPort: 9444,
    channelId: '',
    insecure: true,
    serverName: '',
    tlsCaFile: '',
    private: false,
  };
}

function openAddNetwork(): void {
  Object.assign(form, emptyNetwork());
  editingId.value = '';
  formError.value = null;
  formOpen.value = true;
}

function openEditNetwork(profile: NetworkProfile): void {
  Object.assign(form, {
    id: profile.id,
    name: profile.name,
    host: profile.host,
    port: profile.port,
    wsPort: profile.wsPort || (profile.port === 9443 ? 9444 : Math.min(65535, profile.port + 1)),
    channelId: '',
    insecure: profile.insecure,
    serverName: profile.serverName,
    tlsCaFile: profile.tlsCaFile,
    private: profile.private === true,
  });
  editingId.value = profile.id;
  formError.value = null;
  formOpen.value = true;
}

async function submitNetwork(): Promise<void> {
  if (formBusy.value) return;
  formBusy.value = true;
  formError.value = null;
  const failure = await saveNetwork({ ...form, port: Number(form.port), wsPort: Number(form.wsPort) });
  formBusy.value = false;
  if (failure === null) {
    formOpen.value = false;
  } else {
    formError.value = failure;
  }
}

function onDeleteNetwork(profile: NetworkProfile): void {
  askConfirm({
    title: t('删除网络'),
    body: t('确定删除「{name}」？不会删除本地信道和消息。', { name: profile.name }),
    confirmLabel: t('删除'),
    danger: true,
    run: () => removeNetwork(profile.id),
  });
}

const switchingId = ref('');

async function chooseNetwork(id: string): Promise<void> {
  if (switchingId.value !== '') return;
  switchingId.value = id;
  await switchNetwork(id);
  switchingId.value = '';
}

/* ---------------------------- 连通性测试 ---------------------------- */

const testingId = ref('');
const rowTestResults = reactive<Record<string, NetworkTestResult>>({});
const testTimers = new Map<string, number>();

function scheduleTestClear(id: string): void {
  const timer = testTimers.get(id);
  if (timer !== undefined) window.clearTimeout(timer);
  const next = window.setTimeout(() => {
    delete rowTestResults[id];
    testTimers.delete(id);
  }, 4000);
  testTimers.set(id, next);
}

async function runTest(profile: NetworkProfile): Promise<void> {
  if (testingId.value !== '') return;
  testingId.value = profile.id;
  const result = await testNetwork({
    id: profile.id,
    name: profile.name,
    host: profile.host,
    port: profile.port,
    wsPort: profile.wsPort,
    channelId: profile.channelId,
    insecure: profile.insecure,
    serverName: profile.serverName,
    tlsCaFile: profile.tlsCaFile,
  });
  testingId.value = '';
  if (result !== null) {
    rowTestResults[profile.id] = result;
    scheduleTestClear(profile.id);
  }
}

onBeforeUnmount(() => {
  for (const timer of testTimers.values()) window.clearTimeout(timer);
  testTimers.clear();
});

/* ---------------------------- 新增信道（绑定网络） ---------------------------- */

const channelFormOpen = ref(false);
const channelFormBusy = ref(false);
const channelFormError = ref('');
const channelForm = reactive({
  name: '',
  networkId: '',
});
const channelWatermark = ref(true);
const channelRsaPrivate = ref('');
const channelRsaPublic = ref('');
const channelRsaBusy = ref(false);
const channelRsaError = ref('');
const channelDialog = ref<HTMLElement | null>(null);
const channelFocus = useDialogFocus(() => channelFormOpen.value, channelDialog);

let channelRsaSeq = 0;
async function generateChannelRsaKeys(): Promise<void> {
  const seq = ++channelRsaSeq;
  channelRsaBusy.value = true;
  channelRsaError.value = '';
  try {
    const keys = await bridge.channels.generateRSAKeys();
    if (seq !== channelRsaSeq) return;
    channelRsaPrivate.value = keys.privateKeyPem;
    channelRsaPublic.value = keys.publicKeyPem;
  } catch (err) {
    if (seq !== channelRsaSeq) return;
    channelRsaError.value = (err as { message?: string }).message ?? t('生成 RSA 密钥失败');
  } finally {
    if (seq === channelRsaSeq) channelRsaBusy.value = false;
  }
}

function networkHidden(net: NetworkProfile): boolean {
  return net.private === true && net.owned !== true;
}

const creatableNetworks = computed(() =>
  props.networks.filter((item) => !item.private || item.owned),
);

function openCreateChannel(): void {
  channelForm.name = '';
  const preferred = creatableNetworks.value.find((item) => item.id === props.activeNetworkId);
  channelForm.networkId = preferred?.id ?? creatableNetworks.value[0]?.id ?? '';
  channelFormError.value = '';
  channelWatermark.value = true;
  channelRsaPrivate.value = '';
  channelRsaPublic.value = '';
  channelFormOpen.value = true;
  void generateChannelRsaKeys();
}

async function submitCreateChannel(): Promise<void> {
  if (channelFormBusy.value) return;
  const name = channelForm.name.trim();
  const networkId = channelForm.networkId;
  if (name === '') {
    channelFormError.value = t('信道名称不能为空');
    return;
  }
  if (networkId === '' || !props.networks.some((item) => item.id === networkId && (!item.private || item.owned))) {
    channelFormError.value = t('请选择可用的公开连接或本人创建的私密连接');
    return;
  }
  if (channelRsaBusy.value) return;
  if (!channelRsaPrivate.value || !channelRsaPublic.value) {
    channelFormError.value = t('RSA 密钥尚未生成，请点击重新随机生成');
    return;
  }
  channelFormBusy.value = true;
  channelFormError.value = '';
  const channel = await createChannel(name, networkId, {
    privateKeyPem: channelRsaPrivate.value,
    publicKeyPem: channelRsaPublic.value,
    watermarkEnabled: channelWatermark.value,
  });
  channelFormBusy.value = false;
  if (channel === null) {
    channelFormError.value = t(state.lastError?.message ?? '新增信道失败');
    return;
  }
  channelFormOpen.value = false;
  emit('exportInvite', channel.id);
}

function roleLabel(channel: Channel): string {
  return channel.role === 'owner' ? t('所有者') : t('成员');
}

function networkNameForChannel(channel: Channel): string {
  const bound = props.networks.find((item) => item.id === channel.networkId);
  return bound?.name || t('未绑定网络');
}

function networkChannelNames(profile: NetworkProfile): string {
  const names = props.channels
    .filter((channel) => (channel.networkId ?? '') === profile.id)
    .map((channel) => channel.name);
  return names.length > 0 ? names.join('、') : t('未绑定信道');
}
</script>

<template>
  <section class="connect" :aria-label="t('连接')">
    <header class="head">
      <h1 class="title">
        <Wifi class="title-glyph" aria-hidden="true" />
        {{ t('连接') }}
      </h1>
      <p class="subtitle">{{ t('网络与信道配置') }}</p>
    </header>

    <div class="scroll">
      <!-- 连接状态摘要 -->
      <section class="card summary" :aria-label="t('连接状态')">
        <div class="summary-main">
          <span class="status" :class="relay.state">
            <LoaderCircle
              v-if="relay.state === 'connecting' || relay.state === 'handshaking'"
              class="glyph spin"
              aria-hidden="true"
            />
            <Wifi v-else-if="relay.state === 'active'" class="glyph" aria-hidden="true" />
            <WifiOff v-else class="glyph" aria-hidden="true" />
            {{ relayLabel }}
          </span>
          <span class="net-name">{{ activeNetwork?.name || relay.networkName || t('未配置网络') }}</span>
          <span v-if="vault.state !== 'unlocked'" class="locked">{{ t('保险库已锁定') }}</span>
        </div>
        <div class="summary-rows">
          <div class="kv">
            <span class="k">{{ t('中继地址') }}</span>
            <span class="v mono">{{ activeNetwork && networkHidden(activeNetwork) ? t('私密服务 · 地址已隐藏') : (relay.addr || '—') }}</span>
            <IconButton
              :label="t('复制中继地址')"
              :tip="t('复制')"
              :disabled="!relay.addr || (!!activeNetwork && networkHidden(activeNetwork))"
              @click="copyText(relay.addr)"
            >
              <Copy />
            </IconButton>
          </div>
          <div class="kv">
            <span class="k">{{ t('TLS 指纹') }}</span>
            <span class="v mono">{{ relay.tlsFingerprint || '—' }}</span>
            <IconButton
              :label="t('复制 TLS 指纹')"
              :tip="t('复制')"
              :disabled="!relay.tlsFingerprint"
              @click="relay.tlsFingerprint && copyText(relay.tlsFingerprint, 'sensitive')"
            >
              <Copy />
            </IconButton>
          </div>
        </div>
        <div class="summary-actions">
          <button type="button" class="btn" :disabled="relay.state === 'connecting'" @click="reconnectRelay">
            <RefreshCw class="btn-glyph" :class="{ spin: relay.state === 'connecting' }" aria-hidden="true" />
            {{ t('重新连接') }}
          </button>
        </div>
      </section>

      <!-- 网络配置 -->
      <section class="card" :aria-label="t('网络配置')">
        <div class="card-head">
          <h2 class="card-title">{{ t('网络配置') }}</h2>
          <div class="card-actions">
            <button type="button" class="btn accent" @click="openAddNetwork">
              <Plus class="btn-glyph" aria-hidden="true" />
              {{ t('新增网络') }}
            </button>
          </div>
        </div>

        <p v-if="networks.length === 0" class="empty">{{ t('还没有网络') }}</p>
        <ul v-else class="net-list" :aria-label="t('网络配置列表')">
          <li v-for="profile in networks" :key="profile.id" class="net-row">
            <div class="net-info">
              <span class="net-title">
                <span class="dot" :class="{ on: profile.id === activeNetworkId }" aria-hidden="true" />
                <span class="net-label">{{ profile.name }}</span>
                <span v-if="profile.private" class="tag">{{ t('私密服务') }}</span>
                <span v-if="profile.id === activeNetworkId" class="tag">{{ t('当前') }}</span>
                <span v-if="unreadOfNetwork(profile) > 0" class="net-unread">{{ formatUnread(unreadOfNetwork(profile)) }}</span>
              </span>
              <span v-if="networkHidden(profile)" class="net-addr mono">{{ t('私密服务 · 地址与端口已隐藏') }}</span>
              <span v-else class="net-addr mono">{{ profile.host }}:{{ profile.port }} · WS :{{ profile.wsPort }}</span>
              <span class="net-sub mono">{{ networkChannelNames(profile) }} · {{ networkHidden(profile) ? t('私密连接') : profile.insecure ? 'h2c' : 'TLS' }}</span>
              <span
                v-if="rowTestResults[profile.id]"
                class="test-result"
                :class="{ ok: rowTestResults[profile.id]?.ok }"
              >
                {{ rowTestResults[profile.id]?.message }}
                <template v-if="rowTestResults[profile.id]?.ok">
                  · {{ rowTestResults[profile.id]?.latencyMs }}ms
                </template>
              </span>
            </div>
            <div class="net-ops">
              <IconButton
                v-if="!networkHidden(profile)"
                :label="t('测试连通性')"
                :tip="t('测试')"
                :disabled="testingId !== ''"
                @click="runTest(profile)"
              >
                <PlugZap />
              </IconButton>
              <button
                type="button"
                class="btn small"
                :disabled="switchingId !== '' || profile.id === activeNetworkId"
                @click="chooseNetwork(profile.id)"
              >
                <LoaderCircle v-if="switchingId === profile.id" class="btn-glyph spin" aria-hidden="true" />
                {{ profile.id === activeNetworkId ? t('已连接') : t('切换') }}
              </button>
              <IconButton v-if="!networkHidden(profile)" :label="t('编辑网络')" :tip="t('编辑')" @click="openEditNetwork(profile)">
                <Pencil />
              </IconButton>
              <IconButton
                v-if="!networkHidden(profile)"
                :label="t('删除网络')"
                :tip="t('删除')"
                tone="danger"
                @click="onDeleteNetwork(profile)"
              >
                <Trash2 />
              </IconButton>
            </div>
          </li>
        </ul>
      </section>

      <!-- 信道区 -->
      <section class="card" :aria-label="t('信道')">
        <div class="card-head">
          <h2 class="card-title">{{ t('信道') }}</h2>
          <div class="card-actions">
            <button type="button" class="btn" @click="emit('importInvite')">
              <Link2 class="btn-glyph" aria-hidden="true" />
              {{ t('导入信道') }}
            </button>
            <button type="button" class="btn accent" @click="openCreateChannel">
              <Plus class="btn-glyph" aria-hidden="true" />
              {{ t('新增信道') }}
            </button>
          </div>
        </div>

        <p v-if="channels.length === 0" class="empty">{{ t('还没有信道') }}</p>
        <ul v-else class="channel-list" :aria-label="t('信道列表')">
          <li
            v-for="channel in channels"
            :key="channel.id"
            class="channel-row"
            :class="{ current: channel.id === activeChannelId }"
          >
            <div class="channel-info">
              <span class="channel-title">
                <Hash class="glyph" aria-hidden="true" />
                <span class="channel-name">{{ channel.name }}</span>
                <span v-if="channel.id === activeChannelId" class="tag">{{ t('当前') }}</span>
                <span v-if="unreadOfChannel(channel) > 0" class="net-unread">{{ formatUnread(unreadOfChannel(channel)) }}</span>
              </span>
              <code class="channel-id mono">{{ channel.id }}</code>
              <span class="channel-meta">
                {{ roleLabel(channel) }} · #{{ channel.keyId.slice(-4) }} · {{ channel.memberCount }} {{ t('成员') }} · {{ t('网络') }}: {{ networkNameForChannel(channel) }}
              </span>
            </div>
            <div class="net-ops">
              <button
                type="button"
                class="wm-switch"
                :class="{ on: channel.watermarkEnabled !== false }"
                role="switch"
                :aria-checked="channel.watermarkEnabled !== false"
                :aria-label="t('消息水印（昵称+追溯码）')"
                :title="t('截图可追溯至成员，请勿外传')"
                :disabled="watermarkBusyId === channel.id"
                @click="emit('setWatermark', channel.id, channel.watermarkEnabled === false)"
              >
                <span class="wm-knob" aria-hidden="true" />
              </button>
              <IconButton :label="t('复制信道 ID')" :tip="t('复制')" @click="emit('copyChannelId', channel.id)">
                <Copy />
              </IconButton>
              <IconButton :label="t('导出邀请')" :tip="t('导出邀请')" @click="emit('exportInvite', channel.id)">
                <Link2 />
              </IconButton>
              <IconButton :label="t('轮换密钥')" :tip="t('轮换密钥')" @click="emit('rotateKey', channel.id)">
                <KeyRound />
              </IconButton>
              <IconButton
                :label="t('离开信道')"
                :tip="t('离开信道')"
                tone="danger"
                @click="emit('leaveChannel', channel.id)"
              >
                <LogOut />
              </IconButton>
            </div>
          </li>
        </ul>
      </section>
    </div>

    <!-- 新增信道（绑定网络）弹层 -->
    <div v-if="channelFormOpen" class="overlay" @click.self="channelFormOpen = false">
      <div
        ref="channelDialog"
        class="dialog"
        role="dialog"
        aria-modal="true"
        :aria-label="t('新增信道')"
        @keydown.esc.prevent="channelFormOpen = false"
        @keydown.tab="channelFocus.onTab"
      >
        <header class="dialog-head">
          <h2 class="dialog-title">{{ t('新增信道') }}</h2>
          <IconButton :label="t('关闭')" :tip="t('关闭')" @click="channelFormOpen = false">
            <X />
          </IconButton>
        </header>
        <form class="form" @submit.prevent="submitCreateChannel">
          <label class="field">
            <span class="field-label">{{ t('信道名称') }}</span>
            <input v-model="channelForm.name" class="input" type="text" maxlength="64" required />
          </label>
          <label class="field">
            <span class="field-label">{{ t('绑定网络（从已有网络选择）') }}</span>
            <select v-model="channelForm.networkId" class="input" :disabled="creatableNetworks.length === 0" required>
              <option v-if="creatableNetworks.length === 0" value="">{{ t('没有可用于新建信道的连接') }}</option>
              <option v-for="profile in creatableNetworks" :key="profile.id" :value="profile.id">
                {{ profile.name }}{{ profile.private ? t('（私密服务）') : '' }}（{{ profile.host }}:{{ profile.port }}）
              </option>
            </select>
          </label>
          <div class="field">
            <span class="field-label">聊天 RSA 密钥对（新建信道使用）</span>
            <div class="rsa-actions">
              <span class="row-hint">
                {{ channelRsaBusy ? t('正在生成 RSA 密钥…') : t('可点击按钮重新随机生成一对新密钥') }}
              </span>
              <button
                type="button"
                class="btn small"
                :disabled="channelRsaBusy || channelFormBusy"
                @click="generateChannelRsaKeys"
              >
                <RefreshCw class="btn-glyph" :class="{ spin: channelRsaBusy }" aria-hidden="true" />
                {{ t('重新随机生成') }}
              </button>
            </div>
            <p v-if="channelRsaError" class="form-error" role="alert">{{ channelRsaError }}</p>
            <label class="field">
              <span class="field-label">RSA 公钥</span>
              <textarea class="input mono rsa-key" readonly rows="3" :value="channelRsaPublic" :placeholder="channelRsaBusy ? t('正在生成…') : ''" />
            </label>
            <label class="field">
              <span class="field-label">RSA 私钥</span>
              <textarea class="input mono rsa-key" readonly rows="4" :value="channelRsaPrivate" :placeholder="channelRsaBusy ? t('正在生成…') : ''" />
            </label>
          </div>
          <label class="check wm-create">
            <input v-model="channelWatermark" type="checkbox" />
            <span>{{ t('消息水印（昵称+追溯码）') }}</span>
          </label>
          <p class="dialog-note">{{ t('开启后邀请成员加入同一信道，所有成员聊天界面均显示水印（含昵称与追溯码）。') }}</p>
          <p v-if="creatableNetworks.length === 0" class="dialog-note">{{ t('没有可用于新建信道的连接：私密连接仅创建者可选择。') }}</p>
          <p v-if="channelFormError" class="form-error" role="alert">{{ channelFormError }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" @click="channelFormOpen = false">{{ t('取消') }}</button>
            <button
              type="submit"
              class="btn accent"
              :disabled="channelFormBusy || channelRsaBusy || creatableNetworks.length === 0"
            >
              <LoaderCircle v-if="channelFormBusy" class="btn-glyph spin" aria-hidden="true" />
              {{ t('创建并导出邀请') }}
            </button>
          </div>
        </form>
      </div>
    </div>

    <!-- 编辑网络弹层 -->
    <div v-if="formOpen" class="overlay" @click.self="formOpen = false">
      <div
        ref="formDialog"
        class="dialog"
        role="dialog"
        aria-modal="true"
        :aria-label="editingId ? t('编辑网络') : t('新增网络')"
        @keydown.esc.prevent="formOpen = false"
        @keydown.tab="formFocus.onTab"
      >
        <header class="dialog-head">
          <h2 class="dialog-title">{{ editingId ? t('编辑网络') : t('新增网络') }}</h2>
          <IconButton :label="t('关闭')" :tip="t('关闭')" @click="formOpen = false">
            <X />
          </IconButton>
        </header>
        <form class="form" @submit.prevent="submitNetwork">
          <label class="field">
            <span class="field-label">{{ t('网络名称') }}</span>
            <input v-model="form.name" class="input" type="text" :placeholder="t('例如：公司中继')" maxlength="64" required />
          </label>
          <label class="check">
            <input v-model="form.private" type="checkbox" />
            <span>{{ t('私密连接（仅创建者可看地址/端口并在其下新建信道）') }}</span>
          </label>
          <div class="field-row">
            <label class="field grow">
              <span class="field-label">{{ t('IP / 主机') }}</span>
              <input v-model="form.host" class="input" type="text" :placeholder="t('IP 或主机')" required />
            </label>
            <label class="field narrow">
              <span class="field-label">{{ t('gRPC 端口（桌面端）') }}</span>
              <input v-model.number="form.port" class="input" type="number" min="1" max="65535" required />
            </label>
            <label class="field narrow">
              <span class="field-label">{{ t('WS 端口（移动端）') }}</span>
              <input v-model.number="form.wsPort" class="input" type="number" min="1" max="65535" required />
            </label>
          </div>
          <label class="check">
            <input v-model="form.insecure" type="checkbox" />
            <span>{{ t('本地开发：不校验证书（服务端需允许明文连接）') }}</span>
          </label>
          <template v-if="!form.insecure">
            <label class="field">
              <span class="field-label">{{ t('TLS 服务器名') }}</span>
              <input v-model="form.serverName" class="input" type="text" />
            </label>
            <label class="field">
              <span class="field-label">{{ t('CA 文件路径') }}</span>
              <input v-model="form.tlsCaFile" class="input mono" type="text" />
            </label>
          </template>
          <p v-if="formError" class="form-error" role="alert">{{ t(formError.message) }}</p>
          <div class="dialog-actions">
            <button type="button" class="btn" @click="formOpen = false">{{ t('取消') }}</button>
            <button type="submit" class="btn accent" :disabled="formBusy">
              <LoaderCircle v-if="formBusy" class="btn-glyph spin" aria-hidden="true" />
              {{ t('保存') }}
            </button>
          </div>
        </form>
      </div>
    </div>

  </section>
</template>

<style scoped>
.connect {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-width: 0;
  min-height: 0;
}

.head {
  padding: 18px 24px 8px;
}

.title {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--fs-title);
  font-weight: 650;
}

.title-glyph {
  width: 18px;
  height: 18px;
  stroke-width: var(--icon-stroke);
  color: var(--accent);
}

.subtitle {
  margin-top: 4px;
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 24px 24px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.card {
  padding: 16px;
  border-radius: var(--radius-card);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  box-shadow: 0 1px 0 var(--surface-highlight) inset;
}

.card-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}

.card-title {
  font-size: var(--fs-body);
  font-weight: 600;
}

.card-actions,
.net-ops,
.summary-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.wm-switch {
  position: relative;
  width: 36px;
  height: 20px;
  border-radius: 999px;
  border: 1px solid var(--surface-border);
  background: var(--surface-3);
  cursor: pointer;
  flex: 0 0 auto;
}
.wm-switch.on {
  background: var(--accent);
  border-color: var(--accent);
}
.wm-switch:disabled {
  opacity: 0.6;
  cursor: default;
}
.wm-switch:focus-visible {
  outline: 2px solid var(--focus, var(--accent));
  outline-offset: 2px;
}
.wm-knob {
  position: absolute;
  top: 2px;
  left: 2px;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  background: var(--text-primary);
  transition: transform var(--dur-fast) var(--ease-out);
}
.wm-switch.on .wm-knob {
  transform: translateX(16px);
  background: var(--on-accent, #fff);
}

.summary {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.summary-main {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.status {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: 999px;
  background: var(--surface-3);
  border: 1px solid var(--surface-border);
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.status.active {
  color: var(--success);
}

.status.backoff,
.status.disconnected {
  color: var(--danger);
}

.net-name {
  font-weight: 600;
  color: var(--text-primary);
}

.locked {
  color: var(--warning);
  font-size: var(--fs-badge);
}

.summary-rows {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.kv {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: var(--fs-compact);
}

.kv .k {
  width: 84px;
  flex: 0 0 84px;
  color: var(--text-muted);
}

.kv .v {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-secondary);
}

.btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 32px;
  padding: 0 12px;
  border-radius: var(--radius-control);
  border: 1px solid var(--surface-border);
  background: var(--surface-3);
  color: var(--text-primary);
  font-size: var(--fs-compact);
  white-space: nowrap;
  transition: border-color var(--dur-fast) var(--ease-out), background var(--dur-fast) var(--ease-out);
}

.btn:hover:not(:disabled) {
  border-color: var(--border-strong);
  background: var(--hover);
}

.btn:disabled {
  opacity: 0.55;
  cursor: default;
}

.btn.accent {
  background: var(--accent);
  border-color: transparent;
  color: var(--on-accent);
  font-weight: 600;
}

.btn.small {
  height: 28px;
  padding: 0 10px;
  font-size: var(--fs-badge);
}

.btn-glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.glyph {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
}

.empty {
  padding: 16px 4px;
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.net-list,
.channel-list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.net-row,
.channel-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 12px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.channel-row.current {
  border-color: color-mix(in srgb, var(--accent) 45%, transparent);
}

.net-info,
.channel-info {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.net-title,
.channel-title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: 600;
  color: var(--text-primary);
}

.dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-muted);
}

.dot.on {
  background: var(--success);
}

.tag {
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--accent-soft);
  color: var(--accent);
  font-size: var(--fs-badge);
  font-weight: 500;
}

.net-addr,
.net-sub,
.channel-meta {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.net-sub,
.channel-meta {
  word-break: break-all;
}

.channel-id {
  color: var(--text-secondary);
  font-size: var(--fs-badge);
  letter-spacing: 0.4px;
  word-break: break-all;
}

.test-result {
  color: var(--danger);
  font-size: var(--fs-badge);
}

.test-result.ok {
  color: var(--success);
}

.share-grid {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding: 10px 12px;
  border-radius: var(--radius-control);
  background: var(--bg-base);
  border: 1px solid var(--border-subtle);
}

.share-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--fs-compact);
}

.share-row dt {
  flex: 0 0 auto;
  color: var(--text-muted);
}

.share-row dd {
  margin: 0;
  min-width: 0;
  color: var(--text-primary);
  text-align: right;
  word-break: break-all;
}

.share-keys {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.text-btn {
  padding: 0;
  color: var(--accent);
  font-size: inherit;
  text-decoration: underline;
}

.text-btn:hover {
  color: var(--accent-strong);
}

.overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--overlay);
  z-index: var(--z-overlay);
  animation: fade-in var(--dur-fast) var(--ease-out);
}

.dialog {
  display: flex;
  flex-direction: column;
  gap: 12px;
  width: min(560px, 100%);
  max-height: 90vh;
  overflow-y: auto;
  padding: 18px;
  border-radius: var(--radius-card);
  background: var(--bg-elevated);
  border: 1px solid var(--border-subtle);
  box-shadow: var(--shadow-panel);
}

.dialog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.dialog-title {
  font-size: var(--fs-body);
  font-weight: 650;
}

.dialog-note {
  color: var(--text-muted);
  font-size: var(--fs-compact);
}

.form {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.field-row {
  display: flex;
  gap: 10px;
}

.field.grow {
  flex: 1;
}

.field.narrow {
  width: 110px;
  flex: 0 0 110px;
}

.field-label {
  color: var(--text-secondary);
  font-size: var(--fs-badge);
}

.dialog-section-title {
  margin-top: 4px;
  color: var(--text-muted);
  font-size: var(--fs-badge);
  font-weight: 600;
  letter-spacing: 0.3px;
}

.input,
.textarea {
  width: 100%;
  padding: 8px 10px;
  border-radius: var(--radius-control);
  background: var(--surface-2);
  border: 1px solid var(--surface-border);
  color: var(--text-primary);
  font-size: var(--fs-compact);
}

.input:focus,
.textarea:focus {
  outline: 0;
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.textarea {
  resize: vertical;
  line-height: 1.45;
  word-break: break-all;
}

.check {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--text-secondary);
  font-size: var(--fs-compact);
}

.form-error {
  color: var(--danger);
  font-size: var(--fs-compact);
}

.dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}

.rsa-actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.rsa-key {
  width: 100%;
  box-sizing: border-box;
  resize: vertical;
  font-size: 11px;
  line-height: 1.35;
  white-space: pre;
  overflow: auto;
}

.wm-create {
  margin-top: 2px;
}

.net-unread {
  flex: 0 0 auto;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 999px;
  background: var(--danger);
  color: var(--on-danger, #fff);
  font-size: 10px;
  font-weight: 700;
  line-height: 18px;
  text-align: center;
}
</style>
