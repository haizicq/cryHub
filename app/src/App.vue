<script setup lang="ts">
import { onLaunch } from '@dcloudio/uni-app';
import { setupStoreListeners, useNotifyStore, useSettingsStore, useThemeStore, useVaultStore } from '@/stores';
import { setLocale } from '@/i18n';
import { installNativeBackBridge } from '@/components/ui/useBackPress';

installNativeBackBridge();

// 首屏即应用主题（setup 阶段同步执行，早于页面渲染）：读取本地持久化并写入 <html data-theme>。
const theme = useThemeStore();
theme.init();

onLaunch(async () => {
  theme.init();
  setupStoreListeners();
  try {
    const vault = useVaultStore();
    const state = await vault.init();
    const settings = useSettingsStore();
    const lang = await getLanguageSafe();
    setLocale(lang);
    if (state.state === 'unlocked') {
      await settings.load();
    }
    // 冷启动通知点击路由：解锁态跳转对应会话；锁定/未初始化态读取后丢弃（一次性 payload）。
    useNotifyStore().consumePendingIntent();
  } catch {
    // 首屏异常由页面展示具体错误
  }
});

async function getLanguageSafe(): Promise<'zh-CN' | 'en'> {
  try {
    const settings = useSettingsStore();
    if (settings.language) return settings.language;
  } catch {
    // ignore
  }
  return 'zh-CN';
}
</script>

<style>
/* 全局基础样式由 src/styles/ 与页面负责；此处仅确保根节点撑满视口。 */
page {
  width: 100%;
  min-height: 100%;
}
</style>
