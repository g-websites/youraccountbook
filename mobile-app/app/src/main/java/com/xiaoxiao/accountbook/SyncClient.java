package com.xiaoxiao.accountbook;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Build;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.UUID;

/**
 * 移动端 ↔ PC 端 /sync/* 同步客户端（配对、队列推送、从 PC 初始化）。
 * 连接信息保存在 SharedPreferences，令牌过期或被 PC 断开后需重新配对。
 */
public class SyncClient {

    static final String PREFS = "sync_prefs";
    static final String TAG = "SyncClient";

    static SharedPreferences prefs(Context ctx) {
        return ctx.getApplicationContext().getSharedPreferences(PREFS, Context.MODE_PRIVATE);
    }

    static String deviceName(Context ctx) {
        String n = prefs(ctx).getString("device_name", "");
        if (n == null || n.isEmpty()) {
            n = "Android " + (Build.MODEL == null ? "" : Build.MODEL);
        }
        return n;
    }

    static boolean isPaired(Context ctx) {
        String token = prefs(ctx).getString("token", "");
        return token != null && !token.isEmpty();
    }

    static String baseUrl(Context ctx) {
        String host = prefs(ctx).getString("host", "");
        String port = prefs(ctx).getString("port", "8765");
        if (host == null || host.isEmpty()) return "";
        return "http://" + host + ":" + port;
    }

    static JSONObject info(Context ctx) {
        SharedPreferences sp = prefs(ctx);
        JSONObject o = new JSONObject();
        try {
            o.put("paired", isPaired(ctx));
            o.put("host", sp.getString("host", ""));
            o.put("port", sp.getString("port", "8765"));
            o.put("device_id", LocalApi.getDeviceId(ctx));
            o.put("device_name", deviceName(ctx));
            o.put("expires_at", sp.getString("expires_at", ""));
            o.put("last_sync_at", sp.getString("last_sync_at", ""));
            JSONObject q = LocalApi.queueStats(ctx);
            o.put("pending", q.optInt("pending"));
            o.put("failed", q.optInt("failed"));
            o.put("synced", q.optInt("synced"));
        } catch (Exception e) {
            Log.w(TAG, "info error", e);
        }
        return o;
    }

    static void clearPairing(Context ctx) {
        prefs(ctx).edit().remove("token").remove("expires_at").remove("last_sync_at").apply();
    }

    // ---------- HTTP ----------

    static class HttpResult {
        int code;
        String body;
    }

    private static HttpResult request(String method, String urlStr, String authToken, JSONObject body) throws Exception {
        return request(method, urlStr, authToken, body, 4000, 8000);
    }

