<script setup lang="ts">
/** 成员面板 260px（docs/06 §2、§7.4）：在线/离线分组 + 状态点 + 指纹缩写。 */
import { PanelRightClose, ShieldAlert, UserMinus } from 'lucide-vue-next';

import type { Member } from '@/bridge/types';
import { shortFingerprint } from '@/utils/format';

import IconButton from './IconButton.vue';

defineProps<{
  online: Member[];
  offline: Member[];
  isOwner: boolean;
}>();

const emit = defineEmits<{
  close: [];
  remove: [memberId: string];
}>();

const statusText: Record<Member['status'], string> = {
  online: '在线',
  away: '离开',
  offline: '离线',
};
</script>

<template>
  <aside class="panel" aria-label="成员面板">
    <header class="head">
      <span class="title">成员</span>
      <IconButton label="收起成员面板" tip="收起" @click="emit('close')">
        <PanelRightClose />
      </IconButton>
    </header>

    <div class="body">
      <section class="group">
        <h2 class="group-title">在线 {{ online.length }}</h2>
        <ul>
          <li v-for="member in online" :key="member.id">
            <div class="member" :class="{ conflict: member.trust === 'conflict' }">
              <span
                class="dot"
                :class="member.status"
                role="img"
                :aria-label="statusText[member.status]"
              />
              <span class="fp mono">{{ shortFingerprint(member.fingerprint) }}</span>
              <span class="name">{{ member.displayName }}</span>
              <span v-if="member.isSelf" class="self">(我)</span>
              <ShieldAlert
                v-if="member.trust === 'conflict'"
                class="alert"
                aria-label="公钥已变更"
              />
            </div>
          </li>
        </ul>
      </section>

      <section class="group">
        <h2 class="group-title">离线 {{ offline.length }}</h2>
        <ul>
          <li v-for="member in offline" :key="member.id">
            <div class="member" :class="{ conflict: member.trust === 'conflict' }">
              <span
                class="dot"
                :class="member.status"
                role="img"
                :aria-label="statusText[member.status]"
              />
              <span class="fp mono">{{ shortFingerprint(member.fingerprint) }}</span>
              <span class="name">{{ member.displayName }}</span>
              <ShieldAlert
                v-if="member.trust === 'conflict'"
                class="alert"
                aria-label="公钥已变更"
              />
            </div>
          </li>
        </ul>
      </section>
    </div>

    <footer v-if="isOwner" class="foot">
      <IconButton
        label="移除成员"
        tip="移除成员"
        tone="danger"
        @click="emit('remove', online.find((m) => !m.isSelf)?.id ?? '')"
      >
        <UserMinus />
      </IconButton>
      <span class="hint">移除后需轮换密钥</span>
    </footer>
  </aside>
</template>

<style scoped>
.panel {
  display: flex;
  flex-direction: column;
  width: var(--member-panel-width);
  flex: 0 0 var(--member-panel-width);
  background: var(--bg-panel);
  border-left: 1px solid var(--border-subtle);
}

.head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  height: 48px;
  padding: 0 var(--space-2) 0 var(--space-4);
  border-bottom: 1px solid var(--border-subtle);
}

.title {
  font-size: var(--fs-compact);
  font-weight: 600;
  color: var(--text-secondary);
}

.body {
  flex: 1;
  overflow-y: auto;
  padding: var(--space-2);
}

.group + .group {
  margin-top: var(--space-4);
}

.group-title {
  padding: var(--space-1) var(--space-2);
  color: var(--text-muted);
  font-size: var(--fs-badge);
  letter-spacing: 0.3px;
}

.member {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: 36px;
  padding: 0 var(--space-2);
  border-radius: var(--radius-control);
}

.member:hover {
  background: var(--hover);
}

.member.conflict {
  background: var(--danger-soft);
}

.dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  flex: 0 0 auto;
}

.dot.online {
  background: var(--success);
}

.dot.away {
  background: var(--warning);
}

.dot.offline {
  background: var(--text-muted);
}

.fp {
  color: var(--text-muted);
}

.name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--fs-compact);
}

.self {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

.alert {
  width: 14px;
  height: 14px;
  stroke-width: var(--icon-stroke);
  color: var(--danger);
}

.foot {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-top: 1px solid var(--border-subtle);
}

.hint {
  color: var(--text-muted);
  font-size: var(--fs-badge);
}

@media (max-width: 1279px) {
  .panel {
    position: absolute;
    right: 0;
    top: var(--titlebar-height);
    bottom: 0;
    z-index: var(--z-panel);
    box-shadow: var(--shadow-panel);
  }
}
</style>
