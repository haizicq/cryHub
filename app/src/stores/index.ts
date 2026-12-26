/**
 * Pinia stores 统一出口 + 事件总线接线。
 * App.vue onLaunch 调用 setupStoreListeners()；页面只通过 store 操作。
 */
import type { CryHubBridge } from '@/api';
import { getBridge } from '@/api';
import { useToastStore } from './toast';
import { useVaultStore } from './vault';
import { useSettingsStore } from './settings';
import { useRelayStore } from './relay';
import { useChannelStore } from './channels';
import { useChatStore, conversationKey } from './chat';
import { useTransferStore } from './transfers';
import { usePersonalStore } from './personal';
import { usePreviewStore } from './preview';
import { useSearchStore } from './search';
import { useUpdateStore } from './update';
import { useFailedStore } from './failed';
import { useThemeStore } from './theme';
import { useNotifyStore } from './notify';

export * from './toast';
export * from './vault';
export * from './settings';
export * from './relay';
export * from './channels';
export * from './chat';
export * from './transfers';
export * from './personal';
export * from './preview';
export * from './search';
export * from './update';
export * from './failed';
export * from './theme';
export * from './notify';

let teardown: (() => void) | null = null;
let wiredBridge: CryHubBridge | null = null;
const receiptReminded = new Set<string>();

/** 把核心事件总线接到 Pinia stores（重复调用幂等；可传 bridge 覆盖）。 */
export function setupStoreListeners(bridge: CryHubBridge = getBridge()): () => void {
  if (wiredBridge === bridge && teardown) return teardown;
  teardown?.();

  const toast = useToastStore();
  const vault = useVaultStore();
  const settings = useSettingsStore();
  const relay = useRelayStore();
  const channels = useChannelStore();
  const chat = useChatStore();
  const transfers = useTransferStore();
  const personal = usePersonalStore();
  const preview = usePreviewStore();
  const search = useSearchStore();
  const update = useUpdateStore();
  const failed = useFailedStore();
  const theme = useThemeStore();
  const notify = useNotifyStore();
  theme.init();
  notify.attach();

  const offs: Array<() => void> = [];
  const bus = bridge.events;

  offs.push(
    bus.on('vault:state', (state) => {
      const wasUnlocked = vault.state === 'unlocked';
      vault.applyState(state);
      if (state.state === 'unlocked') {
        void settings.load();
        void relay.load().catch(() => undefined);
        void channels.load().catch(() => undefined);
        void failed.load();
      } else {
        receiptReminded.clear();
        // 锁定/切换空间/未初始化：清空所有内存敏感状态。
        channels.clear();
        chat.clear();
        transfers.clear();
        personal.clear();
        preview.clear();
        search.clear();
        relay.clear();
        failed.clear();
        void settings.onLocked();
        if (wasUnlocked) update.reset();
      }
      notify.onVaultState(state.state);
    }),
  );

  offs.push(
    bus.on('channel:update', (ch) => {
      channels.upsertChannel(ch);
      notify.onChannelUpdate(ch);
    }),
  );
  offs.push(bus.on('channel:removed', ({ channelId, reason }) => channels.removeChannel(channelId, reason)));
  offs.push(bus.on('member:presence', (p) => channels.applyPresence(p)));
  offs.push(bus.on('sas:state', (sas) => channels.applySas(sas)));
  offs.push(
    bus.on('message:new', (msg) => {
      chat.onMessageNew(msg);
      notify.onMessageNew(msg);
    }),
  );
  offs.push(
    bus.on('message:state', (p) => {
      chat.applyMessageState(p);
      if (p.state === 'failed') void failed.load();
    }),
  );
  offs.push(bus.on('message:burned', (p) => chat.applyMessageBurned(p)));
  offs.push(
    bus.on('message:receipt', (p) => {
      chat.applyMessageReceipt(p);
      const conv = conversationKey(p.channelId, null);
      const msg = chat.messagesByConversation[conv]?.find((m) => m.id === p.messageId);
      if (!msg || !msg.mine || msg.kind !== 1) return;
      if (receiptReminded.has(p.messageId)) return;
      const delivered = new Set(p.deliveredTo.map((id) => id.toLowerCase()));
      const others = (channels.membersByChannel[p.channelId.toUpperCase()] ?? []).filter((m) => !m.isSelf);
      const missing = others.filter((m) => !delivered.has(m.id.toLowerCase()));
      if (missing.length > 0) {
        receiptReminded.add(p.messageId);
        toast.info(`消息已发出，但有 ${missing.length} 位成员未在线接收`);
      }
    }),
  );
  offs.push(bus.on('transfer:progress', (t) => transfers.upsertTransfer(t)));
  offs.push(bus.on('transfer:state', (t) => transfers.upsertTransfer(t)));
  offs.push(bus.on('relay:state', (state) => relay.applyState(state)));
  offs.push(bus.on('update:progress', (p) => update.applyProgress(p)));
  offs.push(
    bus.on('error:toast', (err) => {
      toast.pushError(err);
    }),
  );
  offs.push(bus.on('notify:show', (request) => notify.onNotifyShow(request)));

  wiredBridge = bridge;
  teardown = () => {
    for (const off of offs) off();
    offs.length = 0;
    notify.detach();
    if (wiredBridge === bridge) {
      wiredBridge = null;
      teardown = null;
    }
  };
  return teardown;
}