    private static HttpResult request(String method, String urlStr, String authToken, JSONObject body, int connectMs, int readMs) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(urlStr).openConnection();
        conn.setRequestMethod(method);
        conn.setConnectTimeout(connectMs);
        conn.setReadTimeout(readMs);
        conn.setRequestProperty("Accept", "application/json");
        if (authToken != null && !authToken.isEmpty()) {
            conn.setRequestProperty("Authorization", "Bearer " + authToken);
        }
        if (body != null) {
            conn.setDoOutput(true);
            conn.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            try (OutputStream os = conn.getOutputStream()) {
                os.write(body.toString().getBytes(StandardCharsets.UTF_8));
            }
        }
        HttpResult r = new HttpResult();
        r.code = conn.getResponseCode();
        InputStream is = r.code >= 200 && r.code < 400 ? conn.getInputStream() : conn.getErrorStream();
        if (is != null) {
            try (InputStream in = is; ByteArrayOutputStream bos = new ByteArrayOutputStream()) {
                byte[] buf = new byte[4096];
                int n;
                while ((n = in.read(buf)) > 0) bos.write(buf, 0, n);
                r.body = bos.toString("UTF-8");
            }
        } else {
            r.body = "";
        }
        conn.disconnect();
        return r;
    }

    private static String errDetail(String body, int code) {
        try {
            JSONObject o = new JSONObject(body);
            if (o.has("detail")) return o.getString("detail");
            if (o.has("message")) return o.getString("message");
        } catch (Exception ignored) {
        }
        if (code == 401) return "设备未授权或已被吊销，请重新配对";
        return "HTTP " + code;
    }

    // ---------- 配对 ----------

    static JSONObject connect(Context ctx, String host, String port, String code, String name) {
        JSONObject out = new JSONObject();
        try {
            host = host == null ? "" : host.trim();
            port = port == null ? "" : port.trim();
            code = code == null ? "" : code.trim();
            name = name == null ? "" : name.trim();
            if (host.isEmpty()) throw new Exception("请输入 PC 端 IP 地址");
            if (host.startsWith("http://") || host.startsWith("https://")) {
                host = host.replaceFirst("^https?://", "");
            }
            if (host.contains(":")) {
                String[] parts = host.split(":", 2);
                host = parts[0];
                if (port.isEmpty()) port = parts[1];
            }
            if (port.isEmpty()) port = "8765";
            if (!port.matches("\\d+")) throw new Exception("端口格式不正确");
            if (code.isEmpty()) throw new Exception("请输入 6 位配对码");
            if (name.isEmpty()) name = "Android " + (Build.MODEL == null ? "" : Build.MODEL);

            JSONObject body = new JSONObject();
            body.put("device_id", LocalApi.getDeviceId(ctx));
            body.put("device_name", name);
            body.put("pairing_code", code);
            HttpResult r = request("POST", "http://" + host + ":" + port + "/sync/handshake", "", body);
            if (r.code != 200) {
                out.put("ok", false);
                out.put("message", errDetail(r.body, r.code));
                return out;
            }
            JSONObject data = new JSONObject(r.body);
            String token = data.optString("device_token", "");
            if (token.isEmpty()) throw new Exception("PC 端响应缺少令牌");
            prefs(ctx).edit()
                    .putString("host", host)
                    .putString("port", port)
                    .putString("token", token)
                    .putString("expires_at", data.optString("expires_at", ""))
                    .putString("device_name", name)
                    .apply();
            out.put("ok", true);
            out.put("message", "已连接 PC 端");
            out.put("expires_at", data.optString("expires_at", ""));
            // 连接成功后立即推送一次本地待同步数据
            JSONObject push = pushPending(ctx);
            out.put("push", push);
            return out;
        } catch (Exception e) {
            try {
                out.put("ok", false);
                out.put("message", friendly(e));
            } catch (Exception ignored) {
            }
            return out;
        }
    }

    private static String friendly(Exception e) {
        String m = e.getMessage();
        if (m == null) m = e.getClass().getSimpleName();
        if (m.contains("Failed to connect") || m.contains("Connection refused") || m.contains("ECONNREFUSED")) {
            return "无法连接 PC 端，请确认 PC 已开启同步通道且处于同一局域网";
        }
        if (m.contains("timeout") || m.contains("timed out")) return "连接超时，请检查 IP、端口与网络";
        return m;
    }

    // ---------- 推送 ----------

    static JSONObject pushPending(Context ctx) {
        JSONObject out = new JSONObject();
        int accepted = 0, duplicate = 0, rejected = 0, batches = 0;
        try {
            if (!isPaired(ctx)) throw new Exception("请先连接 PC 端");
            String token = prefs(ctx).getString("token", "");
            String url = baseUrl(ctx) + "/sync/push";
            while (batches < 50) {
                JSONArray pending = LocalApi.pendingEvents(ctx, 200);
                if (pending.length() == 0) break;
                JSONArray events = new JSONArray();
                for (int i = 0; i < pending.length(); i++) {
                    JSONObject p = pending.getJSONObject(i);
                    JSONObject ev = new JSONObject();
                    ev.put("uuid", p.getString("uuid"));
                    ev.put("type", p.getString("type"));
                    ev.put("occurred_at", p.getString("occurred_at"));
                    ev.put("payload", p.getJSONObject("payload"));
                    events.put(ev);
                }
                JSONObject body = new JSONObject();
                body.put("device_id", LocalApi.getDeviceId(ctx));
                body.put("batch_id", UUID.randomUUID().toString());
                body.put("events", events);
                HttpResult r = request("POST", url, token, body);
                if (r.code == 401) {
                    clearPairing(ctx);
                    throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
                }
                if (r.code != 200) throw new Exception(errDetail(r.body, r.code));
                JSONObject data = new JSONObject(r.body);
                JSONArray results = data.optJSONArray("results");
                if (results == null) results = new JSONArray();
                for (int i = 0; i < results.length(); i++) {
                    JSONObject rr = results.optJSONObject(i);
                    if (rr == null) continue;
                    String res = rr.optString("result");
                    if ("accepted".equals(res)) accepted++;
                    else if ("duplicate".equals(res)) duplicate++;
                    else rejected++;
                }
                LocalApi.markQueueResult(ctx, results);
                batches++;
                if (pending.length() < 200) break;
            }
            prefs(ctx).edit().putString("last_sync_at", LocalApi.nowISO()).apply();
            // 同步一次状态，刷新 PC 端可能调整过的连接有效期
            HttpResult st = request("GET", baseUrl(ctx) + "/sync/status", token, null);
            if (st.code == 401) {
                clearPairing(ctx);
                throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
            }
            if (st.code == 200) {
                JSONObject sd = new JSONObject(st.body);
                String exp = sd.optString("expires_at", "");
                if (exp.length() > 0) prefs(ctx).edit().putString("expires_at", exp).apply();
            }
            out.put("ok", true);
            out.put("accepted", accepted);
            out.put("duplicate", duplicate);
            out.put("rejected", rejected);
            out.put("pushed", accepted + duplicate + rejected);
            String msg;
            if (accepted + duplicate + rejected == 0) msg = "没有待同步的数据";
            else msg = "同步完成：成功 " + (accepted + duplicate) + " 条" + (rejected > 0 ? "，失败 " + rejected + " 条" : "");
            out.put("message", msg);
            return out;
        } catch (Exception e) {
            try {
                out.put("ok", false);
                out.put("message", friendly(e));
                out.put("accepted", accepted);
                out.put("rejected", rejected);
            } catch (Exception ignored) {
            }
            return out;
        }
    }

    // ---------- 在线/下线通知 ----------
    // 打开 APP（回到前台）时主动上报上线，手动退出/切到后台时主动上报下线；
    // PC 端 /sync/status 收到后会立即更新该设备的在线状态。
    static void sendPresence(Context ctx, boolean online) {
        if (!isPaired(ctx)) return;
        String token = prefs(ctx).getString("token", "");
        try {
            JSONObject body = new JSONObject();
            body.put("online", online);
            body.put("status", online ? "online" : "offline");
            // 短超时，避免退出 APP 时阻塞太久
            HttpResult st = request("POST", baseUrl(ctx) + "/sync/status", token, body, 1500, 2000);
            if (st.code == 401) {
                clearPairing(ctx);
            } else if (st.code == 200) {
                JSONObject sd = new JSONObject(st.body);
                String exp = sd.optString("expires_at", "");
                if (exp.length() > 0) prefs(ctx).edit().putString("expires_at", exp).apply();
            }
        } catch (Exception ignored) {
        }
    }

    // ---------- 在线心跳 ----------
    // 前台每 3 秒调用一次 /sync/status：PC 端据此把设备标为「在线」，同时刷新有效期，
    // 并携带 PC 端下发的命令（如「从Android端初始化」）。
    static void heartbeat(Context ctx) {
        if (!isPaired(ctx)) return;
        String token = prefs(ctx).getString("token", "");
        try {
            HttpResult st = request("GET", baseUrl(ctx) + "/sync/status", token, null);
            if (st.code == 401) {
                clearPairing(ctx);
            } else if (st.code == 200) {
                JSONObject sd = new JSONObject(st.body);
                String exp = sd.optString("expires_at", "");
                if (exp.length() > 0) prefs(ctx).edit().putString("expires_at", exp).apply();
                String cmd = sd.optString("command", "");
                if ("export_snapshot".equals(cmd)) {
                    uploadSnapshot(ctx, sd.optString("command_id", ""));
                }
            }
        } catch (Exception ignored) {
        }
    }

    // 响应 PC 端「从Android端初始化」命令：上传本机完整快照，PC 端会重置数据后用本机数据覆盖。
    private static void uploadSnapshot(Context ctx, String requestId) {
        if (requestId == null || requestId.isEmpty() || !isPaired(ctx)) return;
        SharedPreferences sp = prefs(ctx);
        if (requestId.equals(sp.getString("last_export_command", ""))) return;
        String token = sp.getString("token", "");
        try {
            JSONObject snap = LocalApi.exportSnapshot(ctx);
            snap.put("request_id", requestId);
            HttpResult r = request("POST", baseUrl(ctx) + "/sync/upload-snapshot", token, snap, 5000, 15000);
            if (r.code == 401) {
                clearPairing(ctx);
            } else if (r.code == 200) {
                LocalApi.markAllQueueSynced(ctx);
                sp.edit().putString("last_export_command", requestId)
                        .putString("last_sync_at", LocalApi.nowISO()).apply();
            }
        } catch (Exception ignored) {
        }
    }

    // ---------- 从 PC 初始化 ----------

    static JSONObject initFromPc(Context ctx) {
        JSONObject out = new JSONObject();
        try {
            if (!isPaired(ctx)) throw new Exception("请先连接 PC 端");
            String token = prefs(ctx).getString("token", "");
            HttpResult r = request("GET", baseUrl(ctx) + "/sync/snapshot", token, null);
            if (r.code == 401) {
                clearPairing(ctx);
                throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
            }
            if (r.code != 200) throw new Exception(errDetail(r.body, r.code));
            JSONObject snap = new JSONObject(r.body);
            LocalApi.applySnapshot(ctx, snap);
            prefs(ctx).edit().putString("last_sync_at", LocalApi.nowISO()).apply();
            out.put("ok", true);
            out.put("message", "已从 PC 端初始化本地数据");
            out.put("transactions", snap.optJSONArray("transactions") == null ? 0 : snap.optJSONArray("transactions").length());
            out.put("assets", snap.optJSONArray("assets") == null ? 0 : snap.optJSONArray("assets").length());
            return out;
        } catch (Exception e) {
            try {
                out.put("ok", false);
                out.put("message", friendly(e));
            } catch (Exception ignored) {
            }
            return out;
        }
    }
}