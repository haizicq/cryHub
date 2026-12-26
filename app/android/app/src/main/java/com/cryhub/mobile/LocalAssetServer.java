package com.cryhub.mobile;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * 极简本机静态资产 HTTP 服务（仅监听 127.0.0.1，纯 JDK，无第三方依赖）。
 *
 * 用途：WebView 页面必须加载自受信任的来源才能使用 IndexedDB / WASM；
 * 而加载自 https 页面时 Chromium 会把 ws:// 明文 WebSocket 当作混合内容直接拦截，
 * 导致局域网 ws:// 中继无法连接。改用固定端口的 http://127.0.0.1 来源，
 * 既是安全上下文（回环地址受信任），又不受混合内容限制。
 *
 * 只提供 GET/HEAD，仅暴露 assets/www 下的文件；路径穿越一律 404。
 */
public final class LocalAssetServer {
    public interface Opener {
        InputStream open(String path) throws IOException;
    }

    private static final int MAX_REQUEST_HEADER = 16 * 60;

    private final ServerSocket serverSocket;
    private final Opener opener;
    private final ExecutorService pool = Executors.newCachedThreadPool();
    private volatile boolean closed;

    public LocalAssetServer(String host, int port, Opener opener) throws IOException {
        this.opener = opener;
        this.serverSocket = new ServerSocket();
        this.serverSocket.setReuseAddress(true);
        this.serverSocket.bind(new InetSocketAddress(InetAddress.getByName(host), port), 64);
        Thread acceptThread = new Thread(this::acceptLoop, "cryhub-assets-accept");
        acceptThread.setDaemon(true);
        acceptThread.start();
    }

    public int getPort() {
        return serverSocket.getLocalPort();
    }

    public void close() {
        closed = true;
        try {
            serverSocket.close();
        } catch (IOException ignored) {
            // ignore
        }
        pool.shutdownNow();
    }

    private void acceptLoop() {
        while (!closed) {
            try {
                Socket socket = serverSocket.accept();
                pool.execute(() -> handle(socket));
            } catch (IOException e) {
                if (closed) {
                    return;
                }
            } catch (RuntimeException e) {
                if (closed) {
                    return;
                }
            }
        }
    }

    private void handle(Socket socket) {
        try (Socket s = socket) {
            s.setSoTimeout(5000);
            InputStream in = s.getInputStream();
            String head = readHead(in);
            if (head == null) {
                return;
            }
            String requestLine = head;
            int lineEnd = head.indexOf('\n');
            if (lineEnd >= 0) {
                requestLine = head.substring(0, lineEnd);
            }
            if (requestLine.endsWith("\r")) {
                requestLine = requestLine.substring(0, requestLine.length() - 1);
            }
            String[] parts = requestLine.split(" ");
            if (parts.length < 2) {
                writeResponse(s.getOutputStream(), 400, "Bad Request", "text/plain; charset=utf-8", new byte[0], false);
                return;
            }
            String method = parts[0];
            boolean isHead = "HEAD".equalsIgnoreCase(method);
            if (!isHead && !"GET".equalsIgnoreCase(method)) {
                writeResponse(s.getOutputStream(), 405, "Method Not Allowed", "text/plain; charset=utf-8", new byte[0], false);
                return;
            }
            String target = parts[1];
            int query = target.indexOf('?');
            if (query >= 0) {
                target = target.substring(0, query);
            }
            String rel = normalizePath(target);
            if (rel == null) {
                writeResponse(s.getOutputStream(), 403, "Forbidden", "text/plain; charset=utf-8", new byte[0], isHead);
                return;
            }
            byte[] body;
            try (InputStream asset = opener.open(rel)) {
                body = readAll(asset);
            } catch (IOException notFound) {
                byte[] text = ("404 " + rel).getBytes(StandardCharsets.UTF_8);
                writeResponse(s.getOutputStream(), 404, "Not Found", "text/plain; charset=utf-8", text, isHead);
                return;
            }
            String mime = mimeTypeOf(rel);
            writeResponse(s.getOutputStream(), 200, "OK", mime, body, isHead);
        } catch (IOException ignored) {
            // 客户端提前断开等，忽略
        } catch (RuntimeException ignored) {
            // 忽略单个请求异常，服务继续
        }
    }

