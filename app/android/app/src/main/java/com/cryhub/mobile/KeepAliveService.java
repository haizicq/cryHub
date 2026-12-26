package com.cryhub.mobile;

import android.annotation.SuppressLint;
import android.app.Notification;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.IBinder;
import android.os.PowerManager;
import android.util.Log;

/**
 * 前台常驻服务（KeepAliveService）。
 *
 * - 仅负责保活与常驻通知（不处理任何消息内容/加密）；
 * - Android 14+ 使用 foregroundServiceType=dataSync（清单已声明并配套权限）；
 * - START_STICKY；创建后立即 startForeground，满足 startForegroundService 5 秒约束；
 * - 持有 PARTIAL_WAKE_LOCK（tag: CryHub:keepalive）以尽量保证息屏时 WebView 心跳/收消息，
 *   onDestroy 时释放；
 * - 任务被移除（onTaskRemoved）时停止自身。
 */
public class KeepAliveService extends Service {
    private static final String TAG = "CryHubMobile";
    public static final String ACTION_STOP = "com.cryhub.mobile.action.STOP_KEEPALIVE";

    public interface StateListener {
        void onRunningChanged(boolean running);
    }

    private static volatile boolean sRunning = false;
    private static volatile StateListener sListener = null;

    private PowerManager.WakeLock wakeLock;

    public static boolean isRunning() {
        return sRunning;
    }

    public static void setStateListener(StateListener listener) {
        sListener = listener;
    }

    private static void notifyState(boolean running) {
        StateListener listener = sListener;
        if (listener != null) {
            try {
                listener.onRunningChanged(running);
            } catch (Throwable ignored) {
                // ignore listener failure
            }
        }
    }

    @Override
    public void onCreate() {
        super.onCreate();
        CryHubNotifications.ensureChannels(this);
        boolean started = false;
        try {
            Notification notification = CryHubNotifications.buildKeepAliveNotification(this);
            if (Build.VERSION.SDK_INT >= 29) {
                startForeground(CryHubNotifications.NOTIFICATION_ID_KEEPALIVE, notification,
                        ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
            } else {
                startForeground(CryHubNotifications.NOTIFICATION_ID_KEEPALIVE, notification);
            }
            started = true;
        } catch (Throwable t) {
            Log.w(TAG, "startForeground failed: " + t.getClass().getSimpleName());
        }
        if (!started) {
            sRunning = false;
            try {
                stopSelf();
            } catch (Throwable ignored) {
                // ignore
            }
            return;
        }
        sRunning = true;
        acquireWakeLock();
        notifyState(true);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP.equals(intent.getAction())) {
            stopSelf();
            return START_NOT_STICKY;
        }
        if (!sRunning) {
            stopSelf();
            return START_NOT_STICKY;
        }
        return START_STICKY;
    }

    @Override
    public void onTaskRemoved(Intent rootIntent) {
        super.onTaskRemoved(rootIntent);
        try {
            stopSelf();
        } catch (Throwable ignored) {
            // ignore
        }
    }

    @Override
    public void onDestroy() {
        boolean wasRunning = sRunning;
        sRunning = false;
        try {
            stopForeground(STOP_FOREGROUND_REMOVE);
        } catch (Throwable ignored) {
            // ignore
        }
        releaseWakeLock();
        if (wasRunning) {
            notifyState(false);
        }
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @SuppressLint("WakelockTimeout")
    private void acquireWakeLock() {
        try {
            PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
            if (pm == null) {
                return;
            }
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "CryHub:keepalive");
            wakeLock.setReferenceCounted(false);
            wakeLock.acquire();
        } catch (Throwable t) {
            wakeLock = null;
            Log.w(TAG, "acquireWakeLock failed: " + t.getClass().getSimpleName());
        }
    }

    private void releaseWakeLock() {
        try {
            if (wakeLock != null && wakeLock.isHeld()) {
                wakeLock.release();
            }
        } catch (Throwable ignored) {
            // ignore
        } finally {
            wakeLock = null;
        }
    }
}
