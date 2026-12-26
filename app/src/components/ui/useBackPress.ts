import { onBackPress, onHide, onShow, onUnload } from '@dcloudio/uni-app';

let activeBackHandler: (() => boolean) | null = null;

export function pageStackDepth(): number {
  try {
    return ((globalThis as unknown as { getCurrentPages?: () => unknown[] }).getCurrentPages?.() ?? []).length;
  } catch {
    return 1;
  }
}

/**
 * 侧滑/返回：有上一层则返回上一层；已处于顶层（如 Tab 根页）则回到指定页面（默认聊天主界面）。
 */
export function navigateBackOr(fallback = '/pages/chat/index'): void {
  if (pageStackDepth() > 1) {
    uni.navigateBack({ delta: 1 });
    return;
  }
  uni.reLaunch({ url: fallback });
}

/**
 * 物理返回键 / 返回手势拦截：handler 返回 true 表示已消费（如关闭弹层），
 * 返回 false 则交由 uni-app 执行默认页面返回。
 * 同时登记为 Android WebView 壳的同步返回处理器（window.__cryhubBack）。
 */
export function useBackPress(handler: () => boolean): void {
  onBackPress(() => handler());
  onShow(() => {
    activeBackHandler = handler;
  });
  onHide(() => {
    if (activeBackHandler === handler) activeBackHandler = null;
  });
  onUnload(() => {
    if (activeBackHandler === handler) activeBackHandler = null;
  });
}

/** 安装给 Android 原生壳调用的返回分发入口：handled / exit / native。 */
export function installNativeBackBridge(): void {
  if (typeof window === 'undefined') return;
  (window as unknown as { __cryhubBack?: () => string }).__cryhubBack = (): string => {
    const handler = activeBackHandler;
    if (handler) {
      try {
        if (handler()) return 'handled';
      } catch {
        // 忽略处理器异常，退回默认策略
      }
    }
    if (pageStackDepth() > 1) {
      uni.navigateBack({ delta: 1 });
      return 'handled';
    }
    // 有处理器但返回 false（聊天主界面顶层）：允许退出；无处理器时交回原生默认处理。
    return handler ? 'exit' : 'native';
  };
}
