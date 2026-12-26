package com.cryhub.mobile;

import android.app.NotificationManager;
import android.content.Context;
import android.media.AudioAttributes;
import android.media.AudioManager;
import android.media.Ringtone;
import android.media.RingtoneManager;
import android.media.ToneGenerator;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

/**
 * 可选的原生提示音桥（playAlert）。契约默认由
 *  - 后台：cryhub_messages 通知渠道的系统提示音；
 *  - 前台：移动端 Web Audio 合成提示音；
 * 本类仅作为 Web 层额外显式调用时的原生兜底：遵循静音/勿扰/通知音量为 0 时不响，
 * 500ms 节流，全部异常吞掉，不阻塞 JS 桥线程。
 */
final class AlertSound {
    private static final String TAG = "CryHubMobile";
    private static final long MIN_INTERVAL_MS = 500;

    private static final Object LOCK = new Object();
    private static long lastPlayedAt = 0;
    private static long playToken = 0;
    private static Ringtone activeRingtone;
    private static ToneGenerator activeTone;

    private AlertSound() {
    }

    static boolean play(Context ctx) {
        if (ctx == null) {
            return false;
        }
        final Context app = ctx.getApplicationContext() != null ? ctx.getApplicationContext() : ctx;
        try {
            if (Looper.myLooper() == Looper.getMainLooper()) {
                return playOnMain(app);
            }
            new Handler(Looper.getMainLooper()).post(() -> {
                try {
                    playOnMain(app);
                } catch (Throwable ignored) {
                    // ignore
                }
            });
            return true;
        } catch (Throwable t) {
            Log.w(TAG, "playAlert failed: " + t.getClass().getSimpleName());
            return false;
        }
    }

    private static boolean playOnMain(Context ctx) {
        try {
            AudioManager am = (AudioManager) ctx.getSystemService(Context.AUDIO_SERVICE);
            if (am == null) {
                return false;
            }
            if (am.getRingerMode() != AudioManager.RINGER_MODE_NORMAL) {
                return false;
            }
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm != null && nm.getCurrentInterruptionFilter() != NotificationManager.INTERRUPTION_FILTER_ALL) {
                return false;
            }
            if (am.getStreamVolume(AudioManager.STREAM_NOTIFICATION) <= 0) {
                return false;
            }
            long now = System.currentTimeMillis();
            synchronized (LOCK) {
                if (now - lastPlayedAt < MIN_INTERVAL_MS) {
                    return false;
                }
                lastPlayedAt = now;
                final long token = ++playToken;
                stopLocked();
                try {
                    Uri uri = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_NOTIFICATION);
                    if (uri != null) {
                        Ringtone ringtone = RingtoneManager.getRingtone(ctx, uri);
                        if (ringtone != null) {
                            ringtone.setAudioAttributes(new AudioAttributes.Builder()
                                    .setUsage(AudioAttributes.USAGE_NOTIFICATION)
                                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                                    .build());
                            ringtone.play();
                            activeRingtone = ringtone;
                            scheduleStopLocked(1500, token);
                            return true;
                        }
                    }
                } catch (Throwable ignored) {
                    // 降级到 ToneGenerator
                }
                try {
                    ToneGenerator tone = new ToneGenerator(AudioManager.STREAM_NOTIFICATION, 80);
                    tone.startTone(ToneGenerator.TONE_PROP_BEEP2, 180);
                    activeTone = tone;
                    scheduleStopLocked(500, token);
                    return true;
                } catch (Throwable t) {
                    Log.w(TAG, "playAlert tone failed: " + t.getClass().getSimpleName());
                    return false;
                }
            }
        } catch (Throwable t) {
            Log.w(TAG, "playAlert failed: " + t.getClass().getSimpleName());
            return false;
        }
    }

    private static void scheduleStopLocked(long delayMs, final long token) {
        try {
            new Handler(Looper.getMainLooper()).postDelayed(() -> {
                synchronized (LOCK) {
                    if (token == playToken) {
                        stopLocked();
                    }
                }
            }, delayMs);
        } catch (Throwable ignored) {
            // ignore
        }
    }

    private static void stopLocked() {
        try {
            if (activeRingtone != null) {
                if (activeRingtone.isPlaying()) {
                    activeRingtone.stop();
                }
                activeRingtone = null;
            }
        } catch (Throwable ignored) {
            activeRingtone = null;
        }
        try {
            if (activeTone != null) {
                activeTone.release();
                activeTone = null;
            }
        } catch (Throwable ignored) {
            activeTone = null;
        }
    }
}