    private static String readHead(InputStream in) throws IOException {
        ByteArrayOutputStream buf = new ByteArrayOutputStream();
        int state = 0;
        while (state < 4) {
            int b = in.read();
            if (b < 0) {
                return buf.size() == 0 ? null : buf.toString("UTF-8");
            }
            buf.write(b);
            if (buf.size() > MAX_REQUEST_HEADER) {
                break;
            }
            if ((state == 0 || state == 2) && b == '\r') {
                state += 1;
            } else if ((state == 1 || state == 3) && b == '\n') {
                state += 1;
            } else {
                state = (b == '\r') ? 1 : 0;
            }
        }
        return buf.toString("UTF-8");
    }

    private static String normalizePath(String target) {
        if (target == null || !target.startsWith("/")) {
            return null;
        }
        String decoded = percentDecode(target);
        if (decoded == null || decoded.indexOf('\\') >= 0 || decoded.indexOf('\0') >= 0) {
            return null;
        }
        String rel = decoded;
        while (rel.startsWith("/")) {
            rel = rel.substring(1);
        }
        if (rel.isEmpty()) {
            return "index.html";
        }
        for (String seg : rel.split("/", -1)) {
            if (seg.equals("..") || seg.equals(".")) {
                return null;
            }
        }
        return rel;
    }

    private static String percentDecode(String value) {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        int i = 0;
        int n = value.length();
        while (i < n) {
            char c = value.charAt(i);
            if (c == '%') {
                if (i + 2 >= n) {
                    return null;
                }
                int hi = Character.digit(value.charAt(i + 1), 16);
                int lo = Character.digit(value.charAt(i + 2), 16);
                if (hi < 0 || lo < 0) {
                    return null;
                }
                out.write((hi << 4) | lo);
                i += 3;
            } else if (c > 0x7f) {
                byte[] utf = String.valueOf(c).getBytes(StandardCharsets.UTF_8);
                out.write(utf, 0, utf.length);
                i += 1;
            } else {
                out.write(c);
                i += 1;
            }
        }
        return new String(out.toByteArray(), StandardCharsets.UTF_8);
    }

    private static byte[] readAll(InputStream in) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) >= 0) {
            out.write(buf, 0, n);
        }
        return out.toByteArray();
    }

    private static void writeResponse(OutputStream out, int code, String reason, String contentType,
                                      byte[] body, boolean headOnly) throws IOException {
        StringBuilder sb = new StringBuilder();
        sb.append("HTTP/1.1 ").append(code).append(' ').append(reason).append("\r\n");
        sb.append("Content-Type: ").append(contentType).append("\r\n");
        sb.append("Content-Length: ").append(body.length).append("\r\n");
        sb.append("Cache-Control: no-cache\r\n");
        sb.append("X-Content-Type-Options: nosniff\r\n");
        sb.append("Connection: close\r\n");
        sb.append("\r\n");
        out.write(sb.toString().getBytes(StandardCharsets.US_ASCII));
        if (!headOnly && body.length > 0) {
            out.write(body);
        }
        out.flush();
    }

    static String mimeTypeOf(String path) {
        String lower = path.toLowerCase();
        if (lower.endsWith(".html") || lower.endsWith(".htm")) return "text/html; charset=utf-8";
        if (lower.endsWith(".js") || lower.endsWith(".mjs")) return "application/javascript; charset=utf-8";
        if (lower.endsWith(".css")) return "text/css; charset=utf-8";
        if (lower.endsWith(".json") || lower.endsWith(".map")) return "application/json; charset=utf-8";
        if (lower.endsWith(".svg")) return "image/svg+xml";
        if (lower.endsWith(".png")) return "image/png";
        if (lower.endsWith(".jpg") || lower.endsWith(".jpeg")) return "image/jpeg";
        if (lower.endsWith(".gif")) return "image/gif";
        if (lower.endsWith(".webp")) return "image/webp";
        if (lower.endsWith(".ico")) return "image/x-icon";
        if (lower.endsWith(".wasm")) return "application/wasm";
        if (lower.endsWith(".woff2")) return "font/woff2";
        if (lower.endsWith(".woff")) return "font/woff";
        if (lower.endsWith(".ttf")) return "font/ttf";
        if (lower.endsWith(".txt") || lower.endsWith(".md")) return "text/plain; charset=utf-8";
        return "application/octet-stream";
    }
}
