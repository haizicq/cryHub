<script setup lang="ts">
import { ref } from 'vue';
import { useFailedStore } from '@/stores';
import AppModal from './ui/AppModal.vue';
import UiIcon from './ui/UiIcon.vue';
import { formatDateTime, uiLabel } from './ui/labels';

const failed = useFailedStore();
const visible = ref(false);

function open(): void {
  visible.value = true;
  void failed.load();
}
</script>

<template>
  <view class="failed-bell icon-btn" role="button" :aria-label="uiLabel('发送失败的消息', 'Failed messages')" :title="uiLabel('发送失败的消息', 'Failed messages')" @tap="open">
    <UiIcon name="bell" :size="20" />
    <text v-if="failed.count > 0" class="failed-bell__badge">{{ failed.count > 99 ? '99+' : failed.count }}</text>
  </view>

  <Teleport to="body">
  <AppModal :visible="visible" :title="`${uiLabel('发送失败', 'Failed')} (${failed.count})`" @close="visible = false">
    <view class="failed-list">
      <view v-if="failed.items.length > 0" class="failed-toolbar">
        <view class="btn btn--xs btn--ghost" role="button" :aria-label="uiLabel('一键清理', 'Clear all')" @tap="failed.clearAll()">
          <UiIcon name="trash" :size="13" />
          <text>{{ uiLabel('一键清理', 'Clear all') }}</text>
        </view>
      </view>
      <view v-if="failed.items.length === 0" class="failed-empty">
        <text>{{ uiLabel('暂无失败消息', 'No failed messages') }}</text>
      </view>
      <view v-for="item in failed.items" :key="item.id" class="failed-item">
        <view class="failed-item__top">
          <text class="failed-item__channel">{{ item.channelName }}</text>
          <text class="tag tag--muted">{{ item.conversation === 'direct' ? uiLabel('单聊', 'Direct') : uiLabel('群聊', 'Group') }}</text>
          <text v-if="item.peerName" class="failed-item__peer">{{ item.peerName }}</text>
          <view
            class="failed-item__remove icon-btn"
            role="button"
            :aria-label="uiLabel('清理', 'Clear')"
            :title="uiLabel('清理', 'Clear')"
            @tap="failed.removeItem(item.channelId, item.id)"
          >
            <UiIcon name="trash" :size="14" />
          </view>
        </view>
        <text class="failed-item__text">{{ item.text !== null ? item.text : uiLabel('[文件]', '[File]') }}</text>
        <view class="failed-item__bottom">
          <text class="failed-item__time">{{ formatDateTime(item.ts) }}</text>
          <text class="failed-item__reason">{{ item.reason }}</text>
        </view>
      </view>
    </view>
  </AppModal>
  </Teleport>
</template>
