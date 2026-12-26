import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import {
  getBridge,
  parseAppError,
  type Channel,
  type ChannelSAS,
  type InviteExport,
  type Member,
} from '@/api';

export const useChannelStore = defineStore('channels', () => {
  const channels = ref<Channel[]>([]);
  const membersByChannel = ref<Record<string, Member[]>>({});
  const sasByChannel = ref<Record<string, ChannelSAS>>({});
  const activeChannelId = ref<string | null>(null);
  const loading = ref(false);

  const activeChannel = computed(() => channels.value.find((c) => c.id === activeChannelId.value) ?? null);
  const sortedChannels = computed(() =>
    [...channels.value].sort((a, b) => (b.lastActiveAt || b.createdAt) - (a.lastActiveAt || a.createdAt)),
  );
  /** 应用级总未读（含静音信道）：Σ(unread + dmUnread)。仅用于应用内数字徽标。 */
  const unreadTotal = computed(() =>
    channels.value.reduce((sum, c) => sum + Math.max(0, c.unread ?? 0) + Math.max(0, c.dmUnread ?? 0), 0),
  );
  /** 提醒用未读（attentionUnread）：仅统计 !muted 信道，用于桌面角标/提醒决策。 */
  const attentionUnread = computed(() =>
    channels.value.reduce(
      (sum, c) => (c.muted ? sum : sum + Math.max(0, c.unread ?? 0) + Math.max(0, c.dmUnread ?? 0)),
      0,
    ),
  );

  /** 当前会话未读：群聊看 channel.unread，单聊只看对应成员 unread。 */
  function unreadOfConversation(channelId: string, peerId?: string | null): number {
    const id = (channelId ?? '').toUpperCase();
    const ch = channels.value.find((c) => c.id === id);
    if (!ch) return 0;
    if (!peerId) return Math.max(0, ch.unread ?? 0);
    const peer = peerId.toLowerCase();
    const member = (membersByChannel.value[id] ?? []).find((m) => m.id.toLowerCase() === peer);
    return Math.max(0, member?.unread ?? 0);
  }

  function setActiveChannel(id: string | null): void {
    activeChannelId.value = id ? id.toUpperCase() : null;
  }

  function upsertChannel(ch: Channel): void {
    const id = ch.id.toUpperCase();
    const idx = channels.value.findIndex((c) => c.id.toUpperCase() === id);
    const prev = idx >= 0 ? channels.value[idx] : null;
    if (idx >= 0) {
      const next = [...channels.value];
      next[idx] = ch;
      channels.value = next;
    } else {
      channels.value = [...channels.value, ch];
    }
    // channel:update 只带 dmUnread 合计；成员单聊未读（Member.unread）需按信道刷新成员表。
    if (prev && (prev.dmUnread ?? 0) !== (ch.dmUnread ?? 0) && membersByChannel.value[id]) {
      void loadMembers(id).catch(() => undefined);
    }
  }

  /** 仅本地清零指定会话未读（无有效消息 id 时不得调用 bridge.markRead）。 */
  function clearLocalUnread(channelId: string, peerId?: string | null): void {
    const id = (channelId ?? '').toUpperCase();
    const ch = channels.value.find((c) => c.id.toUpperCase() === id);
    if (!ch) return;
    if (peerId) {
      const peer = peerId.toLowerCase();
      const list = membersByChannel.value[id];
      if (list) {
        const nextMembers = list.map((m) => (m.id.toLowerCase() === peer ? { ...m, unread: 0 } : m));
        membersByChannel.value = { ...membersByChannel.value, [id]: nextMembers };
        const dmUnread = nextMembers.reduce((sum, m) => (m.isSelf ? sum : sum + Math.max(0, m.unread ?? 0)), 0);
        // 直接写回，避免 upsertChannel 触发 loadMembers 把本地清零覆盖回去。
        channels.value = channels.value.map((c) => (c.id.toUpperCase() === id ? { ...c, dmUnread } : c));
      }
      // 成员表未加载时无法安全重算 dmUnread，保留原值等待下一次 loadMembers。
      return;
    }
    if ((ch.unread ?? 0) !== 0) {
      channels.value = channels.value.map((c) => (c.id.toUpperCase() === id ? { ...c, unread: 0 } : c));
    }
  }

  function removeChannel(channelId: string, _reason?: string): void {
    const id = channelId.toUpperCase();
    channels.value = channels.value.filter((c) => c.id !== id);
    delete membersByChannel.value[id];
    delete sasByChannel.value[id];
    if (activeChannelId.value === id) activeChannelId.value = null;
  }

  function applyPresence(payload: { channelId: string; member: Member }): void {
    const id = payload.channelId.toUpperCase();
    const list = membersByChannel.value[id];
    if (list) {
      const idx = list.findIndex((m) => m.id === payload.member.id);
      if (idx >= 0) {
        const next = [...list];
        next[idx] = payload.member;
        membersByChannel.value = { ...membersByChannel.value, [id]: next };
      } else {
        membersByChannel.value = { ...membersByChannel.value, [id]: [...list, payload.member] };
      }
    }
    const ch = channels.value.find((c) => c.id === id);
    if (ch) {
      // 由 bridge 的 channel:update 同步计数；此处仅局部更新成员在线数估算。
    }
  }

  function applySas(sas: ChannelSAS): void {
    sasByChannel.value = { ...sasByChannel.value, [sas.channelId.toUpperCase()]: sas };
  }

  async function load(): Promise<Channel[]> {
    loading.value = true;
    try {
      channels.value = await getBridge().channels.list();
      if (activeChannelId.value && !channels.value.some((c) => c.id === activeChannelId.value)) {
        activeChannelId.value = null;
      }
      return channels.value;
    } finally {
      loading.value = false;
    }
  }

  async function generateRSAKeys(): Promise<{ privateKeyPem: string; publicKeyPem: string }> {
    try {
      return await getBridge().channels.generateRSAKeys();
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function create(
    name: string,
    networkId: string,
    options?: { privateKeyPem?: string; publicKeyPem?: string; watermarkEnabled?: boolean },
  ): Promise<Channel> {
    try {
      const ch = await getBridge().channels.create(name, networkId, options);
      upsertChannel(ch);
      return ch;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function importInvite(invite: string): Promise<Channel> {
    try {
      const ch = await getBridge().channels.importInvite(invite);
      upsertChannel(ch);
      return ch;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function leave(channelId: string): Promise<void> {
    await getBridge().channels.leave(channelId);
    removeChannel(channelId, 'left');
  }

  async function rename(channelId: string, name: string): Promise<Channel> {
    try {
      const ch = await getBridge().channels.rename(channelId, name);
      upsertChannel(ch);
      return ch;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function rotateKey(channelId: string): Promise<Channel> {
    try {
      const ch = await getBridge().channels.rotateKey(channelId);
      upsertChannel(ch);
      return ch;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function loadMembers(channelId: string): Promise<Member[]> {
    try {
      const list = await getBridge().channels.members(channelId);
      membersByChannel.value = { ...membersByChannel.value, [channelId.toUpperCase()]: list };
      return list;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function removeMember(channelId: string, memberId: string): Promise<Channel> {
    try {
      const ch = await getBridge().channels.removeMember(channelId, memberId);
      upsertChannel(ch);
      await loadMembers(channelId).catch(() => undefined);
      return ch;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function loadSas(channelId: string): Promise<ChannelSAS> {
    try {
      const res = await getBridge().channels.sas(channelId);
      applySas(res);
      return res;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function verifySas(channelId: string, code: string): Promise<ChannelSAS> {
    try {
      const res = await getBridge().channels.verifySas(channelId, code);
      applySas(res);
      return res;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  /** 设置信道水印开关（默认 true，持久化并随邀请包导出）。 */
  async function setWatermark(channelId: string, enabled: boolean): Promise<Channel> {
    try {
      const ch = await getBridge().channels.setWatermark(channelId, enabled);
      upsertChannel(ch);
      return ch;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function exportInvite(channelId: string): Promise<InviteExport> {
    try {
      return await getBridge().channels.exportInvite(channelId);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function exportInviteFile(channelId: string, destPath: string): Promise<InviteExport> {
    try {
      return await getBridge().channels.exportInviteFile(channelId, destPath);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  function clear(): void {
    channels.value = [];
    membersByChannel.value = {};
    sasByChannel.value = {};
    activeChannelId.value = null;
  }

  return {
    channels,
    membersByChannel,
    sasByChannel,
    activeChannelId,
    loading,
    activeChannel,
    sortedChannels,
    unreadTotal,
    attentionUnread,
    unreadOfConversation,
    setActiveChannel,
    upsertChannel,
    clearLocalUnread,
    removeChannel,
    applyPresence,
    applySas,
    load,
    create,
    generateRSAKeys,
    importInvite,
    leave,
    rename,
    rotateKey,
    loadMembers,
    removeMember,
    loadSas,
    verifySas,
    setWatermark,
    exportInvite,
    exportInviteFile,
    clear,
  };
});
