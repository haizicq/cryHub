/**
 * 移动端 Web 提示音：Web Audio API 实时合成内置提示音（无外部音频文件）。
 * 内置 5 种提示音供设置界面切换；自动播放策略阻止或环境不支持时静默降级，绝不抛错。
 *
 * 节流算法（契约 §2.2）：
 * - 500ms 内的连续消息合并为一次（不重复响）；
 * - 全局 1 秒内最多响 1 次：落在 500ms~1s 窗口内的请求延后到 1s 边界播放，期间再来的请求合并。
 */

const MERGE_WINDOW_MS = 500;
const MIN_INTERVAL_MS = 1000;
const MASTER_GAIN = 0.5;

export type NotificationSoundId = 'chime' | 'ding' | 'pop' | 'soft' | 'marimba' | 'ascend' | 'bell' | 'spark';

export const NOTIFICATION_SOUND_IDS: readonly NotificationSoundId[] = [
  'chime',
  'ding',
  'pop',
  'soft',
  'marimba',
  'ascend',
  'bell',
  'spark',
];

export function normalizeNotificationSound(raw: unknown): NotificationSoundId {
  return typeof raw === 'string' && (NOTIFICATION_SOUND_IDS as readonly string[]).includes(raw)
    ? (raw as NotificationSoundId)
    : 'chime';
}

interface ToneSpec {
  freq: number;
  at: number;
  dur: number;
  type?: OscillatorType;
  gain?: number;
}

/** 各内置提示音的音符序列（与 PC 端 Web Audio / Android 原生 raw 音色保持一致）。 */
const SOUND_PATTERNS: Record<NotificationSoundId, ToneSpec[]> = {
  chime: [
    { freq: 783.99, at: 0, dur: 0.12 },
    { freq: 1046.5, at: 0.14, dur: 0.18 },
  ],
  ding: [
    { freq: 1318.51, at: 0, dur: 0.3, type: 'triangle', gain: 0.9 },
    { freq: 1760, at: 0.02, dur: 0.2, type: 'sine', gain: 0.45 },
  ],
  pop: [
    { freq: 520, at: 0, dur: 0.09, type: 'sine' },
    { freq: 780, at: 0.06, dur: 0.1, type: 'sine', gain: 0.8 },
  ],
  soft: [
    { freq: 523.25, at: 0, dur: 0.3, type: 'triangle', gain: 0.75 },
    { freq: 659.25, at: 0.13, dur: 0.3, type: 'sine', gain: 0.55 },
  ],
  marimba: [
    { freq: 659.25, at: 0, dur: 0.16, type: 'triangle' },
    { freq: 987.77, at: 0.09, dur: 0.22, type: 'triangle', gain: 0.8 },
  ],
  // 以下为四音旋律提示音（时长约 0.9~1.1s，便于消息及时引起注意）
  ascend: [
    { freq: 523.25, at: 0, dur: 0.22, type: 'sine', gain: 0.8 },
    { freq: 659.25, at: 0.2, dur: 0.22, type: 'sine', gain: 0.85 },
    { freq: 783.99, at: 0.4, dur: 0.22, type: 'sine', gain: 0.9 },
    { freq: 1046.5, at: 0.62, dur: 0.32, type: 'sine', gain: 1 },
  ],
  bell: [
    { freq: 659.25, at: 0, dur: 0.26, type: 'triangle', gain: 0.8 },
    { freq: 783.99, at: 0.22, dur: 0.26, type: 'triangle', gain: 0.85 },
    { freq: 987.77, at: 0.44, dur: 0.26, type: 'triangle', gain: 0.9 },
    { freq: 1318.51, at: 0.68, dur: 0.4, type: 'triangle', gain: 1 },
  ],
  spark: [
    { freq: 1318.51, at: 0, dur: 0.18, type: 'triangle', gain: 0.85 },
    { freq: 987.77, at: 0.18, dur: 0.18, type: 'triangle', gain: 0.8 },
    { freq: 783.99, at: 0.36, dur: 0.18, type: 'triangle', gain: 0.8 },
    { freq: 1046.5, at: 0.56, dur: 0.34, type: 'sine', gain: 0.95 },
  ],
};

export interface NotifySoundDeps {
  now(): number;
  schedule(fn: () => void, delayMs: number): unknown;
  cancel(handle: unknown): void;
  playTone(soundId: NotificationSoundId): boolean;
}

export interface NotifySoundController {
  /** 请求播放一次提示音；返回是否被接受（立即播放或已排入合并窗口）。 */
  play(soundId?: NotificationSoundId): boolean;
  /** 手势后尝试解锁/恢复 AudioContext。 */
  unlock(): void;
  reset(): void;
  readonly lastPlayedAt: number;
}

