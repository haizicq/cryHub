<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { Channel, ChannelSAS, Member } from '@/api';
import { t } from '@/i18n';
import { useChannelStore, useToastStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import ConfirmDialog from './ui/ConfirmDialog.vue';
import UiIcon from './ui/UiIcon.vue';
import { avatarGradient, formatDateTime, formatUnread, initialOf, memberStatusText, shortId, statusDotClass, uiLabel } from './ui/labels';

const props = defineProps<{
  visible: boolean;
  channel: Channel;
  /** 隐藏 SAS 安全码核对区（会话页成员面板不再展示）。 */
  hideSas?: boolean;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'startDirect', peerId: string, name: string): void;
}>();

const channels = useChannelStore();
const toast = useToastStore();

const loading = ref(false);
const loadingSas = ref(false);
const sasError = ref('');
const sasInput = ref('');
const verifying = ref(false);
const removeTarget = ref<Member | null>(null);
const removing = ref(false);

const channelId = computed(() => props.channel.id.toUpperCase());
const members = computed<Member[]>(() => channels.membersByChannel[channelId.value] ?? []);
const sortedMembers = computed<Member[]>(() => {
  const rank: Record<string, number> = { online: 0, away: 1, offline: 2 };
  return [...members.value].sort((a, b) => {
    if (a.isSelf !== b.isSelf) return a.isSelf ? -1 : 1;
    const ra = rank[a.status] ?? 2;
    const rb = rank[b.status] ?? 2;
    if (ra !== rb) return ra - rb;
    return a.displayName.localeCompare(b.displayName);
  });
});
const onlineCount = computed(() => members.value.filter((m) => m.status === 'online').length);
const sas = computed<ChannelSAS | null>(() => channels.sasByChannel[channelId.value] ?? null);
const canRemove = computed(() => props.channel.role === 'owner');
const sasState = computed(() => sas.value?.state ?? 'waiting');
const sasReady = computed(() => !!sas.value?.ready && !!sas.value?.code);

watch(
  () => props.visible,
  (open) => {
    if (!open) return;
    sasError.value = '';
    sasInput.value = '';
    void loadAll();
  },
);

async function loadAll(): Promise<void> {
  if (loading.value) return;
  loading.value = true;
  try {
    await channels.loadMembers(channelId.value);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    loading.value = false;
  }
  await (props.hideSas ? Promise.resolve() : refreshSas());
}

async function refreshSas(): Promise<void> {
  if (loadingSas.value) return;
  loadingSas.value = true;
  sasError.value = '';
  try {
    await channels.loadSas(channelId.value);
  } catch (err) {
    const e = err as { code?: string; message?: string };
    sasError.value = e.message ?? t('error.INTERNAL');
  } finally {
    loadingSas.value = false;
  }
}

function onMemberTap(member: Member): void {
  if (member.isSelf) return;
  if (member.status !== 'online') {
    toast.info(uiLabel('对方不在线，暂时无法发起单聊', 'Member offline; direct chat unavailable'));
    return;
  }
  emit('startDirect', member.id, member.displayName);
  emit('close');
}

function askRemove(member: Member): void {
  removeTarget.value = member;
}

async function confirmRemove(): Promise<void> {
  const target = removeTarget.value;
  if (!target || removing.value) return;
  removing.value = true;
  try {
    await channels.removeMember(channelId.value, target.id);
    toast.success(uiLabel(`已移除成员「${target.displayName}」`, `Removed "${target.displayName}"`));
    removeTarget.value = null;
    await refreshSas();
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'INTERNAL', message: e.message ?? t('error.INTERNAL') });
  } finally {
    removing.value = false;
  }
}

