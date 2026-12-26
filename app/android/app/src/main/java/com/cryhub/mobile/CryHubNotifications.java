package com.cryhub.mobile;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.ContentResolver;
import android.content.ContentValues;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.database.Cursor;
import android.media.AudioAttributes;
import android.media.RingtoneManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.util.Log;

import org.json.JSONObject;

import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.Locale;

/**
 * 通知渠道 / 新消息系统通知 / 桌面角标 best-effort 的统一入口。
 *
 * 约束：
 * 1. 不把通知标题、正文、payload 或角标原始参数写入任何日志；
 * 2. 所有异常在内部吞掉，绝不向 JS 桥抛异常；
 * 3. 通知 id 1001 属于前台常驻服务，cancelNotifications 不得取消它；
 * 4. 常驻通知（cryhub_keepalive）低优先级且不显示角标；新消息通知（cryhub_messages）
 *    高优先级、默认提示音/震动、允许角标。
 */
public final class CryHubNotifications {
    private static final String TAG = "CryHubMobile";

    public static final String CHANNEL_KEEPALIVE = "cryhub_keepalive";
    public static final String CHANNEL_MESSAGES = "cryhub_messages";
    /** 5 种内置提示音对应的通知渠道（渠道音不可变，按提示音分渠道）。 */
    private static final String[] SOUND_IDS = {"chime", "ding", "pop", "soft", "marimba", "ascend", "bell", "spark"};
    private static final String PREFS_NAME = "cryhub_prefs";
    private static final String PREF_SOUND_KEY = "notify_sound";
    private static volatile String currentSound = "chime";
    /** 仅用于桌面图标未读角标（低优先级、无声音、常驻，number=未读总数）。 */
    public static final String CHANNEL_BADGE = "cryhub_badge_v2";
    public static final int NOTIFICATION_ID_KEEPALIVE = 1001;
    public static final int NOTIFICATION_ID_BADGE = 1501;

    public static final String EXTRA_CHANNEL_ID = "cryhub.channelId";
    public static final String EXTRA_PEER_ID = "cryhub.peerId";
    public static final String EXTRA_MESSAGE_ID = "cryhub.messageId";
    public static final String EXTRA_NOTIFICATION_ID = "cryhub.notificationId";

    private static final int MESSAGE_NOTIFICATION_ID_START = 2001;
    private static final int MESSAGE_NOTIFICATION_ID_LIMIT = 999999;
    private static final int MAX_TITLE_LENGTH = 80;
    private static final int MAX_BODY_LENGTH = 160;
    private static final int MAX_PAYLOAD_FIELD_LENGTH = 200;

    private static final Object LOCK = new Object();
    /** 当前仍展示的新消息通知（按通知 id 索引），用于角标更新与取消。 */
    private static final LinkedHashMap<Integer, MessageRecord> ACTIVE = new LinkedHashMap<>();
    /** messageId -> 通知 id，用于重复调用去重（同一条消息重复 showNotification 只更新不重复弹）。 */
    private static final HashMap<String, Integer> MESSAGE_IDS = new HashMap<>();
    private static int nextNotificationId = MESSAGE_NOTIFICATION_ID_START;
    private static int badgeCount = 0;

    private CryHubNotifications() {
    }

    private static final class MessageRecord {
        final int id;
        final String title;
        final String body;
        final String channelId;
        final String peerId;
        final String messageId;

        MessageRecord(int id, String title, String body, String channelId, String peerId, String messageId) {
            this.id = id;
            this.title = title;
            this.body = body;
            this.channelId = channelId;
            this.peerId = peerId;
            this.messageId = messageId;
        }
    }

