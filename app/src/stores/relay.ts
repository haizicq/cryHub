import { defineStore } from 'pinia';
import { computed, ref } from 'vue';
import { getBridge, parseAppError, type RelayState, type NetworkProfile, type NetworkProfileInput, type NetworkTestResult, type RelaySwitchResult } from '@/api';

const DEFAULT_RELAY: RelayState = {
  state: 'disconnected',
  addr: '',
  tlsFingerprint: null,
  since: 0,
  attempt: 0,
  nextRetryMs: 0,
  lastError: null,
  networkId: '',
  networkName: '',
  channelId: '',
};

export const useRelayStore = defineStore('relay', () => {
  const relayState = ref<RelayState>({ ...DEFAULT_RELAY });
  const networks = ref<NetworkProfile[]>([]);
  const activeNetworkId = ref('');
  const testing = ref(false);
  const switching = ref(false);
  const lastTest = ref<NetworkTestResult | null>(null);

  const connected = computed(() => relayState.value.state === 'active');
  const activeNetwork = computed(() => networks.value.find((n) => n.id === activeNetworkId.value) ?? null);

  function applyState(next: RelayState): void {
    relayState.value = next;
    if (next.networkId) activeNetworkId.value = next.networkId;
  }

  async function load(): Promise<void> {
    const bridge = getBridge();
    networks.value = await bridge.relay.networks();
    relayState.value = await bridge.relay.status();
    if (!activeNetworkId.value) {
      const boot = await bridge.app.bootstrap();
      activeNetworkId.value = boot.activeNetworkId || relayState.value.networkId || '';
      if (boot.networks?.length) networks.value = boot.networks;
    }
  }

  async function refreshStatus(): Promise<RelayState> {
    relayState.value = await getBridge().relay.status();
    return relayState.value;
  }

  async function upsertNetwork(input: NetworkProfileInput): Promise<NetworkProfile> {
    try {
      const res = await getBridge().relay.upsertNetwork(input);
      const idx = networks.value.findIndex((n) => n.id === res.id);
      if (idx >= 0) networks.value[idx] = res;
      else networks.value = [...networks.value, res];
      return res;
    } catch (err) {
      throw parseAppError(err);
    }
  }

  async function removeNetwork(id: string): Promise<void> {
    await getBridge().relay.removeNetwork(id);
    networks.value = networks.value.filter((n) => n.id !== id);
    if (activeNetworkId.value === id) activeNetworkId.value = '';
  }

  async function switchNetwork(id: string): Promise<RelaySwitchResult> {
    switching.value = true;
    try {
      const res = await getBridge().relay.switchNetwork(id);
      const idx = networks.value.findIndex((n) => n.id === res.network.id);
      if (idx >= 0) networks.value[idx] = res.network;
      activeNetworkId.value = res.network.id;
      applyState(res.relay);
      return res;
    } catch (err) {
      throw parseAppError(err);
    } finally {
      switching.value = false;
    }
  }

  async function testNetwork(input: NetworkProfileInput): Promise<NetworkTestResult> {
    testing.value = true;
    try {
      lastTest.value = await getBridge().relay.testNetwork(input);
      return lastTest.value;
    } catch (err) {
      const e = parseAppError(err);
      lastTest.value = { ok: false, latencyMs: 0, message: e.message, tlsFingerprint: '' };
      return lastTest.value;
    } finally {
      testing.value = false;
    }
  }

  async function reconnect(): Promise<void> {
    try {
      await getBridge().relay.reconnect();
    } catch (err) {
      throw parseAppError(err);
    }
  }

  function clear(): void {
    relayState.value = { ...DEFAULT_RELAY };
    networks.value = [];
    activeNetworkId.value = '';
    lastTest.value = null;
  }

  return {
    relayState,
    networks,
    activeNetworkId,
    testing,
    switching,
    lastTest,
    connected,
    activeNetwork,
    applyState,
    load,
    refreshStatus,
    upsertNetwork,
    removeNetwork,
    switchNetwork,
    testNetwork,
    reconnect,
    clear,
  };
});
