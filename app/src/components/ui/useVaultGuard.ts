import { onShow } from '@dcloudio/uni-app';
import { watch } from 'vue';
import { useVaultStore } from '@/stores';

/**
 * 受保护页面守卫：onShow 时校验保险库已解锁，未解锁/未初始化时回到启动页；
 * 运行中若发生锁定（自动锁定、手动锁定、切换空间），立即重新启动到启动页。
 */
export function useVaultGuard(redirect = '/pages/launch/index'): void {
  const vault = useVaultStore();
  let checking = false;

  const ensureUnlocked = async (): Promise<void> => {
    if (checking) return;
    checking = true;
    try {
      const st = await vault.init();
      if ((st.state !== 'unlocked' && st.state !== 'unlocking') || vault.softLocked) {
        uni.reLaunch({ url: redirect });
      }
    } catch {
      // 页面自身会通过空态展示问题
    } finally {
      checking = false;
    }
  };

  onShow(() => {
    void ensureUnlocked();
  });

  watch(
    () => [vault.state, vault.softLocked] as const,
    ([state, softLocked]) => {
      if (state === 'locked' || state === 'uninitialized' || state === 'error' || softLocked) {
        uni.reLaunch({ url: redirect });
      }
    },
  );
}
