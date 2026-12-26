/**
 * 新消息提示音：纯 Web Audio 实时合成，不引入任何外部音频资源或依赖。
 * 内置 5 种提示音供设置界面切换；只在 unlocked 且通知总开关开启、非静音、当前会话不可见时由 session 层调用。
 */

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

/** 各内置提示音的音符序列（与移动端 Web Audio / Android 原生 raw 音色保持一致）。 */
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

type AudioContextCtor = typeof AudioContext;

let audioCtx: AudioContext | null = null;

function getAudioContext(): AudioContext | null {
  if (typeof window === 'undefined') return null;
  const w = window as Window & { webkitAudioContext?: AudioContextCtor };
  const Ctor: AudioContextCtor | undefined = window.AudioContext ?? w.webkitAudioContext;
  if (!Ctor) return null;
  try {
    if (audioCtx === null) audioCtx = new Ctor();
    return audioCtx;
  } catch {
    return null;
  }
}

/** 首次用户手势时调用，解除浏览器/WebView 的自动播放限制（失败静默）。 */
export function unlockNotificationSound(): void {
  const ctx = getAudioContext();
  if (ctx === null) return;
  try {
    if (ctx.state === 'suspended') void ctx.resume().catch(() => undefined);
  } catch {
    // 忽略：无法恢复时后续播放静默失败
  }
}

/** 播放一次内置提示音（不节流；试听用）。 */
export function playNotificationSound(soundId: NotificationSoundId = 'chime'): void {
  const ctx = getAudioContext();
  if (ctx === null) return;
  const pattern = SOUND_PATTERNS[normalizeNotificationSound(soundId)];
  try {
    if (ctx.state === 'suspended') void ctx.resume().catch(() => undefined);
    const now = ctx.currentTime;
    const master = ctx.createGain();
    master.gain.setValueAtTime(0.5, now);
    master.connect(ctx.destination);

    for (const tone of pattern) {
      const start = now + tone.at;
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
  } catch {
    // 音频不可用时静默降级，不影响消息与未读
  }
}