export function createNotifySound(deps: NotifySoundDeps): NotifySoundController {
  let lastPlayedAt = Number.NEGATIVE_INFINITY;
  let pending: unknown = null;
  let pendingSound: NotificationSoundId = 'chime';

  function execute(soundId: NotificationSoundId): boolean {
    pending = null;
    lastPlayedAt = deps.now();
    try {
      return !!deps.playTone(soundId);
    } catch {
      return false;
    }
  }

  function play(soundId: NotificationSoundId = 'chime'): boolean {
    const id = normalizeNotificationSound(soundId);
    const now = deps.now();
    const since = now - lastPlayedAt;
    if (since < MERGE_WINDOW_MS) return false;
    if (since < MIN_INTERVAL_MS) {
      if (pending !== null) return false;
      pendingSound = id;
      const delay = Math.max(0, MIN_INTERVAL_MS - since);
      try {
        pending = deps.schedule(() => {
          pending = null;
          execute(pendingSound);
        }, delay);
      } catch {
        pending = null;
        return false;
      }
      return pending !== null;
    }
    return execute(id);
  }

  function reset(): void {
    if (pending !== null) {
      try {
        deps.cancel(pending);
      } catch {
        // ignore
      }
      pending = null;
    }
    lastPlayedAt = Number.NEGATIVE_INFINITY;
  }

  function unlock(): void {
    try {
      unlockAudioContext();
    } catch {
      // ignore
    }
  }

  return {
    play,
    unlock,
    reset,
    get lastPlayedAt() {
      return lastPlayedAt;
    },
  };
}

type AudioContextCtor = new () => AudioContext;

let sharedAudioContext: AudioContext | null = null;
let gestureListenersInstalled = false;

function audioContextCtor(): AudioContextCtor | null {
  if (typeof window === 'undefined') return null;
  const w = window as unknown as {
    AudioContext?: AudioContextCtor;
    webkitAudioContext?: AudioContextCtor;
  };
  return w.AudioContext ?? w.webkitAudioContext ?? null;
}

function ensureAudioContext(): AudioContext | null {
  if (sharedAudioContext) {
    if (sharedAudioContext.state === 'suspended' && typeof sharedAudioContext.resume === 'function') {
      try {
        void sharedAudioContext.resume().catch(() => undefined);
      } catch {
        // ignore
      }
    }
    return sharedAudioContext;
  }
  const Ctor = audioContextCtor();
  if (!Ctor) return null;
  try {
    sharedAudioContext = new Ctor();
    if (sharedAudioContext.state === 'suspended' && typeof sharedAudioContext.resume === 'function') {
      void sharedAudioContext.resume().catch(() => undefined);
    }
    return sharedAudioContext;
  } catch {
    return null;
  }
}

function unlockAudioContext(): void {
  const ctx = ensureAudioContext();
  if (ctx && ctx.state === 'suspended' && typeof ctx.resume === 'function') {
    try {
      void ctx.resume().catch(() => undefined);
    } catch {
      // ignore
    }
  }
}

function playToneViaWebAudio(soundId: NotificationSoundId = 'chime'): boolean {
  try {
    const ctx = ensureAudioContext();
    if (!ctx) return false;
    const pattern = SOUND_PATTERNS[normalizeNotificationSound(soundId)];
    const t0 = ctx.currentTime;
    const master = ctx.createGain();
    master.gain.setValueAtTime(MASTER_GAIN, t0);
    master.connect(ctx.destination);
    for (const tone of pattern) {
      const start = t0 + tone.at;
      const end = start + tone.dur;
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = tone.type ?? 'sine';
      osc.frequency.setValueAtTime(tone.freq, start);
      gain.gain.setValueAtTime(0.0001, start);
      gain.gain.exponentialRampToValueAtTime(tone.gain ?? 1, start + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.0001, end);
      osc.connect(gain);
      gain.connect(master);
      osc.start(start);
      osc.stop(end + 0.02);
    }
    return true;
  } catch {
    return false;
  }
}

const defaultSound = createNotifySound({
  now: () => Date.now(),
  schedule: (fn, delayMs) => setTimeout(fn, delayMs),
  cancel: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
  playTone: (soundId) => playToneViaWebAudio(soundId),
});

/** 播放新消息提示音（自动节流；失败静默降级）。 */
export function playNotifySound(soundId: NotificationSoundId = 'chime'): boolean {
  return defaultSound.play(soundId);
}

/** 设置页试听：绕过节流直接播放一次指定内置提示音。 */
export function previewNotifySound(soundId: NotificationSoundId): boolean {
  return playToneViaWebAudio(soundId);
}

/** 测试用：重置共享提示音节流状态。 */
export function resetNotifySound(): void {
  defaultSound.reset();
}

/** 在首次用户手势后创建/恢复 AudioContext（兼容自动播放策略）。 */
export function primeNotifySoundOnGesture(): void {
  if (gestureListenersInstalled || typeof window === 'undefined' || typeof window.addEventListener !== 'function') return;
  gestureListenersInstalled = true;
  const onGesture = (): void => {
    try {
      unlockAudioContext();
    } catch {
      // ignore
    }
  };
  try {
    window.addEventListener('pointerdown', onGesture, { once: true, passive: true });
    window.addEventListener('keydown', onGesture, { once: true });
  } catch {
    // ignore
  }
}
