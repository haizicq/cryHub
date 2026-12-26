package com.cryhub.mobile;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.ContentValues;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.media.MediaScannerConnection;
import android.net.Uri;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.os.SystemClock;
import android.provider.MediaStore;
import android.util.Base64;
import android.util.Log;
import android.view.View;
import android.view.ViewGroup;
import android.webkit.ConsoleMessage;
import android.webkit.JavascriptInterface;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.ImageView;
import android.widget.Toast;

import org.json.JSONObject;

import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.Random;

/**
 * CryHub / 归墟 移动端 Android WebView 壳。
 *
 * 1. 通过 {@link LocalAssetServer} 在 127.0.0.1 固定端口提供 assets/www 下的
 *    uni-app H5 构建产物，页面来源为 http://127.0.0.1:<port>（回环地址属安全上下文，
 *    IndexedDB / WASM 可用；且不限制 ws:// 明文 WebSocket，可连接局域网 ws 中继）。
 * 2. 实现 WebView 文件选择（onShowFileChooser），供「选择文件 / 上传附件」使用。
 * 3. 通过 CryHubAndroid JS 桥把 Blob 下载落盘到系统「下载/CryHub」目录，并可打开外部链接。
 */
public class MainActivity extends Activity {
    private static final String TAG = "CryHubMobile";
    private static final String LOCAL_HOST = "127.0.0.1";
    /** 固定端口保证 IndexedDB 来源（origin）稳定，重启后数据不丢；被占用时依次尝试候选端口。 */
    private static final int[] ASSET_PORT_CANDIDATES = {17890, 17891, 17892, 0};
    private static final int REQ_FILE_CHOOSER = 1001;
    private static final int REQ_STORAGE_PERMISSION = 1002;
    private static final int REQ_NOTIFICATION_PERMISSION = 1003;
    private static final long SPLASH_MIN_MS = 1200;
    private static final long SPLASH_MAX_MS = 6000;
    private static final int SPLASH_BG_COUNT = 5;

    private WebView webView;
    private LocalAssetServer assetServer;
    private int localPort;
    private ValueCallback<Uri[]> filePathCallback;
    private ImageView splashView;
    private long splashStartAt = 0;
    private boolean splashDismissed = false;

    private volatile boolean appInForeground = false;
    private volatile boolean pageLoaded = false;
    private volatile boolean backDispatchPending = false;
    /** 仅 UI 线程读写：POST_NOTIFICATIONS 权限弹窗是否进行中（重复调用幂等）。 */
    private boolean notificationPermissionPending = false;
    private final Object pendingLock = new Object();
    /** 冷启动/点击通知尚未送达 Web 的一次性路由 payload（JSON 字符串）。 */
    private String pendingIntentPayload = null;

    @SuppressLint("SetJavaScriptEnabled")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().setStatusBarColor(0xFF0F172A);
        getWindow().setNavigationBarColor(0xFF0F172A);

