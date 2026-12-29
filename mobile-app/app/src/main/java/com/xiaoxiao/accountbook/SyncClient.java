package com.xiaoxiao.accountbook;

import android.content.Context;
import android.content.SharedPreferences;
import android.os.Build;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.Map;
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
        prefs(ctx).edit().remove("token").remove("expires_at").remove("last_sync_at")
                .remove("last_pc_revision").remove("last_records_revision").apply();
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
            JSONObject push = syncRecordsInternal(ctx, null);
            out.put("push", push);
            out.put("applied", push.optBoolean("applied", false));
            if (push.optBoolean("ok", false)) {
                out.put("message", push.optString("message", "已连接 PC 端并完成同步"));
            } else {
                out.put("message", "已连接 PC 端，但首次同步失败：" + push.optString("message", "请稍后手动同步"));
            }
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
        if (m.contains("Broken pipe") || m.contains("Connection reset") || m.contains("EPIPE")) {
            return "同步连接中断，请重试";
        }
        return m;
    }

    // ---------- 推送 ----------

    // ---------- 双端同步记录表同步 ----------

    static JSONObject pushPending(Context ctx) {
        return syncRecordsInternal(ctx, null);
    }

    static JSONObject resolveConflict(Context ctx, String entityType, String entityUuid, String choice) {
        try {
            JSONArray resolutions = new JSONArray();
            JSONObject r = new JSONObject();
            r.put("entity_type", entityType);
            r.put("entity_uuid", entityUuid);
            r.put("choice", choice);
            resolutions.put(r);
            return syncRecordsInternal(ctx, resolutions);
        } catch (Exception e) {
            JSONObject out = new JSONObject();
            try {
                out.put("ok", false);
                out.put("message", friendly(e));
            } catch (Exception ignored) {
            }
            return out;
        }
    }

    private static JSONObject syncRecordsInternal(Context ctx, JSONArray resolutions) {
        JSONObject out = new JSONObject();
        try {
            if (!isPaired(ctx)) throw new Exception("请先连接 PC 端");
            SharedPreferences sp = prefs(ctx);
            String token = sp.getString("token", "");
            String base = baseUrl(ctx);
            Map<String, JSONObject> uploadMap = new java.util.LinkedHashMap<>();
            JSONArray latestAttachments = new JSONArray();
            JSONObject lastResp = null;
            boolean appliedAny = false;
            boolean conflictsChanged = false;
            // 最多两轮：第一轮下发 PC 新记录，第二轮让 PC 收到 Android 已应用的确认并清掉 pending。
            for (int round = 0; round < 2; round++) {
                JSONObject body = new JSONObject();
                body.put("device_id", LocalApi.getDeviceId(ctx));
                body.put("records", LocalApi.exportSyncRecords(ctx));
                if (round == 0 && resolutions != null && resolutions.length() > 0) {
                    body.put("resolutions", resolutions);
                }
                HttpResult r = request("POST", base + "/sync/records", token, body, 5000, 30000);
                if (r.code == 401) {
                    clearPairing(ctx);
                    throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
                }
                if (r.code != 200) throw new Exception(errDetail(r.body, r.code));
                JSONObject resp = new JSONObject(r.body);
                JSONObject app = LocalApi.applyPcSyncResult(ctx, resp);
                appliedAny = appliedAny || app.optBoolean("changed", false);
                conflictsChanged = conflictsChanged || app.optBoolean("conflicts_changed", false);
                JSONArray ups = resp.optJSONArray("upload_attachments");
                if (ups != null) {
                    for (int i = 0; i < ups.length(); i++) {
                        JSONObject m = ups.optJSONObject(i);
                        if (m == null) continue;
                        String au = m.optString("attachment_uuid", "");
                        if (!au.isEmpty()) uploadMap.put(au, m);
                    }
                }
                JSONArray all = resp.optJSONArray("attachments");
                if (all != null) latestAttachments = all;
                lastResp = resp;
                JSONArray toAndroid = resp.optJSONArray("to_android");
                if (toAndroid == null || toAndroid.length() == 0) break;
            }
            int uploaded = 0, uploadFailed = 0;
            for (JSONObject meta : uploadMap.values()) {
                if (!isPaired(ctx)) break;
                String au = meta.optString("attachment_uuid", "");
                String tx = meta.optString("transaction_uuid", "");
                if (au.isEmpty() || tx.isEmpty()) continue;
                String path = LocalApi.attachmentFilePath(ctx, au);
                if (path == null || path.isEmpty()) continue;
                HttpResult ur = uploadAttachment(base, token, au, tx,
                        meta.optString("file_name", ""), meta.optString("mime_type", ""),
                        meta.optString("created_at", ""), new File(path));
                if (ur.code == 401) {
                    clearPairing(ctx);
                    throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
                }
                if (ur.code == 200) uploaded++; else uploadFailed++;
            }
            // 回拉 PC 端存在而本机缺失的附件文件。
            for (int i = 0; i < latestAttachments.length(); i++) {
                JSONObject meta = latestAttachments.optJSONObject(i);
                if (meta == null) continue;
                String au = meta.optString("attachment_uuid", "");
                if (au.isEmpty()) continue;
                if (LocalApi.hasLocalAttachmentFile(ctx, au)) continue;
                String txUuid = meta.optString("transaction_uuid", "");
                if (txUuid.isEmpty()) txUuid = meta.optString("transaction_sync_uuid", "");
                if (txUuid.isEmpty()) continue;
                if (!downloadAttachmentFile(ctx, token, base, meta)) break;
            }
            JSONObject resp = lastResp == null ? new JSONObject() : lastResp;
            JSONArray conflicts = resp.optJSONArray("conflicts");
            int conflictCount = conflicts == null ? 0 : conflicts.length();
            long rev = resp.optLong("records_revision", -1);
            SharedPreferences.Editor ed = sp.edit().putString("last_sync_at", LocalApi.nowISO());
            if (rev >= 0) ed.putLong("last_records_revision", rev);
            ed.apply();
            out.put("ok", true);
            out.put("applied", appliedAny);
            out.put("conflicts_changed", conflictsChanged);
            out.put("conflicts", conflictCount);
            out.put("uploaded", uploaded);
            out.put("upload_failed", uploadFailed);
            if (conflictCount > 0) {
                out.put("message", "同步完成，存在 " + conflictCount + " 条冲突记录需要手动处理");
            } else if (appliedAny) {
                out.put("message", "同步完成，已合并双端最新数据");
            } else {
                out.put("message", "同步完成，双端数据一致");
            }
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

    private static boolean downloadAttachmentFile(Context ctx, String token, String base, JSONObject meta) throws Exception {
        String attUuid = meta.optString("attachment_uuid", "");
        String fileName = meta.optString("file_name", "");
        File target = LocalApi.attachmentSyncTargetFile(ctx, attUuid, fileName);
        File tmp = new File(target.getAbsolutePath() + ".part");
        HttpURLConnection conn = (HttpURLConnection) new URL(base + "/sync/attachments/download?uuid="
                + URLEncoder.encode(attUuid, "UTF-8")).openConnection();
        try {
            conn.setRequestMethod("GET");
            conn.setConnectTimeout(5000);
            conn.setReadTimeout(60000);
            conn.setRequestProperty("Authorization", "Bearer " + token);
            int code = conn.getResponseCode();
            if (code == 401) {
                clearPairing(ctx);
                throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
            }
            if (code == 200) {
                File parent = tmp.getParentFile();
                if (parent != null && !parent.exists()) parent.mkdirs();
                try (InputStream in = conn.getInputStream(); OutputStream os = new java.io.FileOutputStream(tmp)) {
                    byte[] buf = new byte[8192];
                    int n;
                    while ((n = in.read(buf)) > 0) os.write(buf, 0, n);
                    os.flush();
                }
                if (target.exists() && !target.delete()) throw new Exception("附件保存失败");
                if (!tmp.renameTo(target)) {
                    if (tmp.exists()) tmp.delete();
                    throw new Exception("附件保存失败");
                }
                return true;
            }
            if (code == 404) {
                Log.w(TAG, "attachment missing on PC, skip uuid=" + attUuid);
                return true;
            }
            return false;
        } finally {
            conn.disconnect();
            if (tmp.exists()) tmp.delete();
        }
    }

    private static HttpResult readResult(HttpURLConnection conn) throws Exception {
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

    // 以原始二进制请求体上传单个附件到 PC 端。
    private static HttpResult uploadAttachment(String base, String token, String attachmentUuid, String transactionUuid,
                                               String fileName, String mime, String createdAt, File file) throws Exception {
        HttpURLConnection conn = (HttpURLConnection) new URL(base + "/sync/attachments/upload").openConnection();
        conn.setRequestMethod("POST");
        conn.setConnectTimeout(5000);
        conn.setReadTimeout(60000);
        conn.setDoOutput(true);
        conn.setFixedLengthStreamingMode(file.length());
        conn.setRequestProperty("Content-Type", "application/octet-stream");
        conn.setRequestProperty("Authorization", "Bearer " + token);
        conn.setRequestProperty("X-Attachment-UUID", attachmentUuid == null ? "" : attachmentUuid);
        conn.setRequestProperty("X-Transaction-UUID", transactionUuid == null ? "" : transactionUuid);
        conn.setRequestProperty("X-Attachment-Name", URLEncoder.encode(fileName == null ? "" : fileName, "UTF-8"));
        conn.setRequestProperty("X-Attachment-Mime", URLEncoder.encode(mime == null ? "" : mime, "UTF-8"));
        conn.setRequestProperty("X-Attachment-Created-At", createdAt == null ? "" : createdAt);
        try (OutputStream os = conn.getOutputStream(); InputStream in = new FileInputStream(file)) {
            byte[] buf = new byte[8192];
            int n;
            while ((n = in.read(buf)) > 0) os.write(buf, 0, n);
            os.flush();
        }
        return readResult(conn);
    }

    // 附件上传前确保关联明细已存在于 PC 端：以明细 sync_uuid 补发 transaction.create，PC 端按 sync_uuid 幂等去重。
    private static void ensureAttachmentTransaction(Context ctx, String token, String base, JSONObject p) throws Exception {
        JSONObject payload = p.optJSONObject("payload");
        if (payload == null) return;
        String txUuid = payload.optString("transaction_uuid", "");
        if (txUuid.isEmpty()) return;
        JSONObject txPayload = LocalApi.transactionPayloadBySyncUuid(ctx, txUuid);
        if (txPayload == null) return;
        JSONObject ev = new JSONObject();
        ev.put("uuid", txUuid);
        ev.put("type", "transaction.create");
        ev.put("occurred_at", p.optString("occurred_at", LocalApi.nowISO()));
        ev.put("payload", txPayload);
        JSONObject body = new JSONObject();
        body.put("device_id", LocalApi.getDeviceId(ctx));
        body.put("batch_id", UUID.randomUUID().toString());
        body.put("events", new JSONArray().put(ev));
        HttpResult r = request("POST", base + "/sync/push", token, body);
        if (r.code == 401) {
            clearPairing(ctx);
            throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
        }
        if (r.code != 200) throw new Exception(errDetail(r.body, r.code));
    }

    private static JSONObject uploadResultForEvent(Context ctx, String token, String base, JSONObject p) throws Exception {
        JSONObject payload = p.optJSONObject("payload");
        if (payload == null) payload = new JSONObject();
        String attachmentUuid = payload.optString("attachment_uuid", "");
        String transactionUuid = payload.optString("transaction_uuid", "");
        JSONObject res = new JSONObject();
        res.put("uuid", p.optString("uuid", ""));
        res.put("type", p.optString("type", "attachment.add"));
        if (attachmentUuid.isEmpty() || transactionUuid.isEmpty()) {
            res.put("result", "rejected");
            res.put("note", "附件同步参数不完整");
            return res;
        }
        String path = LocalApi.attachmentFilePath(ctx, attachmentUuid);
        if (path == null || path.isEmpty()) {
            res.put("result", "accepted");
            res.put("note", "附件已在本地删除");
            return res;
        }
        HttpResult r = uploadAttachment(base, token, attachmentUuid, transactionUuid,
                payload.optString("file_name", ""), payload.optString("mime_type", ""),
                payload.optString("created_at", ""), new File(path));
        if (r.code == 401) {
            clearPairing(ctx);
            throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
        }
        if (r.code == 200) {
            boolean duplicate = false;
            try {
                duplicate = new JSONObject(r.body).optBoolean("duplicate", false);
            } catch (Exception ignored) {
            }
            res.put("result", duplicate ? "duplicate" : "accepted");
            res.put("note", "");
        } else {
            res.put("result", "rejected");
            res.put("note", errDetail(r.body, r.code));
        }
        return res;
    }

    private static boolean uploadSnapshotAttachment(Context ctx, String token, String base, JSONObject meta) {
        try {
            String attachmentUuid = meta.optString("attachment_uuid", "");
            String transactionUuid = meta.optString("transaction_sync_uuid", "");
            if (attachmentUuid.isEmpty() || transactionUuid.isEmpty()) return true;
            String path = LocalApi.attachmentFilePath(ctx, attachmentUuid);
            if (path == null || path.isEmpty()) return true;
            HttpResult r = uploadAttachment(base, token, attachmentUuid, transactionUuid,
                    meta.optString("file_name", ""), meta.optString("mime_type", ""),
                    meta.optString("created_at", ""), new File(path));
            if (r.code == 401) {
                clearPairing(ctx);
                return false;
            }
            return r.code == 200;
        } catch (Exception e) {
            return false;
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
    // 携带 PC 端下发的命令（如「从Android端初始化」）以及 PC 端账本数据版本号。
    // 若 PC 版本号变化或本机存在待同步数据，则先推送到 PC，再回拉 PC 全量快照（以 PC 为中心）。
    // 返回 true 表示本地账本已被 PC 快照更新，界面需要刷新。
    static boolean heartbeat(Context ctx) {
        if (!isPaired(ctx)) return false;
        boolean applied = false;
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
                } else {
                    long pcRecRev = sd.optLong("records_revision", -1);
                    long localRecRev = prefs(ctx).getLong("last_records_revision", -1);
                    boolean pending = LocalApi.pendingCount(ctx) > 0;
                    if (pending || (pcRecRev >= 0 && pcRecRev != localRecRev)) {
                        JSONObject res = syncRecordsInternal(ctx, null);
                        applied = res.optBoolean("applied", false) || res.optBoolean("conflicts_changed", false);
                    }
                }
            }
        } catch (Exception ignored) {
        }
        return applied;
    }

    // 回拉 PC 全量快照：先下载缺失的附件文件，再整体覆盖本地账本，最后记录 PC 数据版本号。
    private static JSONObject pullFullSnapshot(Context ctx, String token, String base) throws Exception {
        HttpResult r = request("GET", base + "/sync/snapshot", token, null, 5000, 20000);
        if (r.code == 401) {
            clearPairing(ctx);
            throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
        }
        if (r.code != 200) throw new Exception(errDetail(r.body, r.code));
        JSONObject snap = new JSONObject(r.body);
        downloadSnapshotAttachments(ctx, token, base, snap);
        LocalApi.applySnapshot(ctx, snap);
        SharedPreferences.Editor ed = prefs(ctx).edit().putString("last_sync_at", LocalApi.nowISO());
        long rev = snap.optLong("revision", -1);
        if (rev >= 0) ed.putLong("last_pc_revision", rev);
        long recRev = snap.optLong("records_revision", -1);
        if (recRev >= 0) ed.putLong("last_records_revision", recRev);
        ed.apply();
        return snap;
    }

    // 下载 PC 快照中本地缺少的附件；PC 端已不存在的附件（404）从快照中剔除，避免产生无效记录。
    private static void downloadSnapshotAttachments(Context ctx, String token, String base, JSONObject snap) throws Exception {
        JSONArray atts = snap.optJSONArray("attachments");
        if (atts == null || atts.length() == 0) return;
        JSONArray kept = new JSONArray();
        for (int i = 0; i < atts.length(); i++) {
            JSONObject meta = atts.optJSONObject(i);
            if (meta == null) continue;
            String attUuid = meta.optString("attachment_uuid", "");
            String txUuid = meta.optString("transaction_sync_uuid", "");
            if (attUuid.isEmpty() || txUuid.isEmpty()) continue;
            if (LocalApi.hasLocalAttachmentFile(ctx, attUuid)) {
                kept.put(meta);
                continue;
            }
            String fileName = meta.optString("file_name", "");
            File target = LocalApi.attachmentSyncTargetFile(ctx, attUuid, fileName);
            File tmp = new File(target.getAbsolutePath() + ".part");
            HttpURLConnection conn = (HttpURLConnection) new URL(base + "/sync/attachments/download?uuid="
                    + URLEncoder.encode(attUuid, "UTF-8")).openConnection();
            try {
                conn.setRequestMethod("GET");
                conn.setConnectTimeout(5000);
                conn.setReadTimeout(60000);
                conn.setRequestProperty("Authorization", "Bearer " + token);
                int code = conn.getResponseCode();
                if (code == 401) {
                    clearPairing(ctx);
                    throw new Exception("设备连接已过期或被 PC 端断开，请重新配对");
                }
                if (code == 200) {
                    File parent = tmp.getParentFile();
                    if (parent != null && !parent.exists()) parent.mkdirs();
                    try (InputStream in = conn.getInputStream(); OutputStream os = new java.io.FileOutputStream(tmp)) {
                        byte[] buf = new byte[8192];
                        int n;
                        while ((n = in.read(buf)) > 0) os.write(buf, 0, n);
                        os.flush();
                    }
                    if (target.exists() && !target.delete()) {
                        throw new Exception("附件保存失败");
                    }
                    if (!tmp.renameTo(target)) {
                        if (tmp.exists()) tmp.delete();
                        throw new Exception("附件保存失败");
                    }
                    kept.put(meta);
                } else if (code == 404) {
                    Log.w(TAG, "attachment missing on PC, skip uuid=" + attUuid);
                } else {
                    throw new Exception("下载附件失败：HTTP " + code);
                }
            } finally {
                conn.disconnect();
                if (tmp.exists()) tmp.delete();
            }
        }
        snap.put("attachments", kept);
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
                boolean attachmentsOk = true;
                JSONArray attachments = snap.optJSONArray("attachments");
                if (attachments != null) {
                    for (int i = 0; i < attachments.length(); i++) {
                        JSONObject meta = attachments.optJSONObject(i);
                        if (meta == null) continue;
                        if (!uploadSnapshotAttachment(ctx, token, baseUrl(ctx), meta)) attachmentsOk = false;
                        if (!isPaired(ctx)) break;
                    }
                }
                if (attachmentsOk) {
                    LocalApi.markAllQueueSynced(ctx);
                    LocalApi.resetSyncBaselineAfterSnapshot(ctx);
                    SharedPreferences.Editor ed = sp.edit().putString("last_export_command", requestId)
                            .putString("last_sync_at", LocalApi.nowISO());
                    // 对齐 PC 端最新数据版本，避免心跳立即把刚上传的数据再回拉一遍。
                    try {
                        HttpResult st = request("GET", baseUrl(ctx) + "/sync/status", token, null, 3000, 5000);
                        if (st.code == 200) {
                            JSONObject sd = new JSONObject(st.body);
                            String exp = sd.optString("expires_at", "");
                            if (exp.length() > 0) ed.putString("expires_at", exp);
                            long rev = sd.optLong("revision", -1);
                            if (rev >= 0) ed.putLong("last_pc_revision", rev);
                            long recRev = sd.optLong("records_revision", -1);
                            if (recRev >= 0) ed.putLong("last_records_revision", recRev);
                        }
                    } catch (Exception ignored) {
                    }
                    ed.apply();
                }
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
            JSONObject snap = pullFullSnapshot(ctx, token, baseUrl(ctx));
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