    /** 创建通知渠道（幂等；API 26 以下无渠道）。 */
    public static void ensureChannels(Context ctx) {
        if (ctx == null || Build.VERSION.SDK_INT < 26) {
            return;
        }
        try {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) {
                return;
            }
            if (nm.getNotificationChannel(CHANNEL_KEEPALIVE) == null) {
                NotificationChannel keepAlive = new NotificationChannel(
                        CHANNEL_KEEPALIVE, "后台常驻服务", NotificationManager.IMPORTANCE_LOW);
                keepAlive.setDescription("保持后台连接与消息接收");
                keepAlive.setShowBadge(false);
                keepAlive.enableVibration(false);
                keepAlive.setSound(null, null);
                keepAlive.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
                nm.createNotificationChannel(keepAlive);
            }
            for (String sid : SOUND_IDS) {
                String channelId = channelIdForSound(sid);
                if (nm.getNotificationChannel(channelId) == null) {
                    NotificationChannel messages = new NotificationChannel(
                            channelId, "新消息通知（" + soundLabel(sid) + "）", NotificationManager.IMPORTANCE_HIGH);
                    messages.setDescription("收到新消息时提醒（" + soundLabel(sid) + "）");
                    messages.setShowBadge(true);
                    messages.enableVibration(true);
                    messages.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
                    try {
                        AudioAttributes attrs = new AudioAttributes.Builder()
                                .setUsage(AudioAttributes.USAGE_NOTIFICATION)
                                .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                                .build();
                        messages.setSound(soundUriFor(ctx, sid), attrs);
                    } catch (Throwable ignored) {
                        // 音频资源异常时渠道仍可用
                    }
                    nm.createNotificationChannel(messages);
                }
            }
            if (nm.getNotificationChannel(CHANNEL_BADGE) == null) {
                NotificationChannel badge = new NotificationChannel(
                        CHANNEL_BADGE, "未读消息角标", NotificationManager.IMPORTANCE_DEFAULT);
                badge.setDescription("在桌面图标上显示未读消息数量");
                badge.setShowBadge(true);
                badge.enableVibration(false);
                badge.setSound(null, null);
                badge.setLockscreenVisibility(Notification.VISIBILITY_PRIVATE);
                nm.createNotificationChannel(badge);
            }
        } catch (Throwable t) {
            Log.w(TAG, "ensureChannels failed: " + t.getClass().getSimpleName());
        }
    }

    private static String normalizeSound(String raw) {
        if (raw != null) {
            for (String sid : SOUND_IDS) {
                if (sid.equals(raw)) {
                    return sid;
                }
            }
        }
        return "chime";
    }

    private static String channelIdForSound(String sound) {
        return CHANNEL_MESSAGES + "_" + normalizeSound(sound);
    }

    private static String soundLabel(String sound) {
        switch (normalizeSound(sound)) {
            case "ding":
                return "叮咚";
            case "pop":
                return "气泡";
            case "soft":
                return "柔和";
            case "marimba":
                return "木琴";
            case "ascend":
                return "上行四音";
            case "bell":
                return "铃音四音";
            case "spark":
                return "星光四音";
            case "chime":
            default:
                return "清脆";
        }
    }

    private static int rawResForSound(String sound) {
        switch (normalizeSound(sound)) {
            case "ding":
                return R.raw.notify_ding;
            case "pop":
                return R.raw.notify_pop;
            case "soft":
                return R.raw.notify_soft;
            case "marimba":
                return R.raw.notify_marimba;
            case "ascend":
                return R.raw.notify_ascend;
            case "bell":
                return R.raw.notify_bell;
            case "spark":
                return R.raw.notify_spark;
            case "chime":
            default:
                return R.raw.notify_chime;
        }
    }

    private static Uri soundUriFor(Context ctx, String sound) {
        return Uri.parse("android.resource://" + ctx.getPackageName() + "/" + rawResForSound(sound));
    }

    /** 启动时从本地偏好恢复提示音选择。 */
    public static void loadSound(Context ctx) {
        if (ctx == null) {
            return;
        }
        try {
            String saved = ctx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE).getString(PREF_SOUND_KEY, "chime");
            currentSound = normalizeSound(saved);
        } catch (Throwable ignored) {
            currentSound = "chime";
        }
    }

    /** JS 桥：切换内置提示音（持久化并确保对应通知渠道存在）。 */
    public static boolean setNotificationSound(Context ctx, String rawSound) {
        if (ctx == null) {
            return false;
        }
        try {
            String next = normalizeSound(rawSound);
            currentSound = next;
            ctx.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE).edit().putString(PREF_SOUND_KEY, next).apply();
            ensureChannels(ctx);
            return true;
        } catch (Throwable t) {
            Log.w(TAG, "setNotificationSound failed: " + t.getClass().getSimpleName());
            return false;
        }
    }

    public static String getNotificationSound() {
        return currentSound;
    }

    /** 构造前台常驻服务通知（id 1001，低优先级、常驻、无提示音/无角标）。 */
    public static Notification buildKeepAliveNotification(Context ctx) {
        Intent open = new Intent(ctx, MainActivity.class);
        open.setAction("com.cryhub.mobile.action.OPEN_APP");
        open.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        PendingIntent contentIntent = PendingIntent.getActivity(ctx, 1, open, piFlags);

        Notification.Builder builder;
        if (Build.VERSION.SDK_INT >= 26) {
            builder = new Notification.Builder(ctx, CHANNEL_KEEPALIVE);
        } else {
            builder = new Notification.Builder(ctx);
            builder.setPriority(Notification.PRIORITY_LOW);
        }
        builder.setSmallIcon(R.drawable.ic_stat_cryhub)
                .setContentTitle(ctx.getString(R.string.app_name))
                .setContentText("正在后台保持连接")
                .setContentIntent(contentIntent)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setShowWhen(false)
                .setCategory(Notification.CATEGORY_SERVICE);
        return builder.build();
    }

    /**
     * 发一条新消息系统通知。
     *
     * @return true=已提交 NotificationManager；无权限 / 参数非法 / 异常返回 false。
     */
    public static boolean notifyMessage(Context ctx, String rawTitle, String rawBody, String payloadJson) {
        if (ctx == null) {
            return false;
        }
        try {
            if (!canPostNotifications(ctx)) {
                return false;
            }
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) {
                return false;
            }
            ensureChannels(ctx);

            String channelId = null;
            String peerId = null;
            String messageId = null;
            if (payloadJson != null && !payloadJson.trim().isEmpty()) {
                try {
                    JSONObject obj = new JSONObject(payloadJson);
                    channelId = optionalString(obj, "channelId");
                    peerId = optionalString(obj, "peerId");
                    messageId = optionalString(obj, "messageId");
                } catch (Throwable badPayload) {
                    return false;
                }
            }

            String title = sanitizeText(rawTitle, MAX_TITLE_LENGTH);
            if (title.isEmpty()) {
                title = ctx.getString(R.string.app_name);
            }
            String body = sanitizeText(rawBody, MAX_BODY_LENGTH);
            if (body.isEmpty()) {
                body = "收到一条新消息";
            }

            MessageRecord record;
            int id;
            synchronized (LOCK) {
                Integer existing = (messageId != null && !messageId.isEmpty())
                        ? MESSAGE_IDS.get(messageId) : null;
                id = existing != null ? existing : allocateNotificationIdLocked();
                record = new MessageRecord(id, title, body, channelId, peerId, messageId);
                ACTIVE.put(id, record);
                if (messageId != null && !messageId.isEmpty()) {
                    MESSAGE_IDS.put(messageId, id);
                }
                // 与 cancel/remove 在同一把锁内串行化，避免取消后又被并发重发
                Notification notification = buildMessageNotification(ctx, record, badgeCount);
                nm.notify(id, notification);
            }
            return true;
        } catch (Throwable t) {
            Log.w(TAG, "notifyMessage failed: " + t.getClass().getSimpleName());
            return false;
        }
    }

    /** 取消全部新消息通知（保留 id 1001 前台常驻通知）。 */
    public static void cancelNotifications(Context ctx) {
        if (ctx == null) {
            return;
        }
        try {
            int[] ids;
            synchronized (LOCK) {
                ids = new int[ACTIVE.size()];
                int i = 0;
                for (Integer key : ACTIVE.keySet()) {
                    ids[i++] = key;
                }
                ACTIVE.clear();
                MESSAGE_IDS.clear();
                NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
                if (nm != null) {
                    for (int id : ids) {
                        if (id == NOTIFICATION_ID_KEEPALIVE) {
                            continue;
                        }
                        try {
                            nm.cancel(id);
                        } catch (Throwable ignored) {
                            // 单个取消失败不影响其余
                        }
                    }
                }
            }
        } catch (Throwable t) {
            Log.w(TAG, "cancelNotifications failed: " + t.getClass().getSimpleName());
        }
    }

    /** 点击通知或应用读取后移除对应通知的跟踪并取消展示。 */
    public static void removeActiveNotification(Context ctx, int id) {
        if (ctx == null || id <= 0 || id == NOTIFICATION_ID_KEEPALIVE) {
            return;
        }
        try {
            synchronized (LOCK) {
                MessageRecord record = ACTIVE.remove(id);
                if (record != null && record.messageId != null && !record.messageId.isEmpty()) {
                    Integer mapped = MESSAGE_IDS.get(record.messageId);
                    if (mapped != null && mapped.intValue() == id) {
                        MESSAGE_IDS.remove(record.messageId);
                    }
                }
                NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
                if (nm != null) {
                    nm.cancel(id);
                }
            }
        } catch (Throwable ignored) {
            // ignore
        }
    }

    /**
     * 设置桌面角标数字（厂商通道 best-effort）。count<=0 清除。
     *
     * @return true=至少一个厂商角标通道已发送；false=无匹配厂商通道或仅依赖通知圆点。
     */
    public static boolean setBadgeCount(Context ctx, int rawCount) {
        if (ctx == null) {
            return false;
        }
        try {
            int count = Math.max(0, Math.min(rawCount, 999999));
            synchronized (LOCK) {
                badgeCount = count;
            }
            boolean anyOem = applyOemBadge(ctx, count);

            synchronized (LOCK) {
                if (!ACTIVE.isEmpty()) {
                    NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
                    if (nm != null) {
                        for (MessageRecord record : ACTIVE.values()) {
                            try {
                                nm.notify(record.id, buildMessageNotification(ctx, record, count));
                            } catch (Throwable ignored) {
                                // 单条更新失败不影响其余
                            }
                        }
                    }
                }
            }
            // 标准通知角标兜底：常驻静音通知携带 number，供不依赖厂商广播的桌面显示未读数。
            boolean badgeNotified = updateBadgeNotification(ctx, count);
            return anyOem || badgeNotified;
        } catch (Throwable t) {
            Log.w(TAG, "setBadge failed: " + t.getClass().getSimpleName());
            return false;
        }
    }

    /** 创建/更新/清除仅用于桌面图标角标的静音常驻通知。 */
    private static boolean updateBadgeNotification(Context ctx, int count) {
        try {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) {
                return false;
            }
            if (count <= 0) {
                try {
                    nm.cancel(NOTIFICATION_ID_BADGE);
                } catch (Throwable ignored) {
                    // ignore
                }
                return true;
            }
            if (!canPostNotifications(ctx)) {
                return false;
            }
            ensureChannels(ctx);
            Intent open = new Intent(ctx, MainActivity.class);
            open.setAction("com.cryhub.mobile.action.OPEN_APP");
            open.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
            int piFlags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
            PendingIntent contentIntent = PendingIntent.getActivity(ctx, 15, open, piFlags);
            Notification.Builder builder;
            if (Build.VERSION.SDK_INT >= 26) {
                builder = new Notification.Builder(ctx, CHANNEL_BADGE);
            } else {
                builder = new Notification.Builder(ctx);
                builder.setPriority(Notification.PRIORITY_LOW);
                builder.setDefaults(0);
            }
            builder.setSmallIcon(R.drawable.ic_stat_cryhub)
                    .setContentTitle(ctx.getString(R.string.app_name))
                    .setContentText(count + " 条未读消息")
                    .setContentIntent(contentIntent)
                    .setOngoing(false)
                    .setAutoCancel(false)
                    .setOnlyAlertOnce(true)
                    .setShowWhen(false)
                    .setCategory(Notification.CATEGORY_STATUS)
                    .setVisibility(Notification.VISIBILITY_PRIVATE);
            if (Build.VERSION.SDK_INT >= 26) {
                builder.setNumber(count);
                builder.setBadgeIconType(Notification.BADGE_ICON_SMALL);
            }
            nm.notify(NOTIFICATION_ID_BADGE, builder.build());
            return true;
        } catch (Throwable t) {
            Log.w(TAG, "updateBadgeNotification failed: " + t.getClass().getSimpleName());
            return false;
        }
    }

    private static boolean canPostNotifications(Context ctx) {
        if (Build.VERSION.SDK_INT >= 33) {
            try {
                if (ctx.checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS)
                        != PackageManager.PERMISSION_GRANTED) {
                    return false;
                }
            } catch (Throwable t) {
                return false;
            }
        }
        try {
            NotificationManager nm = (NotificationManager) ctx.getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) {
                return false;
            }
            if (!nm.areNotificationsEnabled()) {
                return false;
            }
        } catch (Throwable t) {
            return false;
        }
        return true;
    }

    private static Notification buildMessageNotification(Context ctx, MessageRecord record, int badge) {
        Intent open = new Intent(ctx, MainActivity.class);
        open.setAction("com.cryhub.mobile.action.OPEN_NOTIFICATION");
        open.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        if (record.channelId != null) {
            open.putExtra(EXTRA_CHANNEL_ID, record.channelId);
        }
        if (record.peerId != null) {
            open.putExtra(EXTRA_PEER_ID, record.peerId);
        }
        if (record.messageId != null) {
            open.putExtra(EXTRA_MESSAGE_ID, record.messageId);
        }
        open.putExtra(EXTRA_NOTIFICATION_ID, record.id);

        int piFlags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        PendingIntent contentIntent = PendingIntent.getActivity(ctx, record.id, open, piFlags);

        Notification.Builder builder;
        if (Build.VERSION.SDK_INT >= 26) {
            builder = new Notification.Builder(ctx, channelIdForSound(currentSound));
        } else {
            builder = new Notification.Builder(ctx);
            builder.setPriority(Notification.PRIORITY_HIGH);
            builder.setDefaults(Notification.DEFAULT_VIBRATE);
            try {
                builder.setSound(soundUriFor(ctx, currentSound));
            } catch (Throwable ignored) {
                // ignore
            }
        }
        builder.setSmallIcon(R.drawable.ic_stat_cryhub)
                .setContentTitle(record.title)
                .setContentText(record.body)
                .setStyle(new Notification.BigTextStyle().bigText(record.body))
                .setContentIntent(contentIntent)
                .setAutoCancel(true)
                .setOnlyAlertOnce(true)
                .setShowWhen(true)
                .setWhen(System.currentTimeMillis())
                .setCategory(Notification.CATEGORY_MESSAGE)
                .setVisibility(Notification.VISIBILITY_PRIVATE);
        if (badge > 0) {
            builder.setNumber(badge);
        }
        if (Build.VERSION.SDK_INT >= 26) {
            builder.setBadgeIconType(Notification.BADGE_ICON_SMALL);
        }
        return builder.build();
    }

    private static int allocateNotificationIdLocked() {
        int candidate = nextNotificationId;
        for (int i = 0; i < 64; i++) {
            candidate = candidate + 1;
            if (candidate > MESSAGE_NOTIFICATION_ID_LIMIT) {
                candidate = MESSAGE_NOTIFICATION_ID_START;
            }
            if (candidate != NOTIFICATION_ID_KEEPALIVE && !ACTIVE.containsKey(candidate)) {
                nextNotificationId = candidate;
                return candidate;
            }
        }
        nextNotificationId = MESSAGE_NOTIFICATION_ID_START;
        return MESSAGE_NOTIFICATION_ID_START;
    }

    private static String optionalString(JSONObject obj, String key) {
        try {
            if (obj == null || !obj.has(key) || obj.isNull(key)) {
                return null;
            }
            Object value = obj.opt(key);
            if (value == null) {
                return null;
            }
            String text = String.valueOf(value).trim();
            if (text.isEmpty()) {
                return null;
            }
            if (text.length() > MAX_PAYLOAD_FIELD_LENGTH) {
                text = text.substring(0, MAX_PAYLOAD_FIELD_LENGTH);
            }
            return text;
        } catch (Throwable t) {
            return null;
        }
    }

    private static String sanitizeText(String raw, int maxLength) {
        if (raw == null) {
            return "";
        }
        String text = raw.replace('\n', ' ').replace('\r', ' ').trim();
        if (text.length() > maxLength) {
            text = text.substring(0, maxLength);
        }
        return text;
    }

    // ------------------------------------------------------------------
    // 厂商桌面角标（全部 try/catch，无第三方库；无匹配返回 false）
    // ------------------------------------------------------------------

    private static boolean applyOemBadge(Context ctx, int count) {
        boolean any = false;
        String manufacturer;
        try {
            manufacturer = (String.valueOf(Build.MANUFACTURER) + " " + String.valueOf(Build.BRAND))
                    .toLowerCase(Locale.ROOT);
        } catch (Throwable t) {
            return false;
        }
        if (manufacturer.contains("xiaomi") || manufacturer.contains("redmi")
                || manufacturer.contains("poco")) {
            any |= sendXiaomiBadge(ctx, count);
        }
        if (manufacturer.contains("huawei") || manufacturer.contains("honor")) {
            any |= callHuaweiBadge(ctx, count, "content://com.huawei.android.launcher.settings/badge/");
            if (manufacturer.contains("honor")) {
                any |= callHuaweiBadge(ctx, count, "content://com.hihonor.android.launcher.settings/badge/");
            }
        }
        if (manufacturer.contains("oppo") || manufacturer.contains("oneplus")
                || manufacturer.contains("realme")) {
            any |= callOppoBadge(ctx, count);
        }
        if (manufacturer.contains("vivo") || manufacturer.contains("iqoo")) {
            any |= sendVivoBadge(ctx, count);
        }
        if (manufacturer.contains("samsung")) {
            any |= applySamsungBadge(ctx, count);
        }
        if (manufacturer.contains("sony")) {
            any |= sendSonyBadge(ctx, count);
        }
        return any;
    }

    private static boolean sendXiaomiBadge(Context ctx, int count) {
        try {
            Intent intent = new Intent("android.intent.action.APPLICATION_MESSAGE_UPDATE");
            intent.putExtra("android.intent.extra.update_application_component_name",
                    ctx.getPackageName() + "/" + MainActivity.class.getName());
            intent.putExtra("android.intent.extra.update_application_message_text",
                    count > 0 ? String.valueOf(count) : "");
            ctx.sendBroadcast(intent);
            return true;
        } catch (Throwable t) {
            return false;
        }
    }

    private static boolean callHuaweiBadge(Context ctx, int count, String uriText) {
        try {
            Bundle extras = new Bundle();
            extras.putString("package", ctx.getPackageName());
            extras.putString("class", MainActivity.class.getName());
            extras.putInt("badgenumber", count);
            Bundle result = ctx.getContentResolver().call(Uri.parse(uriText), "change_badge", null, extras);
            return result != null;
        } catch (Throwable t) {
            return false;
        }
    }

    private static boolean callOppoBadge(Context ctx, int count) {
        try {
            Bundle extras = new Bundle();
            extras.putInt("app_badge_count", count);
            extras.putString("app_badge_packageName", ctx.getPackageName());
            ctx.getContentResolver().call(Uri.parse("content://com.android.badge/badge"),
                    "setAppBadgeCount", null, extras);
            return true;
        } catch (Throwable t) {
            return false;
        }
    }

    private static boolean sendVivoBadge(Context ctx, int count) {
        try {
            Intent intent = new Intent("launcher.action.CHANGE_APPLICATION_NOTIFICATION_NUM");
            intent.putExtra("packageName", ctx.getPackageName());
            intent.putExtra("className", MainActivity.class.getName());
            intent.putExtra("notificationNum", count);
            ctx.sendBroadcast(intent);
            return true;
        } catch (Throwable t) {
            return false;
        }
    }

    private static boolean applySamsungBadge(Context ctx, int count) {
        Cursor cursor = null;
        try {
            Uri uri = Uri.parse("content://com.sec.badge/apps?notify=true");
            ContentResolver resolver = ctx.getContentResolver();
            if (resolver == null) {
                return false;
            }
            String pkg = ctx.getPackageName();
            String cls = MainActivity.class.getName();
            cursor = resolver.query(uri, new String[]{"_id"}, "package=? AND class=?",
                    new String[]{pkg, cls}, null);
            if (cursor != null && cursor.moveToFirst()) {
                int id = cursor.getInt(0);
                ContentValues update = new ContentValues();
                update.put("badgecount", count);
                update.put("icon", 0);
                resolver.update(uri, update, "_id=?", new String[]{String.valueOf(id)});
                return true;
            }
            ContentValues insert = new ContentValues();
            insert.put("package", pkg);
            insert.put("class", cls);
            insert.put("badgecount", count);
            insert.put("icon", 0);
            resolver.insert(uri, insert);
            return true;
        } catch (Throwable t) {
            return false;
        } finally {
            if (cursor != null) {
                try {
                    cursor.close();
                } catch (Throwable ignored) {
                    // ignore
                }
            }
        }
    }

    private static boolean sendSonyBadge(Context ctx, int count) {
        try {
            Intent intent = new Intent("com.sonyericsson.home.action.UPDATE_BADGE");
            intent.putExtra("com.sonyericsson.home.intent.extra.badge.SHOW_MESSAGE", count > 0);
            intent.putExtra("com.sonyericsson.home.intent.extra.badge.PACKAGE_NAME", ctx.getPackageName());
            intent.putExtra("com.sonyericsson.home.intent.extra.badge.CLASS_NAME", MainActivity.class.getName());
            intent.putExtra("com.sonyericsson.home.intent.extra.badge.MESSAGE", String.valueOf(count));
            ctx.sendBroadcast(intent);
            return true;
        } catch (Throwable t) {
            return false;
        }
    }
}
