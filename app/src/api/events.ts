/** 进程内事件总线（事件名/payload 与 EventMap 一致；on 返回取消订阅函数）。 */
import type { EventBus, EventMap } from './types';

type Handler<K extends keyof EventMap> = (payload: EventMap[K]) => void;

export class InMemoryEventBus implements EventBus {
  private readonly listeners = new Map<keyof EventMap, Set<(payload: unknown) => void>>();

  on<K extends keyof EventMap>(name: K, handler: Handler<K>): () => void {
    let set = this.listeners.get(name);
    if (!set) {
      set = new Set();
      this.listeners.set(name, set);
    }
    set.add(handler as (payload: unknown) => void);
    return () => this.off(name, handler);
  }

  once<K extends keyof EventMap>(name: K, handler: Handler<K>): () => void {
    const wrapper: Handler<K> = (payload) => {
      this.off(name, wrapper);
      handler(payload);
    };
    return this.on(name, wrapper);
  }

  off<K extends keyof EventMap>(name: K, handler: Handler<K>): void {
    const set = this.listeners.get(name);
    if (!set) return;
    set.delete(handler as (payload: unknown) => void);
    if (set.size === 0) this.listeners.delete(name);
  }

  /** 触发事件（内部/测试使用）；监听器异常不影响其他订阅者。 */
  emit<K extends keyof EventMap>(name: K, payload: EventMap[K]): void {
    const set = this.listeners.get(name);
    if (!set) return;
    for (const handler of Array.from(set)) {
      try {
        handler(payload);
      } catch {
        // 忽略订阅者异常
      }
    }
  }

  /** 清空全部监听（锁定/切换 bridge 时避免旧会话残留）。 */
  clear(): void {
    this.listeners.clear();
  }
}
