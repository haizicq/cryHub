import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, parseAppError, type AppError, type Message, type MessagePage, type MessageState } from '@/api';

/** conversationKey = `${channelId}:${peerId ?? ''}`（peerId 为空表示群聊）。 */
export function conversationKey(channelId: string, peerId?: string | null): string {
  return `${(channelId ?? '').toUpperCase()}:${(peerId ?? '').toLowerCase()}`;
}

/** 消息本地时间：优先本机收发时间，旧数据回退 ts。 */
function messageLocalTs(m: Message): number {
  return m.localTs && m.localTs > 0 ? m.localTs : m.ts;
}

export const useChatStore = defineStore('chat', () => {
  const messagesByConversation = ref<Record<string, Message[]>>({});
  const cursors = ref<Record<string, string | null>>({});
  const hasMore = ref<Record<string, boolean>>({});
  const loading = ref<Record<string, boolean>>({});
  const drafts = ref<Record<string, string>>({});
  const replyTo = ref<Record<string, string | null>>({});
  const sending = ref(false);
  const activeConversation = ref<string | null>(null);

  const activeMessages = computed<Message[]>(() => {
    if (!activeConversation.value) return [];
    return messagesByConversation.value[activeConversation.value] ?? [];
  });

  function setActiveConversation(channelId: string | null, peerId?: string | null): void {
    activeConversation.value = channelId ? conversationKey(channelId, peerId) : null;
  }

  function setDraft(channelId: string, peerId: string | null, text: string): void {
    drafts.value = { ...drafts.value, [conversationKey(channelId, peerId)]: text };
  }

  function setReplyTo(channelId: string, peerId: string | null, messageId: string | null): void {
    replyTo.value = { ...replyTo.value, [conversationKey(channelId, peerId)]: messageId };
  }

  function upsertMessage(message: Message, peerId?: string | null): void {
    let conv: string;
    if (peerId !== undefined) {
      conv = conversationKey(message.channelId, peerId);
    } else if (message.kind === 12 || (message.targetId && !message.mine)) {
      // 单聊入站消息对端是 senderId；出站消息 targetId 由调用方通常已带 peerId。
      if (message.mine) {
        conv = conversationKey(message.channelId, message.targetId ?? '');
      } else {
        conv = conversationKey(message.channelId, message.senderId);
      }
    } else if (message.kind === 12) {
      conv = conversationKey(message.channelId, message.mine ? (message.targetId ?? '') : message.senderId);
    } else {
      conv = conversationKey(message.channelId, null);
    }
    const list = messagesByConversation.value[conv] ?? [];
    const idx = list.findIndex((m) => m.id === message.id);
    if (idx >= 0) {
      const next = [...list];
      const prev = next[idx]!;
      // 已销毁消息不得被旧 DTO/重放恢复正文（防止 downgrade）。
      if (prev.burnState === 'burned') {
        next[idx] = { ...prev, ...message, text: null, burnState: 'burned', burnAt: null };
      } else {
        next[idx] = { ...prev, ...message };
      }
      messagesByConversation.value = { ...messagesByConversation.value, [conv]: next };
    } else {
      const next = [...list, message].sort((a, b) =>
        messageLocalTs(a) !== messageLocalTs(b)
          ? messageLocalTs(a) - messageLocalTs(b)
          : a.id < b.id
            ? -1
            : 1,
      );
      messagesByConversation.value = { ...messagesByConversation.value, [conv]: next };
    }
  }

  /** 入站 message:new 事件入口：根据事件消息推断所属会话。 */
  function onMessageNew(message: Message): void {
    if (message.kind === 12) {
      // 单聊：出站用 targetId，入站用 senderId。
      upsertMessage(message, message.mine ? (message.targetId ?? '') : message.senderId);
      return;
    }
    // 单聊附件（文件消息）：合成消息的 targetId 出站为对端、入站为发送者。
    if (message.file !== null && message.targetId) {
      upsertMessage(message, message.targetId);
      return;
    }
    upsertMessage(message, null);
  }

  function applyMessageState(payload: { channelId: string; messageId: string; state: MessageState; error: AppError | null }): void {
    const prefix = `${payload.channelId.toUpperCase()}:`;
    const entries = Object.entries(messagesByConversation.value);
    let changed = false;
    const nextMap: Record<string, Message[]> = { ...messagesByConversation.value };
    for (const [conv, list] of entries) {
      if (!conv.startsWith(prefix)) continue;
      const idx = list.findIndex((m) => m.id === payload.messageId);
      if (idx < 0) continue;
      const next = [...list];
      next[idx] = { ...next[idx]!, state: payload.state };
      nextMap[conv] = next;
      changed = true;
    }
    if (changed) messagesByConversation.value = nextMap;
  }

  /** 阅后即焚到期销毁：清空正文与引用状态，保留销毁标记（tombstone）。 */
  function applyMessageBurned(payload: { channelId: string; messageId: string; peerId: string | null }): void {
    const prefix = `${payload.channelId.toUpperCase()}:`;
    const nextMap: Record<string, Message[]> = { ...messagesByConversation.value };
    let changed = false;
    for (const [conv, list] of Object.entries(messagesByConversation.value)) {
      if (!conv.startsWith(prefix)) continue;
      const idx = list.findIndex((m) => m.id === payload.messageId);
      if (idx < 0) continue;
      const next = [...list];
      next[idx] = {
        ...next[idx]!,
        text: null,
        burnState: 'burned',
        burnAt: null,
        deliveredTo: undefined,
      };
      nextMap[conv] = next;
      changed = true;
    }
    if (changed) messagesByConversation.value = nextMap;
    // 清除指向已销毁消息的回复条。
    let replyChanged = false;
    const nextReply: Record<string, string | null> = { ...replyTo.value };
    for (const [conv, id] of Object.entries(nextReply)) {
      if (id === payload.messageId) {
        nextReply[conv] = null;
        replyChanged = true;
      }
    }
    if (replyChanged) replyTo.value = nextReply;
  }

  /** 群聊发送回执：更新对应消息的已接收成员列表。 */
  function applyMessageReceipt(payload: { channelId: string; messageId: string; deliveredTo: string[] }): void {
    const prefix = `${payload.channelId.toUpperCase()}:`;
    const entries = Object.entries(messagesByConversation.value);
    let changed = false;
    const nextMap: Record<string, Message[]> = { ...messagesByConversation.value };
    for (const [conv, list] of entries) {
      if (!conv.startsWith(prefix)) continue;
      const idx = list.findIndex((m) => m.id === payload.messageId);
      if (idx < 0) continue;
      const next = [...list];
      next[idx] = { ...next[idx]!, deliveredTo: payload.deliveredTo };
      nextMap[conv] = next;
      changed = true;
    }
    if (changed) messagesByConversation.value = nextMap;
  }

  async function loadHistory(channelId: string, peerId: string | null = null, limit = 50): Promise<Message[]> {
    const conv = conversationKey(channelId, peerId);
    loading.value = { ...loading.value, [conv]: true };
    try {
      const page: MessagePage =
        peerId === null
          ? await getBridge().messages.history(channelId, null, limit)
          : await getBridge().messages.dmHistory(channelId, peerId, null, limit);
      messagesByConversation.value = { ...messagesByConversation.value, [conv]: page.items };
      cursors.value = { ...cursors.value, [conv]: page.nextCursor };
      hasMore.value = { ...hasMore.value, [conv]: page.hasMore };
      return page.items;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      loading.value = { ...loading.value, [conv]: false };
    }
  }

  async function loadMore(channelId: string, peerId: string | null = null, limit = 50): Promise<Message[]> {
    const conv = conversationKey(channelId, peerId);
    if (!hasMore.value[conv]) return [];
    const cursor = cursors.value[conv] ?? null;
    if (loading.value[conv]) return [];
    loading.value = { ...loading.value, [conv]: true };
    try {
      const page: MessagePage =
        peerId === null
          ? await getBridge().messages.history(channelId, cursor, limit)
          : await getBridge().messages.dmHistory(channelId, peerId, cursor, limit);
      const existing = messagesByConversation.value[conv] ?? [];
      const seen = new Set(existing.map((m) => m.id));
      const merged = [...page.items.filter((m) => !seen.has(m.id)), ...existing].sort((a, b) =>
        messageLocalTs(a) !== messageLocalTs(b)
          ? messageLocalTs(a) - messageLocalTs(b)
          : a.id < b.id
            ? -1
            : 1,
      );
      messagesByConversation.value = { ...messagesByConversation.value, [conv]: merged };
      cursors.value = { ...cursors.value, [conv]: page.nextCursor };
      hasMore.value = { ...hasMore.value, [conv]: page.hasMore };
      return merged;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      loading.value = { ...loading.value, [conv]: false };
    }
  }

  async function send(channelId: string, text: string, replyToId: string | null = null): Promise<Message> {
    sending.value = true;
    try {
      const msg = await getBridge().messages.send(channelId, text, replyToId);
      upsertMessage(msg, null);
      setDraft(channelId, null, '');
      setReplyTo(channelId, null, null);
      return msg;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      sending.value = false;
    }
  }

  async function sendDirect(channelId: string, peerId: string, text: string, replyToId: string | null = null): Promise<Message> {
    sending.value = true;
    try {
      const msg = await getBridge().messages.sendDirect(channelId, peerId, text, replyToId);
      upsertMessage(msg, peerId);
      setDraft(channelId, peerId, '');
      setReplyTo(channelId, peerId, null);
      return msg;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      sending.value = false;
    }
  }

  /** 群聊阅后即焚消息（ttlSec 1–30 秒，非法由 bridge 报 INTERNAL）。 */
  async function sendEphemeral(
    channelId: string,
    text: string,
    replyToId: string | null,
    ttlSec: number,
  ): Promise<Message> {
    sending.value = true;
    try {
      const msg = await getBridge().messages.sendEphemeral(channelId, text, replyToId, ttlSec);
      upsertMessage(msg, null);
      setDraft(channelId, null, '');
      setReplyTo(channelId, null, null);
      return msg;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      sending.value = false;
    }
  }

  /** 单聊阅后即焚消息。 */
  async function sendDirectEphemeral(
    channelId: string,
    peerId: string,
    text: string,
    replyToId: string | null,
    ttlSec: number,
  ): Promise<Message> {
    sending.value = true;
    try {
      const msg = await getBridge().messages.sendDirectEphemeral(channelId, peerId, text, replyToId, ttlSec);
      upsertMessage(msg, peerId);
      setDraft(channelId, peerId, '');
      setReplyTo(channelId, peerId, null);
      return msg;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      sending.value = false;
    }
  }

  async function recall(channelId: string, messageId: string): Promise<void> {
    try {
      await getBridge().messages.recall(channelId, messageId);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  /** 重发失败消息：重新调用发送接口，成功后移除旧的失败记录并展示新消息。 */
  async function retryFailedMessage(message: Message, peerId: string | null = null): Promise<Message> {
    if (!message.text) {
      throw parseAppError(new Error('文件消息需重新发送文件'));
    }
    sending.value = true;
    try {
      const bridge = getBridge();
      const ttl = message.ttlSec ?? 0;
      const sent = peerId
        ? ttl > 0
          ? await bridge.messages.sendDirectEphemeral(message.channelId, peerId, message.text, message.replyTo, ttl)
          : await bridge.messages.sendDirect(message.channelId, peerId, message.text, message.replyTo)
        : ttl > 0
          ? await bridge.messages.sendEphemeral(message.channelId, message.text, message.replyTo, ttl)
          : await bridge.messages.send(message.channelId, message.text, message.replyTo);
      try {
        await bridge.messages.deleteFailed(message.channelId, message.id);
      } catch {
        // 清理失败记录失败不阻塞新消息展示
      }
      const conv = conversationKey(message.channelId, peerId);
      const list = messagesByConversation.value[conv] ?? [];
      messagesByConversation.value = {
        ...messagesByConversation.value,
        [conv]: list.filter((m) => m.id !== message.id),
      };
      upsertMessage(sent, peerId);
      return sent;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      sending.value = false;
    }
  }

  async function markRead(channelId: string, messageId: string): Promise<void> {
    // 契约：无有效最后一条入站消息 id 时不得调用 markRead（不得传空串）。
    if (!channelId || !messageId || !messageId.trim()) return;
    try {
      await getBridge().messages.markRead(channelId, messageId);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  function clear(): void {
    messagesByConversation.value = {};
    cursors.value = {};
    hasMore.value = {};
    loading.value = {};
    drafts.value = {};
    replyTo.value = {};
    activeConversation.value = null;
  }

  return {
    messagesByConversation,
    cursors,
    hasMore,
    loading,
    drafts,
    replyTo,
    sending,
    activeConversation,
    activeMessages,
    setActiveConversation,
    setDraft,
    setReplyTo,
    upsertMessage,
    onMessageNew,
    applyMessageState,
    applyMessageReceipt,
    applyMessageBurned,
    loadHistory,
    loadMore,
    send,
    sendDirect,
    sendEphemeral,
    sendDirectEphemeral,
    recall,
    retryFailedMessage,
    markRead,
    clear,
  };
});
