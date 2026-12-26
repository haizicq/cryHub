import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import {
  getBridge,
  parseAppError,
  type Attachment,
  type GlobalAttachment,
  type PickedFile,
  type Transfer,
  type UploadFileInput,
} from '@/api';

export interface PendingAttachment {
  path: string;
  name: string;
  size: number;
  mime: string | null;
  bytes: Uint8Array;
}

export const useTransferStore = defineStore('transfers', () => {
  const transfersByChannel = ref<Record<string, Transfer[]>>({});
  const attachmentsByChannel = ref<Record<string, Attachment[]>>({});
  const allAttachments = ref<GlobalAttachment[]>([]);
  const pendingAttachments = ref<PendingAttachment[]>([]);
  const loading = ref(false);
  const uploading = ref(false);
  const forwarding = ref(false);

  const pendingTotalSize = computed(() => pendingAttachments.value.reduce((a, b) => a + b.size, 0));

  function upsertTransfer(t: Transfer): void {
    const ch = t.channelId.toUpperCase();
    const list = transfersByChannel.value[ch] ?? [];
    const idx = list.findIndex((x) => x.id === t.id);
    if (idx >= 0) {
      const next = [...list];
      next[idx] = t;
      transfersByChannel.value = { ...transfersByChannel.value, [ch]: next };
    } else {
      transfersByChannel.value = { ...transfersByChannel.value, [ch]: [t, ...list] };
    }
    // 同步附件列表中的状态/进度
    const atts = attachmentsByChannel.value[ch];
    if (atts) {
      let changed = false;
      const nextAtts = atts.map((a) => {
        if (a.id !== t.id) return a;
        changed = true;
        return { ...a, state: t.state, file: t.file };
      });
      if (changed) attachmentsByChannel.value = { ...attachmentsByChannel.value, [ch]: nextAtts };
    }
    if (allAttachments.value.some((a) => a.id === t.id)) {
      allAttachments.value = allAttachments.value.map((a) =>
        a.id === t.id ? { ...a, state: t.state, file: t.file } : a,
      );
    }
  }

  async function load(channelId: string): Promise<Transfer[]> {
    const ch = channelId.toUpperCase();
    loading.value = true;
    try {
      const list = await getBridge().transfers.list(ch);
      transfersByChannel.value = { ...transfersByChannel.value, [ch]: list };
      return list;
    } finally {
      loading.value = false;
    }
  }

  async function loadAttachments(channelId: string, peerId: string | null = null): Promise<Attachment[]> {
    try {
      const list = await getBridge().transfers.attachments(channelId, peerId);
      attachmentsByChannel.value = { ...attachmentsByChannel.value, [channelId.toUpperCase()]: list };
      return list;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function loadAllAttachments(): Promise<GlobalAttachment[]> {
    try {
      allAttachments.value = await getBridge().transfers.allAttachments();
      return allAttachments.value;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  /** 选择文件并放入待发附件区（读取为内存字节，不落明文）。 */
  async function pickFiles(): Promise<PendingAttachment[]> {
    let picked: PickedFile[] = [];
    try {
      picked = await getBridge().system.pickFiles();
    } catch (err) {
      throw parseAppError(err);
    }
    const added: PendingAttachment[] = [];
    for (const f of picked) {
      if (!f.bytes) continue;
      const item: PendingAttachment = {
        path: f.path,
        name: f.name,
        size: f.size || f.bytes.length,
        mime: f.mime ?? null,
        bytes: f.bytes,
      };
      added.push(item);
    }
    pendingAttachments.value = [...pendingAttachments.value, ...added];
    return added;
  }

  function addPendingFiles(files: UploadFileInput[]): PendingAttachment[] {
    const added: PendingAttachment[] = files.map((f, idx) => ({
      path: `memory:${Date.now()}:${idx}:${f.name}`,
      name: f.name,
      size: f.bytes.length,
      mime: f.mime ?? null,
      bytes: f.bytes,
    }));
    pendingAttachments.value = [...pendingAttachments.value, ...added];
    return added;
  }

  function removePending(path: string): void {
    pendingAttachments.value = pendingAttachments.value.filter((p) => p.path !== path);
  }

  function clearPending(): void {
    pendingAttachments.value = [];
  }

  /** 发送待发附件（群聊 peerId=null；单聊传 peerId）。 */
  async function sendPending(channelId: string, peerId: string | null = null): Promise<Transfer[]> {
    if (pendingAttachments.value.length === 0) return [];
    uploading.value = true;
    try {
      const files: UploadFileInput[] = pendingAttachments.value.map((p) => ({
        name: p.name,
        mime: p.mime,
        bytes: p.bytes,
      }));
      const list = await getBridge().transfers.sendUploads(channelId, files, peerId);
      const ch = channelId.toUpperCase();
      const existing = transfersByChannel.value[ch] ?? [];
      // 发送期间可能已收到 transfer:progress/state 事件（可能已推进到完成）；
      // 仅在未存在时插入初始快照，避免旧 0% 快照覆盖实时进度。
      const known = new Set(existing.map((x) => x.id));
      transfersByChannel.value = {
        ...transfersByChannel.value,
        [ch]: [...list.filter((x) => !known.has(x.id)), ...existing],
      };
      pendingAttachments.value = [];
      return list;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      uploading.value = false;
    }
  }

  async function sendUploads(channelId: string, files: UploadFileInput[], peerId: string | null = null): Promise<Transfer[]> {
    uploading.value = true;
    try {
      const list = await getBridge().transfers.sendUploads(channelId, files, peerId);
      const ch = channelId.toUpperCase();
      const existing = transfersByChannel.value[ch] ?? [];
      const known = new Set(existing.map((x) => x.id));
      transfersByChannel.value = {
        ...transfersByChannel.value,
        [ch]: [...list.filter((x) => !known.has(x.id)), ...existing],
      };
      return list;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      uploading.value = false;
    }
  }

  async function accept(transferId: string): Promise<void> {
    try {
      await getBridge().transfers.accept(transferId);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function reject(transferId: string): Promise<void> {
    try {
      await getBridge().transfers.reject(transferId);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function cancel(transferId: string): Promise<void> {
    try {
      await getBridge().transfers.cancel(transferId);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function saveAs(transferId: string, destPath = ''): Promise<string> {
    try {
      return await getBridge().transfers.saveAs(transferId, destPath);
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function forward(transferId: string, targetChannelId: string, targetPeerId: string | null = null): Promise<Transfer> {
    forwarding.value = true;
    try {
      const t = await getBridge().transfers.forward(transferId, targetChannelId, targetPeerId);
      upsertTransfer(t);
      return t;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      forwarding.value = false;
    }
  }

  function clear(): void {
    transfersByChannel.value = {};
    attachmentsByChannel.value = {};
    allAttachments.value = [];
    pendingAttachments.value = [];
  }

  return {
    transfersByChannel,
    attachmentsByChannel,
    allAttachments,
    pendingAttachments,
    loading,
    uploading,
    forwarding,
    pendingTotalSize,
    upsertTransfer,
    load,
    loadAttachments,
    loadAllAttachments,
    pickFiles,
    addPendingFiles,
    removePending,
    clearPending,
    sendPending,
    sendUploads,
    accept,
    reject,
    cancel,
    saveAs,
    forward,
    clear,
  };
});