        webView = new WebView(this);
        webView.setBackgroundColor(0xFF0F172A);

        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(0xFF0F172A);
        root.addView(webView, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        showSplash(root);
        setContentView(root);

        if (!startAssetServer()) {
            toast("本地页面服务启动失败");
            finish();
            return;
        }

        WebSettings settings = webView.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setDatabaseEnabled(true);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(true);
        settings.setSupportZoom(false);
        settings.setBuiltInZoomControls(false);
        settings.setDisplayZoomControls(false);
        settings.setMediaPlaybackRequiresUserGesture(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        settings.setUserAgentString(settings.getUserAgentString() + " CryHubMobile/0.1.0");

        WebView.setWebContentsDebuggingEnabled(true);
        webView.addJavascriptInterface(new Bridge(), "CryHubAndroid");
        CryHubNotifications.loadSound(this);
        CryHubNotifications.ensureChannels(this);
        KeepAliveService.setStateListener(new KeepAliveService.StateListener() {
            @Override
            public void onRunningChanged(boolean running) {
                try {
                    JSONObject payload = new JSONObject();
                    payload.put("running", running);
                    dispatchAndroidEvent("foreground", payload);
                } catch (Throwable ignored) {
                    // ignore
                }
            }
        });

        webView.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                Uri uri = request.getUrl();
                if (uri == null || isLocalPage(uri)) {
                    return false;
                }
                // 外部 http(s) 链接（版本发行页等）交给系统浏览器；cryhub:// 邀请链接不处理
                String scheme = uri.getScheme();
                if ("http".equalsIgnoreCase(scheme) || "https".equalsIgnoreCase(scheme)) {
                    openExternalUrl(uri.toString());
                }
                return true;
            }

            @Override
            public void onPageFinished(WebView view, String url) {
                super.onPageFinished(view, url);
                pageLoaded = true;
                dismissSplashWhenReady();
            }
        });

        webView.setWebChromeClient(new WebChromeClient() {
            @Override
            public boolean onConsoleMessage(ConsoleMessage message) {
                Log.d(TAG, message.message() + " @" + message.lineNumber());
                return true;
            }

            @Override
            public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback,
                                             FileChooserParams params) {
                if (filePathCallback != null) {
                    filePathCallback.onReceiveValue(null);
                }
                filePathCallback = callback;
                Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT);
                intent.addCategory(Intent.CATEGORY_OPENABLE);
                intent.setType("*/*");
                intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                try {
                    startActivityForResult(intent, REQ_FILE_CHOOSER);
                } catch (ActivityNotFoundException e) {
                    filePathCallback = null;
                    callback.onReceiveValue(null);
                    toast("未找到可用的文件选择器");
                    return false;
                }
                return true;
            }
        });

        // Android 9 及以下写入公共下载目录需要存储权限；Android 10+ 走 MediaStore 无需权限
        if (Build.VERSION.SDK_INT < 29
                && checkSelfPermission(android.Manifest.permission.WRITE_EXTERNAL_STORAGE)
                != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(
                    new String[]{android.Manifest.permission.WRITE_EXTERNAL_STORAGE},
                    REQ_STORAGE_PERMISSION);
        }

        // 冷启动来源若为点击通知，则先保存一次性路由 payload，由 Web 启动后 consumeNotificationIntent() 取走
        handleNotificationIntent(getIntent(), true);
        webView.loadUrl("http://" + LOCAL_HOST + ":" + localPort + "/index.html");
    }

    @Override
    protected void onResume() {
        super.onResume();
        appInForeground = true;
        if (webView != null) {
            try {
                webView.onResume();
            } catch (Throwable ignored) {
                // ignore
            }
        }
    }

    @Override
    protected void onPause() {
        appInForeground = false;
        // 注意：不调用 webView.onPause()/pauseTimers()，保证退后台后 WebView 内 WebSocket/心跳/JS 继续运行。
        super.onPause();
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        handleNotificationIntent(intent, false);
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        if (requestCode == REQ_NOTIFICATION_PERMISSION) {
            notificationPermissionPending = false;
            boolean granted = grantResults != null && grantResults.length > 0
                    && grantResults[0] == PackageManager.PERMISSION_GRANTED;
            emitPermissionResult(granted);
            return;
        }
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
    }

    /** 开屏：随机显示移动端背景图 m1..m5，避免冷启动直接只看到 logo；直至页面加载完成且满足最短展示时间。 */
    private void showSplash(FrameLayout root) {
        splashStartAt = SystemClock.elapsedRealtime();
        ImageView view = new ImageView(this);
        view.setBackgroundColor(0xFF0F172A);
        view.setScaleType(ImageView.ScaleType.CENTER_CROP);
        int index = 1 + new Random().nextInt(SPLASH_BG_COUNT);
        try (InputStream in = getAssets().open("www/static/bg/m" + index + ".webp")) {
            Bitmap bmp = BitmapFactory.decodeStream(in);
            if (bmp != null) {
                view.setImageBitmap(bmp);
            }
        } catch (IOException e) {
            Log.w(TAG, "splash background load failed: m" + index + ".webp " + e.getMessage());
        }
        root.addView(view, new FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        splashView = view;
        // 兜底：页面加载异常时也不超过最大展示时长
        view.postDelayed(this::dismissSplashWhenReady, SPLASH_MAX_MS);
    }

    private void dismissSplashWhenReady() {
        ImageView view = splashView;
        if (view == null || splashDismissed) {
            return;
        }
        long elapsed = SystemClock.elapsedRealtime() - splashStartAt;
        long remain = SPLASH_MIN_MS - elapsed;
        if (remain > 0) {
            view.postDelayed(this::dismissSplashWhenReady, remain);
            return;
        }
        splashDismissed = true;
        splashView = null;
        view.animate()
                .alpha(0f)
                .setDuration(280)
                .withEndAction(() -> {
                    ViewGroup parent = (ViewGroup) view.getParent();
                    if (parent != null) {
                        parent.removeView(view);
                    }
                })
                .start();
    }

    private boolean startAssetServer() {
        LocalAssetServer.Opener opener = path -> getAssets().open("www/" + path);
        for (int port : ASSET_PORT_CANDIDATES) {
            try {
                assetServer = new LocalAssetServer(LOCAL_HOST, port, opener);
                localPort = assetServer.getPort();
                Log.i(TAG, "local asset server on " + LOCAL_HOST + ":" + localPort);
                return true;
            } catch (IOException e) {
                Log.w(TAG, "asset server bind failed on port " + port + ": " + e.getMessage());
            }
        }
        return false;
    }

    private boolean isLocalPage(Uri uri) {
        return LOCAL_HOST.equals(uri.getHost()) && uri.getPort() == localPort;
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        if (requestCode == REQ_FILE_CHOOSER) {
            if (filePathCallback == null) {
                return;
            }
            Uri[] results = null;
            if (resultCode == RESULT_OK && data != null) {
                if (data.getClipData() != null) {
                    int count = data.getClipData().getItemCount();
                    results = new Uri[count];
                    for (int i = 0; i < count; i++) {
                        results[i] = data.getClipData().getItemAt(i).getUri();
                    }
                } else if (data.getData() != null) {
                    results = new Uri[]{data.getData()};
                }
            }
            filePathCallback.onReceiveValue(results);
            filePathCallback = null;
            return;
        }
        super.onActivityResult(requestCode, resultCode, data);
    }

    private void performDefaultBack() {
        if (webView != null && webView.canGoBack()) {
            webView.goBack();
        } else {
            finish();
        }
    }

    @Override
    public void onBackPressed() {
        // 开屏阶段返回不直接退出应用。
        if (splashView != null && !splashDismissed) {
            return;
        }
        if (webView == null || !pageLoaded) {
            performDefaultBack();
            return;
        }
        if (backDispatchPending) {
            return;
        }
        backDispatchPending = true;
        // 先交给页面注册的返回处理器：内层页面返回上一层，顶层连接/个人/设置返回聊天，
        // 仅聊天主界面顶层返回 exit 时才真正退出应用。
        webView.evaluateJavascript(
                "(function(){try{return (typeof window.__cryhubBack==='function')?String(window.__cryhubBack()):'native';}catch(e){return 'native';}})()",
                value -> {
                    backDispatchPending = false;
                    String result = value == null ? "" : value;
                    if (result.contains("handled")) {
                        return;
                    }
                    if (result.contains("exit")) {
                        try {
                            finish();
                        } catch (Throwable ignored) {
                            // ignore
                        }
                        return;
                    }
                    performDefaultBack();
                });
    }

    @Override
    protected void onDestroy() {
        splashDismissed = true;
        splashView = null;
        KeepAliveService.setStateListener(null);
        synchronized (pendingLock) {
            pendingIntentPayload = null;
        }
        if (isFinishing()) {
            // 契约：Activity 真正结束且任务被清除时停止前台常驻服务（任务被划掉时服务 onTaskRemoved 也会自停）
            try {
                stopService(new Intent(this, KeepAliveService.class));
            } catch (Throwable ignored) {
                // ignore
            }
        }
        if (assetServer != null) {
            assetServer.close();
            assetServer = null;
        }
        if (webView != null) {
            webView.removeJavascriptInterface("CryHubAndroid");
            webView.destroy();
            webView = null;
        }
        super.onDestroy();
    }

    // ---------------------------------------------------------------------
    // 通知权限 / 通知点击路由 / 原生 → Web 事件
    // ---------------------------------------------------------------------

    private boolean hasNotificationPermission() {
        if (Build.VERSION.SDK_INT < 33) {
            return true;
        }
        try {
            return checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS)
                    == PackageManager.PERMISSION_GRANTED;
        } catch (Throwable t) {
            return false;
        }
    }

    private void emitPermissionResult(final boolean granted) {
        try {
            JSONObject payload = new JSONObject();
            payload.put("granted", granted);
            dispatchAndroidEvent("permission", payload);
        } catch (Throwable ignored) {
            // ignore
        }
    }

    /** 仅可在 UI 线程调用。 */
    private void requestNotificationPermissionOnUi() {
        try {
            if (Build.VERSION.SDK_INT < 33) {
                emitPermissionResult(true);
                return;
            }
            if (hasNotificationPermission()) {
                emitPermissionResult(true);
                return;
            }
            if (notificationPermissionPending) {
                return;
            }
            if (isFinishing() || isDestroyed()) {
                return;
            }
            notificationPermissionPending = true;
            requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS},
                    REQ_NOTIFICATION_PERMISSION);
        } catch (Throwable t) {
            notificationPermissionPending = false;
            Log.w(TAG, "requestNotificationPermission failed: " + t.getClass().getSimpleName());
        }
    }

    /** 调用原生 Web 事件钩子 window.__CRYHUB_ANDROID_EVENT__(name, payload)。 */
    private void dispatchAndroidEvent(final String name, final JSONObject payload) {
        if (payload == null) {
            return;
        }
        runOnUiThread(() -> {
            WebView view = webView;
            if (view == null) {
                return;
            }
            try {
                String script = "(function(){try{if(typeof window.__CRYHUB_ANDROID_EVENT__==='function'){"
                        + "window.__CRYHUB_ANDROID_EVENT__(" + JSONObject.quote(name) + ","
                        + payload.toString() + ");}}catch(e){}})();";
                view.evaluateJavascript(script, null);
            } catch (Throwable ignored) {
                // ignore
            }
        });
    }

    /**
     * 读取通知点击 Intent 中的 payload（channelId/peerId/messageId）。
     *
     * @param coldStart true=onCreate 冷启动（只存 pending，由 Web 调 consumeNotificationIntent 取走）；
     *                  false=onNewIntent 应用已运行（优先事件通知，事件未消费时保留 pending）。
     */
    private void handleNotificationIntent(Intent intent, boolean coldStart) {
        if (intent == null) {
            return;
        }
        try {
            String channelId = intent.getStringExtra(CryHubNotifications.EXTRA_CHANNEL_ID);
            String peerId = intent.getStringExtra(CryHubNotifications.EXTRA_PEER_ID);
            String messageId = intent.getStringExtra(CryHubNotifications.EXTRA_MESSAGE_ID);
            if (channelId == null && peerId == null && messageId == null) {
                return;
            }
            JSONObject payload = new JSONObject();
            payload.put("channelId", channelId == null ? JSONObject.NULL : channelId);
            payload.put("peerId", peerId == null ? JSONObject.NULL : peerId);
            payload.put("messageId", messageId == null ? JSONObject.NULL : messageId);
            String payloadJson = payload.toString();

            int notificationId = intent.getIntExtra(CryHubNotifications.EXTRA_NOTIFICATION_ID, -1);
            if (notificationId > 0) {
                CryHubNotifications.removeActiveNotification(this, notificationId);
            }
            if (coldStart) {
                storePendingPayload(payloadJson);
                return;
            }
            storePendingPayload(payloadJson);
            dispatchNotificationClick(payloadJson);
        } catch (Throwable t) {
            Log.w(TAG, "handleNotificationIntent failed: " + t.getClass().getSimpleName());
        }
    }

    private void storePendingPayload(String payloadJson) {
        synchronized (pendingLock) {
            pendingIntentPayload = payloadJson;
        }
    }

    private void dispatchNotificationClick(final String payloadJson) {
        runOnUiThread(() -> {
            WebView view = webView;
            if (view == null || !pageLoaded) {
                return; // 仍保留 pending，由 Web 启动后 consumeNotificationIntent() 取走
            }
            try {
                String script = "(function(){try{if(typeof window.__CRYHUB_ANDROID_EVENT__==='function'){"
                        + "window.__CRYHUB_ANDROID_EVENT__('notificationClick'," + payloadJson
                        + ");return true;}return false;}catch(e){return false;}})();";
                view.evaluateJavascript(script, value -> {
                    if ("true".equals(value)) {
                        // 事件已被 Web 消费；若 Web 未在事件内调用 consumeNotificationIntent，则清除 pending 防重复路由
                        synchronized (pendingLock) {
                            if (payloadJson.equals(pendingIntentPayload)) {
                                pendingIntentPayload = null;
                            }
                        }
                    }
                });
            } catch (Throwable ignored) {
                // 保留 pending
            }
        });
    }

    // ---------------------------------------------------------------------
    // JS 桥：保存文件 / 打开外部链接 / 通知 / 角标 / 前台服务 / 权限 / 提示音
    // ---------------------------------------------------------------------

    private class Bridge {
        @JavascriptInterface
        public void saveBase64File(final String name, final String base64, final String mime) {
            runOnUiThread(() -> {
                try {
                    String saved = saveBase64FileInternal(name, base64);
                    toast("已保存到 " + saved);
                } catch (Exception e) {
                    Log.w(TAG, "saveBase64File failed", e);
                    toast("保存失败：" + (e.getMessage() == null ? "未知错误" : e.getMessage()));
                }
            });
        }

        @JavascriptInterface
        public void openExternal(final String url) {
            runOnUiThread(() -> openExternalUrl(url));
        }

        @JavascriptInterface
        public String platform() {
            return "android";
        }

        @JavascriptInterface
        public boolean isNotificationPermissionGranted() {
            try {
                return hasNotificationPermission();
            } catch (Throwable t) {
                return false;
            }
        }

        @JavascriptInterface
        public void requestNotificationPermission() {
            try {
                runOnUiThread(() -> requestNotificationPermissionOnUi());
            } catch (Throwable t) {
                Log.w(TAG, "requestNotificationPermission bridge failed: " + t.getClass().getSimpleName());
            }
        }

        @JavascriptInterface
        public boolean startForegroundService() {
            try {
                if (KeepAliveService.isRunning()) {
                    return true;
                }
                Intent intent = new Intent(MainActivity.this, KeepAliveService.class);
                if (Build.VERSION.SDK_INT >= 26) {
                    MainActivity.this.startForegroundService(intent);
                } else {
                    startService(intent);
                }
                // 短暂等待服务 onCreate 完成 startForeground，返回真实的运行态
                long deadline = android.os.SystemClock.uptimeMillis() + 500;
                while (!KeepAliveService.isRunning()
                        && android.os.SystemClock.uptimeMillis() < deadline) {
                    try {
                        Thread.sleep(10);
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                        break;
                    }
                }
                return KeepAliveService.isRunning();
            } catch (Throwable t) {
                Log.w(TAG, "startForegroundService failed: " + t.getClass().getSimpleName());
                return false;
            }
        }

        @JavascriptInterface
        public void stopForegroundService() {
            try {
                stopService(new Intent(MainActivity.this, KeepAliveService.class));
            } catch (Throwable t) {
                Log.w(TAG, "stopForegroundService failed: " + t.getClass().getSimpleName());
            }
        }

        @JavascriptInterface
        public boolean isForegroundServiceRunning() {
            try {
                return KeepAliveService.isRunning();
            } catch (Throwable t) {
                return false;
            }
        }

        @JavascriptInterface
        public boolean showNotification(final String title, final String body, final String payloadJson) {
            try {
                return CryHubNotifications.notifyMessage(MainActivity.this, title, body, payloadJson);
            } catch (Throwable t) {
                Log.w(TAG, "showNotification failed: " + t.getClass().getSimpleName());
                return false;
            }
        }

        @JavascriptInterface
        public void cancelNotifications() {
            try {
                CryHubNotifications.cancelNotifications(MainActivity.this);
            } catch (Throwable t) {
                Log.w(TAG, "cancelNotifications failed: " + t.getClass().getSimpleName());
            }
        }

        @JavascriptInterface
        public boolean setNotificationSound(final String sound) {
            try {
                return CryHubNotifications.setNotificationSound(MainActivity.this, sound);
            } catch (Throwable t) {
                Log.w(TAG, "setNotificationSound failed: " + t.getClass().getSimpleName());
                return false;
            }
        }

        @JavascriptInterface
        public boolean setBadge(final double rawCount) {
            try {
                int count = 0;
                if (!Double.isNaN(rawCount) && !Double.isInfinite(rawCount)) {
                    count = (int) Math.floor(rawCount);
                }
                return CryHubNotifications.setBadgeCount(MainActivity.this, count);
            } catch (Throwable t) {
                Log.w(TAG, "setBadge failed: " + t.getClass().getSimpleName());
                return false;
            }
        }

        @JavascriptInterface
        public String consumeNotificationIntent() {
            try {
                synchronized (pendingLock) {
                    String payload = pendingIntentPayload;
                    pendingIntentPayload = null;
                    return payload;
                }
            } catch (Throwable t) {
                return null;
            }
        }

        /** 契约外可选扩展：原生提示音兜底（默认由通知渠道/Web Audio 负责）。 */
        @JavascriptInterface
        public boolean playAlert() {
            try {
                return AlertSound.play(MainActivity.this);
            } catch (Throwable t) {
                Log.w(TAG, "playAlert failed: " + t.getClass().getSimpleName());
                return false;
            }
        }

        /** 契约外可选扩展：应用当前是否处于后台（onPause 之后）。 */
        @JavascriptInterface
        public boolean isAppInBackground() {
            try {
                return !appInForeground;
            } catch (Throwable t) {
                return false;
            }
        }
    }

    private void openExternalUrl(String url) {
        if (url == null || !(url.startsWith("http://") || url.startsWith("https://"))) {
            return;
        }
        try {
            startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)));
        } catch (Exception e) {
            Log.w(TAG, "openExternalUrl failed", e);
            toast("无法打开链接");
        }
    }

    private void toast(String message) {
        try {
            Toast.makeText(this, message, Toast.LENGTH_LONG).show();
        } catch (Exception ignored) {
            // ignore
        }
    }

    private static String sanitizeFileName(String raw) {
        String name = raw == null ? "" : raw;
        int slash = Math.max(name.lastIndexOf('/'), name.lastIndexOf('\\'));
        if (slash >= 0) {
            name = name.substring(slash + 1);
        }
        name = name.replaceAll("[\\x00-\\x1f\\\\/:*?\"<>|]", "_").trim();
        if (name.isEmpty() || name.equals(".") || name.equals("..")) {
            name = "download";
        }
        return name;
    }

    private String saveBase64FileInternal(String rawName, String base64) throws IOException {
        byte[] bytes = Base64.decode(base64 == null ? "" : base64, Base64.DEFAULT);
        String name = sanitizeFileName(rawName);
        if (Build.VERSION.SDK_INT >= 29) {
            ContentValues values = new ContentValues();
            values.put(MediaStore.Downloads.DISPLAY_NAME, name);
            values.put(MediaStore.Downloads.MIME_TYPE, "application/octet-stream");
            values.put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS + "/CryHub");
            values.put(MediaStore.Downloads.IS_PENDING, 1);
            Uri item = getContentResolver().insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values);
            if (item == null) {
                throw new IOException("无法创建下载文件");
            }
            try (OutputStream out = getContentResolver().openOutputStream(item)) {
                if (out == null) {
                    throw new IOException("无法写入下载文件");
                }
                out.write(bytes);
            }
            ContentValues done = new ContentValues();
            done.put(MediaStore.Downloads.IS_PENDING, 0);
            getContentResolver().update(item, done, null, null);
            return Environment.DIRECTORY_DOWNLOADS + "/CryHub/" + name;
        }
        File dir = new File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS), "CryHub");
        if (!dir.exists() && !dir.mkdirs()) {
            throw new IOException("无法创建下载目录");
        }
        File file = new File(dir, name);
        try (FileOutputStream out = new FileOutputStream(file)) {
            out.write(bytes);
        }
        try {
            MediaScannerConnection.scanFile(this, new String[]{file.getAbsolutePath()}, null, null);
        } catch (Exception ignored) {
            // ignore
        }
        return Environment.DIRECTORY_DOWNLOADS + "/CryHub/" + name;
    }
}