async function verify(): Promise<void> {
  if (verifying.value) return;
  const code = sasInput.value.trim();
  if (!code) {
    toast.info(uiLabel('请输入与成员比对的 SAS 码', 'Enter the SAS code confirmed by members'));
    return;
  }
  verifying.value = true;
  try {
    const res = await channels.verifySas(channelId.value, code);
    if (res.state === 'verified') {
      toast.success(uiLabel('SAS 已核对一致', 'SAS verified'));
      sasInput.value = '';
    } else if (res.state === 'conflict') {
      toast.push({ code: 'MEMBER_CONFLICT', message: t('connect.sasConflict') }, 'error');
    }
  } catch (err) {
    const e = err as { code?: string; message?: string };
    toast.pushError({ code: e.code ?? 'SAS_NOT_READY', message: e.message ?? t('error.SAS_NOT_READY') });
  } finally {
    verifying.value = false;
  }
}
</script>

<template>
  <AppModal :visible="visible" :title="uiLabel('成员与安全', 'Members & security')" @close="emit('close')">
    <view class="member-panel">
      <view class="flex items-center justify-between">
        <view class="flex items-center gap-2">
          <UiIcon name="users" :size="17" />
          <text class="strong">{{ t('connect.members') }}</text>
          <text class="section-count">{{ members.length }} · {{ onlineCount }} {{ t('connect.online') }}</text>
        </view>
        <view
          class="icon-btn icon-btn--plain"
          :class="{ 'icon-btn--disabled': loading }"
          role="button"
          :aria-label="t('common.refresh')"
          :title="t('common.refresh')"
          @tap="loadAll"
        >
          <UiIcon name="refresh" :size="18" />
        </view>
      </view>

      <view v-if="members.length === 0 && loading" class="flex items-center justify-center gap-2 py-3">
        <view class="spinner" />
        <text class="muted fs-compact">{{ t('common.loading') }}</text>
      </view>
      <view v-else class="member-list">
        <view
          v-for="member in sortedMembers"
          :key="member.id"
          class="member-row"
          :class="{ 'member-row--self': member.isSelf }"
          @tap="onMemberTap(member)"
        >
          <view class="avatar" :style="{ background: avatarGradient(member.id) }">
            <text>{{ initialOf(member.displayName) }}</text>
            <view class="avatar__dot" :class="`avatar__dot--${member.status}`" />
          </view>
          <view class="member-row__main">
            <view class="member-row__line">
              <text class="member-row__name">{{ member.displayName }}</text>
              <text v-if="member.isSelf" class="tag tag--accent">{{ uiLabel('我', 'Me') }}</text>
              <text class="tag" :class="member.isSelf && channel.role === 'owner' ? 'tag--warning' : 'tag--muted'">{{ member.isSelf && channel.role === 'owner' ? t('connect.role.owner') : t('connect.role.member') }}</text>
              <text v-if="member.terminalType" class="tag tag--muted">{{ member.terminalType === 'mobile' ? t('connect.terminal.mobile') : t('connect.terminal.desktop') }}</text>
              <text v-if="member.keyChanged || member.trust === 'conflict'" class="tag tag--danger">{{ uiLabel('身份变更', 'Key changed') }}</text>
            </view>
            <text class="member-row__fp">{{ memberStatusText(member.status) }} · {{ shortId(member.fingerprint, 6) }}</text>
          </view>
          <text v-if="!member.isSelf && (member.unread ?? 0) > 0" class="unread-badge">{{ formatUnread(member.unread) }}</text>
          <view v-if="!member.isSelf" class="member-row__actions">
            <view
              class="icon-btn icon-btn--plain"
              :class="{ 'icon-btn--disabled': member.status !== 'online' }"
              role="button"
              :aria-label="uiLabel('单聊', 'Chat')"
              :title="uiLabel('单聊', 'Chat')"
              @tap.stop="onMemberTap(member)"
            >
              <UiIcon name="message" :size="16" />
            </view>
            <view
              v-if="canRemove"
              class="icon-btn icon-btn--plain icon-btn--danger"
              role="button"
              :aria-label="t('connect.removeMember')"
              :title="t('connect.removeMember')"
              @tap.stop="askRemove(member)"
            >
              <UiIcon name="trash" :size="16" />
            </view>
          </view>
        </view>
      </view>
      <text class="sheet-note">{{ t('connect.peerTap') }}</text>

      <view
        v-if="!hideSas"
        class="sas-card"
        :class="{ 'sas-card--verified': sasState === 'verified', 'sas-card--conflict': sasState === 'conflict' }"
      >
        <view class="sas-head">
          <view class="sas-title">
            <UiIcon name="shield" :size="17" />
            <text>{{ t('connect.sas') }}</text>
          </view>
          <view class="flex items-center gap-1">
            <text v-if="sasState === 'verified'" class="tag tag--success">
              <UiIcon name="check" :size="12" />
              <text>{{ t('connect.sasVerified') }}</text>
            </text>
            <view v-else-if="sasState === 'conflict'" class="tag tag--danger">
              <UiIcon name="alert" :size="12" />
              <text>{{ uiLabel('不一致', 'Conflict') }}</text>
            </view>
            <view
              class="icon-btn icon-btn--plain"
              :class="{ 'icon-btn--disabled': loadingSas }"
              role="button"
              :aria-label="t('common.refresh')"
              :title="t('common.refresh')"
              @tap="refreshSas"
            >
              <UiIcon name="refresh" :size="16" />
            </view>
          </view>
        </view>

        <view v-if="loadingSas && !sas" class="flex items-center gap-2">
          <view class="spinner spinner--sm" />
          <text class="fs-compact muted">{{ t('common.loading') }}</text>
        </view>
        <template v-else-if="!sasReady || sasState === 'waiting'">
          <text class="sas-desc">{{ t('connect.sasWaiting') }}</text>
          <text v-if="sas && sas.pendingMembers > 0" class="sas-desc">
            {{ uiLabel('待同步成员：', 'Pending members: ') }}{{ sas.pendingMembers }}
          </text>
        </template>

        <template v-if="sasReady">
          <text v-if="sasState !== 'verified'" class="sas-desc">{{ t('connect.sasReady') }}</text>
          <text class="sas-code">{{ sas?.code }}</text>
          <view v-if="sasState === 'conflict'" class="sas-warning">
            <UiIcon name="alert" :size="15" />
            <text class="flex-1">{{ t('connect.sasConflict') }}</text>
          </view>
          <view v-if="sasState !== 'verified'" class="sas-input-row">
            <view class="input-wrap">
              <input
                v-model="sasInput"
                class="input-el mono"
                type="text"
                :maxlength="29"
                :placeholder="t('connect.sasInput')"
                @confirm="verify"
              />
            </view>
            <view class="btn btn--primary btn--sm" :class="{ 'btn--loading': verifying }" role="button" @tap="verify">
              <view v-if="verifying" class="spinner spinner--sm spinner--light" />
              <UiIcon v-else name="check" :size="14" />
              <text>{{ t('connect.sasVerify') }}</text>
            </view>
          </view>
          <text v-if="sasState === 'verified' && sas?.verifiedAt" class="sas-desc">
            {{ formatDateTime(sas.verifiedAt) }}
          </text>
        </template>
        <text v-if="sasError" class="error-text">{{ sasError }}</text>
      </view>

      <view class="sheet-actions">
        <view class="btn btn--ghost" role="button" @tap="emit('close')">{{ t('common.close') }}</view>
      </view>
    </view>
  </AppModal>

  <ConfirmDialog
    :visible="!!removeTarget"
    :title="t('connect.removeMember')"
    :message="removeTarget ? uiLabel(`确认将「${removeTarget.displayName}」移出信道？`, `Remove 「${removeTarget.displayName}」 from this channel?`) : ''"
    :confirm-text="t('connect.removeMember')"
    danger
    :busy="removing"
    @confirm="confirmRemove"
    @cancel="removeTarget = null"
  />
</template>
