package com.xiaoxiao.accountbook;

import android.content.ContentResolver;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.database.sqlite.SQLiteOpenHelper;
import android.net.Uri;
import android.provider.OpenableColumns;
import android.util.Log;
import android.webkit.MimeTypeMap;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Date;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Iterator;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.UUID;

/**
 * 移动端本地账本：SQLite 存储 + 与 PC 端口径一致的业务规则，并对需要同步的改动写入 sync_queue。
 * 路由风格对齐 PC 端 /api/*，由 WebView JS 通过桥接同步调用。
 */
public class LocalApi {

    static final String DB_NAME = "accountbook.db";
    static final int DB_VERSION = 9;
    static final long MAX_ATTACHMENT_BYTES = 20L * 1024 * 1024;
    static final int MAX_ATTACHMENTS_PER_TX = 20;

    static final String[] DEFAULT_EXPENSE = {"购物", "餐饮", "交通", "居住", "医疗", "教育", "通讯", "娱乐", "其他"};
    static final String[] DEFAULT_INCOME = {"工资", "兼职", "其他"};

    static class ApiError extends Exception {
        ApiError(String msg) {
            super(msg);
        }
    }

    static class DbHelper extends SQLiteOpenHelper {
        DbHelper(Context ctx) {
            super(ctx, DB_NAME, null, DB_VERSION);
        }

        @Override
        public void onCreate(SQLiteDatabase db) {
            createTables(db);
        }

        @Override
        public void onUpgrade(SQLiteDatabase db, int oldVersion, int newVersion) {
            if (tableExists(db, "transaction_attachments") && !hasColumn(db, "transaction_attachments", "sync_uuid")) {
                db.execSQL("ALTER TABLE transaction_attachments ADD COLUMN sync_uuid TEXT");
            }
            if (tableExists(db, "assets")) {
                if (!hasColumn(db, "assets", "sync_opening_balance")) db.execSQL("ALTER TABLE assets ADD COLUMN sync_opening_balance REAL");
                if (!hasColumn(db, "assets", "sync_manual_delta")) db.execSQL("ALTER TABLE assets ADD COLUMN sync_manual_delta REAL NOT NULL DEFAULT 0");
                if (!hasColumn(db, "assets", "balance_pending")) db.execSQL("ALTER TABLE assets ADD COLUMN balance_pending INTEGER NOT NULL DEFAULT 0");
                if (!hasColumn(db, "assets", "balance_set_at")) db.execSQL("ALTER TABLE assets ADD COLUMN balance_set_at TEXT");
            }
            if (tableExists(db, "transactions")) {
                if (!hasColumn(db, "transactions", "sync_derived")) {
                    db.execSQL("ALTER TABLE transactions ADD COLUMN sync_derived INTEGER NOT NULL DEFAULT 0");
                }
                if (!hasColumn(db, "transactions", "time")) {
                    db.execSQL("ALTER TABLE transactions ADD COLUMN time TEXT");
                }
                if (!hasColumn(db, "transactions", "external_order_no")) {
                    db.execSQL("ALTER TABLE transactions ADD COLUMN external_order_no TEXT");
                }
            }
            createTables(db);
            if (oldVersion < 3) backfillAttachmentSync(db);
            if (oldVersion < 5) LedgerRebuild.migrateTransactionTimeV5(db);
            if (oldVersion < 8) LedgerRebuild.migrateDropAssetLedgersV8(db);
            if (oldVersion < 9) LedgerRebuild.migrateBalanceAnchorV9(db);
        }
    }

    private static boolean tableExists(SQLiteDatabase db, String table) {
        try (Cursor c = db.rawQuery("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?", new String[]{table})) {
            return c.moveToFirst();
        }
    }

    private static boolean hasColumn(SQLiteDatabase db, String table, String column) {
        try (Cursor c = db.rawQuery("PRAGMA table_info(" + table + ")", null)) {
            int idx = c.getColumnIndex("name");
            while (c.moveToNext()) {
                if (idx >= 0 && column.equals(c.getString(idx))) return true;
            }
        }
        return false;
    }

    private static void backfillAttachmentSync(SQLiteDatabase db) {
        try {
            List<String[]> rows = new ArrayList<>();
            try (Cursor c = db.rawQuery(
                    "SELECT a.id, a.file_name, a.mime_type, COALESCE(a.size, 0), COALESCE(a.created_at, ''), " +
                            "COALESCE(t.sync_uuid, ''), a.transaction_id " +
                            "FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id " +
                            "WHERE a.sync_uuid IS NULL OR a.sync_uuid = ''", null)) {
                while (c.moveToNext()) {
                    rows.add(new String[]{
                            String.valueOf(c.getLong(0)), c.getString(1), c.getString(2),
                            String.valueOf(c.getLong(3)), c.getString(4), c.getString(5),
                            String.valueOf(c.getLong(6))
                    });
                }
            }
            for (String[] row : rows) {
                long attId = Long.parseLong(row[0]);
                long txId = Long.parseLong(row[6]);
                String txUuid = row[5];
                if (txUuid == null || txUuid.isEmpty()) {
                    txUuid = UUID.randomUUID().toString();
                    ContentValues tv = new ContentValues();
                    tv.put("sync_uuid", txUuid);
                    db.update("transactions", tv, "id = ?", new String[]{String.valueOf(txId)});
                }
                String attUuid = UUID.randomUUID().toString();
                ContentValues av = new ContentValues();
                av.put("sync_uuid", attUuid);
                db.update("transaction_attachments", av, "id = ?", new String[]{String.valueOf(attId)});
                enqueue(db, attUuid, "attachment.add", attachmentPayload(
                        attUuid, txUuid, row[1], row[2], Long.parseLong(row[3]), row[4]));
            }
        } catch (Exception ignored) {
        }
    }

    private static void createTables(SQLiteDatabase db) {
        db.execSQL("CREATE TABLE IF NOT EXISTS transactions (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, category TEXT NOT NULL, " +
                "channel TEXT NOT NULL, amount REAL NOT NULL, note TEXT, date TEXT NOT NULL, time TEXT, " +
                "created_at TEXT, sync_uuid TEXT, sync_derived INTEGER NOT NULL DEFAULT 0, external_order_no TEXT)");
        db.execSQL("CREATE INDEX IF NOT EXISTS ix_transactions_sync_uuid ON transactions (sync_uuid)");
        db.execSQL("CREATE UNIQUE INDEX IF NOT EXISTS ux_transactions_external_order_no ON transactions (external_order_no) WHERE external_order_no IS NOT NULL AND external_order_no != ''");
        db.execSQL("CREATE TABLE IF NOT EXISTS assets (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, " +
                "balance REAL NOT NULL DEFAULT 0, note TEXT, created_at TEXT, sync_uuid TEXT, " +
                "sync_opening_balance REAL, sync_manual_delta REAL NOT NULL DEFAULT 0, balance_pending INTEGER NOT NULL DEFAULT 0, balance_set_at TEXT)");
        db.execSQL("CREATE TABLE IF NOT EXISTS transaction_attachments (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, transaction_id INTEGER NOT NULL, " +
                "file_name TEXT NOT NULL, stored_name TEXT NOT NULL, mime_type TEXT NOT NULL, " +
                "size INTEGER NOT NULL DEFAULT 0, created_at TEXT, sync_uuid TEXT)");
        db.execSQL("CREATE INDEX IF NOT EXISTS ix_transaction_attachments_tx ON transaction_attachments (transaction_id)");
        db.execSQL("CREATE INDEX IF NOT EXISTS ix_transaction_attachments_sync_uuid ON transaction_attachments (sync_uuid)");
        db.execSQL("CREATE TABLE IF NOT EXISTS sync_queue (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, uuid TEXT NOT NULL, type TEXT NOT NULL, " +
                "occurred_at TEXT NOT NULL, payload_json TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'pending', " +
                "note TEXT, created_at TEXT)");
        db.execSQL("CREATE TABLE IF NOT EXISTS sync_records (" +
                "entity_type TEXT NOT NULL, entity_uuid TEXT NOT NULL, action TEXT NOT NULL, " +
                "op_uuid TEXT NOT NULL, payload_json TEXT NOT NULL, pending INTEGER NOT NULL DEFAULT 0, " +
                "updated_at TEXT, PRIMARY KEY (entity_type, entity_uuid))");
        db.execSQL("CREATE INDEX IF NOT EXISTS ix_sync_records_pending ON sync_records (pending)");
        db.execSQL("CREATE TABLE IF NOT EXISTS sync_conflicts (" +
                "entity_type TEXT NOT NULL, entity_uuid TEXT NOT NULL, pc_action TEXT, pc_op_uuid TEXT, " +
                "pc_payload TEXT, android_action TEXT, android_op_uuid TEXT, android_payload TEXT, " +
                "pc_summary TEXT, android_summary TEXT, resolution TEXT DEFAULT '', detected_at TEXT, " +
                "PRIMARY KEY (entity_type, entity_uuid))");
        db.execSQL("CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT)");
    }

    static synchronized SQLiteDatabase open(Context ctx) {
        SQLiteDatabase db = new DbHelper(ctx.getApplicationContext()).getWritableDatabase();
        seedDefaults(db);
        if (getMeta(db, "sync_baseline_version") == null) {
            seedBaselineSyncRecords(db);
            setMeta(db, "sync_baseline_version", "1");
        }
        return db;
    }

    private static void seedDefaults(SQLiteDatabase db) {
        if (getMeta(db, "expense_categories") == null) {
            setMeta(db, "expense_categories", toJsonArray(DEFAULT_EXPENSE).toString());
        }
        if (getMeta(db, "income_categories") == null) {
            setMeta(db, "income_categories", toJsonArray(DEFAULT_INCOME).toString());
        }
        if (getMeta(db, "device_id") == null) {
            setMeta(db, "device_id", UUID.randomUUID().toString());
        }
    }

    static String getMeta(SQLiteDatabase db, String key) {
        try (Cursor c = db.rawQuery("SELECT value FROM meta WHERE key = ?", new String[]{key})) {
            return c.moveToFirst() ? c.getString(0) : null;
        }
    }

    static void setMeta(SQLiteDatabase db, String key, String value) {
        ContentValues v = new ContentValues();
        v.put("key", key);
        v.put("value", value);
        db.insertWithOnConflict("meta", null, v, SQLiteDatabase.CONFLICT_REPLACE);
    }

    private static JSONArray toJsonArray(String[] arr) {
        JSONArray a = new JSONArray();
        for (String s : arr) a.put(s);
        return a;
    }

    // ---------- 入口 ----------

    public static synchronized String handle(Context ctx, String method, String path, String body) {
        try {
            Object out = route(ctx.getApplicationContext(), method, path, body);
            return wrap(out);
        } catch (ApiError e) {
            return error(e.getMessage());
        } catch (Exception e) {
            return error("处理失败：" + e.getMessage());
        }
    }

    private static String wrap(Object out) {
        if (out instanceof JSONObject) return out.toString();
        if (out instanceof JSONArray) return out.toString();
        JSONObject o = new JSONObject();
        try {
            o.put("data", out == null ? JSONObject.NULL : out);
        } catch (Exception ignored) {
        }
        return o.toString();
    }

    private static String error(String msg) {
        JSONObject o = new JSONObject();
        try {
            o.put("error", msg == null ? "操作失败" : msg);
        } catch (Exception ignored) {
        }
        return o.toString();
    }

    private static Object route(Context ctx, String method, String path, String body) throws Exception {
        String p = path;
        String query = "";
        int qi = p.indexOf('?');
        if (qi >= 0) {
            query = p.substring(qi + 1);
            p = p.substring(0, qi);
        }
        JSONObject in = new JSONObject();
        if (body != null && !body.trim().isEmpty()) {
            String b = body.trim();
            if (b.startsWith("{")) in = new JSONObject(b);
            else {
                JSONObject tmp = new JSONObject();
                tmp.put("value", b);
                in = tmp;
            }
        }
        try (SQLiteDatabase db = open(ctx)) {
            if (p.equals("/api/config") && method.equals("GET")) return getConfig(db);
            if (p.equals("/api/config") && method.equals("PUT")) return putConfig(db, in);

            if (p.equals("/api/assets") && method.equals("GET")) return listAssets(db);
            if (p.equals("/api/assets") && method.equals("POST")) return createAsset(db, in);
            if (p.startsWith("/api/assets/") && p.endsWith("/ledger") && method.equals("GET")) {
                long id = Long.parseLong(p.split("/")[3]);
                return assetLedger(db, id, query);
            }
            if (p.startsWith("/api/assets/") && method.equals("PUT")) {
                long id = Long.parseLong(p.split("/")[3]);
                return updateAsset(db, id, in);
            }

            if (p.equals("/api/transactions") && method.equals("GET")) return listTransactions(db, query);
            if (p.equals("/api/transactions") && method.equals("POST")) return createTransaction(db, in);
            if (p.startsWith("/api/transactions/") && p.endsWith("/attachments")) {
                String[] segs = p.split("/");
                if (segs.length == 5) {
                    long txId = Long.parseLong(segs[3]);
                    if (method.equals("GET")) return listTransactionAttachments(db, txId);
                    if (method.equals("POST")) return attachStagedFiles(ctx, db, txId, in);
                }
            }
            if (p.startsWith("/api/transactions/") && method.equals("PUT")) {
                long id = Long.parseLong(p.split("/")[3]);
                return updateTransaction(db, id, in);
            }
            if (p.startsWith("/api/transactions/") && method.equals("DELETE")) {
                long id = Long.parseLong(p.split("/")[3]);
                return deleteTransaction(ctx, db, id);
            }
            if (p.equals("/api/attachments/staging/discard") && method.equals("POST")) return discardStagedAttachments(ctx, in);
            if (p.startsWith("/api/attachments/") && method.equals("DELETE")) {
                long id = Long.parseLong(p.split("/")[3]);
                return deleteAttachment(ctx, db, id);
            }

            if (p.equals("/api/stats") && method.equals("GET")) return stats(db, query);
            if (p.equals("/api/date-range") && method.equals("GET")) return dateRange(db);
            throw new ApiError("接口不存在：" + method + " " + p);
        }
    }

    // ---------- 业务工具 ----------

    static double round2(double v) {
        return Math.round(v * 100.0) / 100.0;
    }

    static String nowDB() {
        return new SimpleDateFormat("yyyy-MM-dd HH:mm:ss", Locale.CHINA).format(new Date());
    }

    static String nowISO() {
        return new SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss", Locale.CHINA).format(new Date());
    }

    static String today() {
        return new SimpleDateFormat("yyyy-MM-dd", Locale.CHINA).format(new Date());
    }

    static String resolveTransactionTime(String inTime, String date, String oldTime, String oldCreatedAt) {
        String norm = LedgerRebuild.normalizeTimeOfDay(inTime);
        if (norm != null && !norm.isEmpty()) return norm;
        String oldNorm = LedgerRebuild.normalizeTimeOfDay(oldTime);
        if (oldNorm != null && !oldNorm.isEmpty()) return oldNorm;
        String created = trim(oldCreatedAt);
        if (!created.isEmpty()) return LedgerRebuild.timePartFromCreated(created);
        if (trim(date).equals(today())) return LedgerRebuild.nowTimeDB();
        return "00:00:00";
    }

    static String inferAssetKind(String name) {
        if (name.contains("现金")) return "现金";
        if (name.contains("银行") || name.contains("卡")) return "银行卡";
        return "电子钱包";
    }

    private static String trim(String s) {
        return s == null ? "" : s.trim();
    }

    private static double toDouble(Object o, double def) {
        if (o == null || o == JSONObject.NULL) return def;
        if (o instanceof Number) return ((Number) o).doubleValue();
        try {
            return Double.parseDouble(String.valueOf(o));
        } catch (Exception e) {
            return def;
        }
    }

    private static JSONObject getConfig(SQLiteDatabase db) throws Exception {
        JSONObject o = new JSONObject();
        o.put("expense_categories", new JSONArray(getMeta(db, "expense_categories")));
        o.put("income_categories", new JSONArray(getMeta(db, "income_categories")));
        return o;
    }

    static JSONObject readConfig(Context ctx) {
        try (SQLiteDatabase db = open(ctx)) {
            return getConfig(db);
        } catch (Exception e) {
            return new JSONObject();
        }
    }

    private static JSONObject putConfig(SQLiteDatabase db, JSONObject in) throws Exception {
        db.beginTransaction();
        try {
            if (in.has("expense_categories")) {
                JSONArray arr = cleanList(in.getJSONArray("expense_categories"));
                if (arr.length() == 0) throw new ApiError("支出分类不能为空");
                setMeta(db, "expense_categories", arr.toString());
            }
            if (in.has("income_categories")) {
                JSONArray arr = cleanList(in.getJSONArray("income_categories"));
                if (arr.length() == 0) throw new ApiError("收入分类不能为空");
                setMeta(db, "income_categories", arr.toString());
            }
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
        return getConfig(db);
    }

    private static JSONArray cleanList(JSONArray arr) throws Exception {
        List<String> seen = new ArrayList<>();
        JSONArray out = new JSONArray();
        for (int i = 0; i < arr.length(); i++) {
            String s = trim(arr.optString(i));
            if (!s.isEmpty() && !seen.contains(s)) {
                seen.add(s);
                out.put(s);
            }
        }
        return out;
    }

    // ---------- 资产台账 ----------

    private static JSONObject assetJson(Cursor c) throws Exception {
        JSONObject o = new JSONObject();
        o.put("id", c.getLong(c.getColumnIndexOrThrow("id")));
        o.put("name", c.getString(c.getColumnIndexOrThrow("name")));
        o.put("kind", c.getString(c.getColumnIndexOrThrow("kind")));
        o.put("balance", round2(c.getDouble(c.getColumnIndexOrThrow("balance"))));
        o.put("note", c.isNull(c.getColumnIndexOrThrow("note")) ? "" : c.getString(c.getColumnIndexOrThrow("note")));
        o.put("created_at", c.isNull(c.getColumnIndexOrThrow("created_at")) ? "" : c.getString(c.getColumnIndexOrThrow("created_at")));
        o.put("sync_uuid", c.isNull(c.getColumnIndexOrThrow("sync_uuid")) ? "" : c.getString(c.getColumnIndexOrThrow("sync_uuid")));
        int pendingIdx = c.getColumnIndex("balance_pending");
        o.put("balance_pending", pendingIdx >= 0 && c.getInt(pendingIdx) != 0);
        int setAtIdx = c.getColumnIndex("balance_set_at");
        if (setAtIdx >= 0 && !c.isNull(setAtIdx)) {
            String setAt = LedgerRebuild.normalizeAnchor(c.getString(setAtIdx));
            if (!setAt.isEmpty()) o.put("balance_set_at", setAt);
        }
        return o;
    }

    private static JSONArray listAssets(SQLiteDatabase db) throws Exception {
        JSONArray arr = new JSONArray();
        try (Cursor c = db.rawQuery("SELECT id, name, kind, balance, note, created_at, sync_uuid, COALESCE(balance_pending, 0) AS balance_pending, balance_set_at FROM assets ORDER BY id", null)) {
            while (c.moveToNext()) arr.put(assetJson(c));
        }
        return arr;
    }

    private static JSONObject assetLedger(SQLiteDatabase db, long assetId) throws Exception {
        return assetLedger(db, assetId, "");
    }

    private static JSONObject assetLedger(SQLiteDatabase db, long assetId, String query) throws Exception {
        JSONObject out = new JSONObject();
        try (Cursor c = db.rawQuery("SELECT id, name, kind, balance, note, created_at, sync_uuid, COALESCE(balance_pending, 0) AS balance_pending, balance_set_at FROM assets WHERE id = ?", new String[]{String.valueOf(assetId)})) {
            if (!c.moveToFirst()) throw new ApiError("资产账户不存在");
            out.put("asset", assetJson(c));
        }
        Map<String, String> q = parseQuery(query);
        int page = 1, pageSize = 50;
        boolean paged = q.containsKey("page") || q.containsKey("page_size");
        if (q.containsKey("page")) {
            try { page = Math.max(1, Integer.parseInt(trim(q.get("page")))); } catch (Exception e) { throw new ApiError("页码参数不合法"); }
        }
        int total = 0;
        double changeTotal = 0;
        try (Cursor c = db.rawQuery(
                "SELECT COUNT(*), COALESCE(SUM(CASE WHEN t.kind = 'income' THEN t.amount ELSE -t.amount END), 0) " +
                        "FROM transactions t JOIN assets a ON a.name = t.channel WHERE a.id = ?",
                new String[]{String.valueOf(assetId)})) {
            if (c.moveToFirst()) { total = c.getInt(0); changeTotal = round2(c.getDouble(1)); }
        }
        int totalPages = total <= 0 ? 0 : (total + pageSize - 1) / pageSize;
        if (paged && page > Math.max(totalPages, 1)) page = Math.max(totalPages, 1);
        JSONArray items = new JSONArray();
        // 资产流水直接查询明细账本，不单独维护流水表。
        String sql = "SELECT t.id, t.kind, t.amount, COALESCE(t.note, ''), t.date, COALESCE(t.time, ''), COALESCE(t.created_at, ''), a.name " +
                "FROM transactions t JOIN assets a ON a.name = t.channel WHERE a.id = ? " +
                "ORDER BY t.date DESC, COALESCE(t.time, '') DESC, t.id DESC";
        if (paged) sql += " LIMIT " + pageSize + " OFFSET " + ((page - 1) * pageSize);
        try (Cursor c = db.rawQuery(sql, new String[]{String.valueOf(assetId)})) {
            while (c.moveToNext()) {
                long txId = c.getLong(0);
                String kind = c.getString(1);
                double change = round2(c.getDouble(2));
                if (!"income".equals(kind)) change = round2(-change);
                String note = c.getString(3);
                String date = c.getString(4);
                String txTime = c.getString(5);
                String createdAt = c.getString(6);
                JSONObject o = new JSONObject();
                o.put("id", txId);
                o.put("asset_id", assetId);
                o.put("asset_name", c.getString(7));
                o.put("change_amount", change);
                o.put("reason", note == null ? "" : note);
                o.put("ref_type", "transaction");
                o.put("ref_id", txId);
                o.put("created_at", LedgerRebuild.txOccurredAt(date, txTime, createdAt));
                items.put(o);
            }
        }
        out.put("items", items);
        out.put("total", total);
        out.put("page", page);
        out.put("page_size", pageSize);
        out.put("total_pages", totalPages);
        out.put("change_total", changeTotal);
        return out;
    }

    private static JSONObject createAsset(SQLiteDatabase db, JSONObject in) throws Exception {
        String name = trim(in.optString("name"));
        if (name.isEmpty()) throw new ApiError("请输入账户名称");
        if (name.length() > 30) throw new ApiError("账户名称不能超过 30 个字符");
        String kind = trim(in.optString("kind"));
        if (kind.isEmpty()) kind = inferAssetKind(name);
        double balance = round2(toDouble(in.opt("balance"), 0));
        boolean pending = in.optBoolean("balance_pending", false);
        String note = trim(in.optString("note"));
        db.beginTransaction();
        try {
            try (Cursor c = db.rawQuery("SELECT id FROM assets WHERE name = ?", new String[]{name})) {
                if (c.moveToFirst()) throw new ApiError("账户名称已存在");
            }
            String uuid = UUID.randomUUID().toString();
            String now = nowDB();
            ContentValues v = new ContentValues();
            v.put("name", name);
            v.put("kind", kind);
            v.put("note", note);
            v.put("created_at", now);
            v.put("sync_uuid", uuid);
            v.put("balance_pending", pending ? 1 : 0);
            if (pending) {
                v.put("balance", 0.0);
                v.put("sync_opening_balance", 0.0);
                v.putNull("balance_set_at");
            } else {
                v.put("balance", balance);
                v.put("sync_opening_balance", balance);
                v.put("balance_set_at", now);
            }
            v.put("sync_manual_delta", 0.0);
            long id = db.insertOrThrow("assets", null, v);
            upsertLocalAssetRecord(db, uuid);
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
        return assetLedgerByName(db, name);
    }

    private static JSONObject assetLedgerByName(SQLiteDatabase db, String name) throws Exception {
        try (Cursor c = db.rawQuery("SELECT id FROM assets WHERE name = ?", new String[]{name})) {
            if (!c.moveToFirst()) throw new ApiError("资产账户不存在");
            return assetLedger(db, c.getLong(0));
        }
    }

    private static JSONObject updateAsset(SQLiteDatabase db, long id, JSONObject in) throws Exception {
        String newKind;
        double oldBalance;
        double newBalance;
        String name;
        String note;
        String assetUuid;
        boolean pending;
        String oldAnchor = "";
        db.beginTransaction();
        try {
            try (Cursor c = db.rawQuery("SELECT name, kind, balance, note, COALESCE(sync_uuid, ''), COALESCE(balance_pending, 0), COALESCE(balance_set_at, '') FROM assets WHERE id = ?", new String[]{String.valueOf(id)})) {
                if (!c.moveToFirst()) throw new ApiError("资产账户不存在");
                name = c.getString(0);
                newKind = in.has("kind") && !trim(in.optString("kind")).isEmpty() ? trim(in.optString("kind")) : c.getString(1);
                oldBalance = round2(c.getDouble(2));
                note = in.has("note") ? trim(in.optString("note")) : (c.isNull(3) ? "" : c.getString(3));
                assetUuid = c.getString(4);
                pending = c.getInt(5) != 0;
                oldAnchor = LedgerRebuild.normalizeAnchor(c.getString(6));
            }
            if (assetUuid == null || assetUuid.isEmpty()) {
                assetUuid = UUID.randomUUID().toString();
            }
            boolean newPending = in.has("balance_pending") && in.optBoolean("balance_pending", false);
            newBalance = in.has("balance") ? round2(toDouble(in.opt("balance"), oldBalance)) : oldBalance;
            ContentValues v = new ContentValues();
            v.put("kind", newKind);
            v.put("note", note);
            v.put("sync_uuid", assetUuid);
            if (newPending) {
                v.put("balance", 0.0);
                v.put("balance_pending", 1);
                v.put("sync_opening_balance", 0.0);
                v.put("sync_manual_delta", 0.0);
                v.putNull("balance_set_at");
                db.update("assets", v, "id = ?", new String[]{String.valueOf(id)});
            } else if (pending || newBalance != oldBalance || oldAnchor.isEmpty()) {
                // 首次设置余额或手动调整余额：记录当前时刻为锚点，此前明细不再改变余额。
                v.put("balance", newBalance);
                v.put("balance_pending", 0);
                v.put("sync_opening_balance", newBalance);
                v.put("sync_manual_delta", 0.0);
                v.put("balance_set_at", nowDB());
                db.update("assets", v, "id = ?", new String[]{String.valueOf(id)});
                LedgerRebuild.rebuildAssetLedger(db, id);
            } else {
                db.update("assets", v, "id = ?", new String[]{String.valueOf(id)});
            }
            upsertLocalAssetRecord(db, assetUuid);
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
        return assetLedger(db, id);
    }

    // ---------- 明细账本 ----------

    private static JSONObject txJson(Cursor c) throws Exception {
        JSONObject o = new JSONObject();
        o.put("id", c.getLong(c.getColumnIndexOrThrow("id")));
        o.put("kind", c.getString(c.getColumnIndexOrThrow("kind")));
        o.put("category", c.getString(c.getColumnIndexOrThrow("category")));
        o.put("channel", c.getString(c.getColumnIndexOrThrow("channel")));
        o.put("amount", round2(c.getDouble(c.getColumnIndexOrThrow("amount"))));
        o.put("note", c.isNull(c.getColumnIndexOrThrow("note")) ? "" : c.getString(c.getColumnIndexOrThrow("note")));
        o.put("date", c.getString(c.getColumnIndexOrThrow("date")));
        o.put("time", c.isNull(c.getColumnIndexOrThrow("time")) ? "" : c.getString(c.getColumnIndexOrThrow("time")));
        o.put("created_at", c.isNull(c.getColumnIndexOrThrow("created_at")) ? "" : c.getString(c.getColumnIndexOrThrow("created_at")));
        o.put("sync_uuid", c.isNull(c.getColumnIndexOrThrow("sync_uuid")) ? "" : c.getString(c.getColumnIndexOrThrow("sync_uuid")));
        o.put("attachments", new JSONArray());
        return o;
    }

    private static Object listTransactions(SQLiteDatabase db, String query) throws Exception {
        Map<String, String> q = parseQuery(query);
        StringBuilder where = new StringBuilder(" WHERE 1=1");
        StringBuilder sql = new StringBuilder("SELECT id, kind, category, channel, amount, note, date, COALESCE(time, '') AS time, created_at, sync_uuid FROM transactions");
        List<String> args = new ArrayList<>();
        String kind = q.get("kind");
        if (kind != null && !kind.isEmpty() && !"all".equals(kind)) {
            where.append(" AND kind = ?");
            args.add(kind);
        }
        String cat = q.get("category");
        if (cat != null && !cat.isEmpty() && !"all".equals(cat)) {
            where.append(" AND category = ?");
            args.add(cat);
        }
        String channel = q.get("channel");
        if (channel != null && !channel.isEmpty() && !"all".equals(channel)) {
            where.append(" AND channel = ?");
            args.add(channel);
        }
        String start = q.get("start");
        if (start != null && !start.isEmpty()) {
            where.append(" AND date >= ?");
            args.add(start);
        }
        String end = q.get("end");
        if (end != null && !end.isEmpty()) {
            where.append(" AND date <= ?");
            args.add(end);
        }
        String kw = q.get("keyword");
        if (kw != null && !kw.isEmpty()) {
            where.append(" AND (note LIKE ? OR category LIKE ? OR channel LIKE ?)");
            String like = "%" + kw + "%";
            args.add(like);
            args.add(like);
            args.add(like);
        }
        String period = q.get("period");
        String dateKey = q.get("date_key");
        if (period != null && dateKey != null && !dateKey.isEmpty()) {
            if ("month".equals(period)) {
                where.append(" AND substr(date, 1, 7) = ?");
                args.add(dateKey.length() > 7 ? dateKey.substring(0, 7) : dateKey);
            } else if ("year".equals(period)) {
                where.append(" AND substr(date, 1, 4) = ?");
                args.add(dateKey.length() > 4 ? dateKey.substring(0, 4) : dateKey);
            }
        }
        sql.append(where).append(" ORDER BY date DESC, COALESCE(time, '') DESC, id DESC");
        boolean paged = q.containsKey("page") || q.containsKey("page_size");
        if (!paged) {
            JSONArray arr = new JSONArray();
            try (Cursor c = db.rawQuery(sql.toString(), args.toArray(new String[0]))) {
                while (c.moveToNext()) arr.put(fillAttachments(db, txJson(c)));
            }
            return arr;
        }
        int page = 1, pageSize = 50;
        if (q.containsKey("page")) {
            try { page = Math.max(1, Integer.parseInt(trim(q.get("page")))); } catch (Exception e) { throw new ApiError("页码参数不合法"); }
        }
        int total = 0;
        double incomeTotal = 0, expenseTotal = 0;
        try (Cursor c = db.rawQuery("SELECT COUNT(*), " +
                "COALESCE(SUM(CASE WHEN kind = 'income' THEN amount ELSE 0 END), 0), " +
                "COALESCE(SUM(CASE WHEN kind = 'expense' THEN amount ELSE 0 END), 0) FROM transactions" + where,
                args.toArray(new String[0]))) {
            if (c.moveToFirst()) {
                total = c.getInt(0);
                incomeTotal = round2(c.getDouble(1));
                expenseTotal = round2(c.getDouble(2));
            }
        }
        int totalPages = total <= 0 ? 0 : (total + pageSize - 1) / pageSize;
        if (page > Math.max(totalPages, 1)) page = Math.max(totalPages, 1);
        JSONArray arr = new JSONArray();
        List<String> pageArgs = new ArrayList<>(args);
        pageArgs.add(String.valueOf(pageSize));
        pageArgs.add(String.valueOf((page - 1) * pageSize));
        try (Cursor c = db.rawQuery(sql + " LIMIT ? OFFSET ?", pageArgs.toArray(new String[0]))) {
            while (c.moveToNext()) arr.put(fillAttachments(db, txJson(c)));
        }
        JSONObject out = new JSONObject();
        out.put("items", arr);
        out.put("total", total);
        out.put("page", page);
        out.put("page_size", pageSize);
        out.put("total_pages", totalPages);
        out.put("income_total", incomeTotal);
        out.put("expense_total", expenseTotal);
        return out;
    }

    private static JSONObject getTx(SQLiteDatabase db, long id) throws Exception {
        try (Cursor c = db.rawQuery("SELECT id, kind, category, channel, amount, note, date, COALESCE(time, '') AS time, created_at, sync_uuid FROM transactions WHERE id = ?", new String[]{String.valueOf(id)})) {
            if (!c.moveToFirst()) throw new ApiError("记录不存在");
            return fillAttachments(db, txJson(c));
        }
    }

    private static void validateTx(SQLiteDatabase db, String kind, String category, String channel, double amount, String date) throws Exception {
        if (!"income".equals(kind) && !"expense".equals(kind)) throw new ApiError("类型不正确");
        if (trim(category).isEmpty()) throw new ApiError("请选择分类");
        if (trim(channel).isEmpty()) throw new ApiError("请选择渠道账户");
        if (amount <= 0) throw new ApiError("请输入有效金额");
        if (date == null || !date.matches("\\d{4}-\\d{2}-\\d{2}")) throw new ApiError("请选择有效日期");
        try (Cursor c = db.rawQuery("SELECT 1 FROM assets WHERE name = ?", new String[]{channel})) {
            if (!c.moveToFirst()) throw new ApiError("资产账户“" + channel + "”不存在，请先在资产台账登记该账户");
        }
    }

    private static JSONObject createTransaction(SQLiteDatabase db, JSONObject in) throws Exception {
        String kind = trim(in.optString("kind"));
        String category = trim(in.optString("category"));
        String channel = trim(in.optString("channel"));
        double amount = round2(toDouble(in.opt("amount"), 0));
        String note = trim(in.optString("note"));
        String date = trim(in.optString("date"));
        if (date.isEmpty()) date = today();
        String timeInput = trim(in.optString("time"));
        if (LedgerRebuild.normalizeTimeOfDay(timeInput) == null) throw new ApiError("请选择有效记账时间");
        String txTime = resolveTransactionTime(timeInput, date, "", "");
        JSONObject created;
        db.beginTransaction();
        try {
            validateTx(db, kind, category, channel, amount, date);
            String uuid = UUID.randomUUID().toString();
            String now = nowDB();
            ContentValues v = new ContentValues();
            v.put("kind", kind);
            v.put("category", category);
            v.put("channel", channel);
            v.put("amount", amount);
            v.put("note", note);
            v.put("date", date);
            v.put("time", txTime);
            v.put("created_at", now);
            v.put("sync_uuid", uuid);
            long id = db.insertOrThrow("transactions", null, v);
            LedgerRebuild.rebuildAssetLedgerByName(db, channel);
            upsertLocalTransactionRecord(db, uuid, "upsert");
            db.setTransactionSuccessful();
            created = getTx(db, id);
        } finally {
            db.endTransaction();
        }
        return created;
    }

    private static JSONObject txPayload(String kind, String category, String channel, double amount, String note, String date, String time) throws Exception {
        JSONObject payload = new JSONObject();
        payload.put("kind", kind);
        payload.put("category", category);
        payload.put("channel", channel);
        payload.put("amount", round2(amount));
        payload.put("note", note == null ? "" : note);
        payload.put("date", date);
        payload.put("time", time == null ? "" : time);
        return payload;
    }

    private static JSONObject updateTransaction(SQLiteDatabase db, long id, JSONObject in) throws Exception {
        JSONObject updated;
        db.beginTransaction();
        try {
            JSONObject old = getTx(db, id);
            String kind = trim(in.optString("kind"));
            String category = trim(in.optString("category"));
            String channel = trim(in.optString("channel"));
            double amount = round2(toDouble(in.opt("amount"), 0));
            String note = trim(in.optString("note"));
            String date = trim(in.optString("date"));
            if (date.isEmpty()) date = old.optString("date");
            String timeInput = trim(in.optString("time"));
            if (LedgerRebuild.normalizeTimeOfDay(timeInput) == null) throw new ApiError("请选择有效记账时间");
            String txTime = resolveTransactionTime(timeInput, date, old.optString("time"), old.optString("created_at"));
            validateTx(db, kind, category, channel, amount, date);
            String oldUuid = old.optString("sync_uuid");
            if (oldUuid == null || oldUuid.isEmpty()) {
                oldUuid = UUID.randomUUID().toString();
            }
            String oldChannel = old.getString("channel");
            ContentValues v = new ContentValues();
            v.put("kind", kind);
            v.put("category", category);
            v.put("channel", channel);
            v.put("amount", amount);
            v.put("note", note);
            v.put("date", date);
            v.put("time", txTime);
            v.put("sync_uuid", oldUuid);
            db.update("transactions", v, "id = ?", new String[]{String.valueOf(id)});
            // 资产流水直接查询明细账本，这里只需校准受影响账户余额。
            LedgerRebuild.rebuildAssetLedgersForNames(db, oldChannel, channel);
            upsertLocalTransactionRecord(db, oldUuid, "upsert");
            db.setTransactionSuccessful();
            updated = getTx(db, id);
        } finally {
            db.endTransaction();
        }
        return updated;
    }

    private static JSONObject deleteTransaction(Context ctx, SQLiteDatabase db, long id) throws Exception {
        List<String> storedFiles = new ArrayList<>();
        db.beginTransaction();
        try {
            JSONObject old = getTx(db, id);
            String uuid = old.optString("sync_uuid");
            if (uuid == null || uuid.isEmpty()) uuid = UUID.randomUUID().toString();
            String oldChannel = old.getString("channel");
            storedFiles.addAll(storedNamesForTx(db, id));
            db.delete("transaction_attachments", "transaction_id = ?", new String[]{String.valueOf(id)});
            db.delete("transactions", "id = ?", new String[]{String.valueOf(id)});
            LedgerRebuild.rebuildAssetLedgerByName(db, oldChannel);
            upsertLocalTransactionRecord(db, uuid, "delete");
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
        cleanupStoredFiles(ctx, storedFiles);
        JSONObject o = new JSONObject();
        o.put("ok", true);
        return o;
    }

    // ---------- 统计报表 ----------

    private static JSONObject stats(SQLiteDatabase db, String query) throws Exception {
        Map<String, String> q = parseQuery(query);
        String period = q.getOrDefault("period", "month");
        String dateKey = q.getOrDefault("date_key", "");
        if (dateKey.isEmpty()) dateKey = "month".equals(period) ? today().substring(0, 7) : today().substring(0, 4);
        String start;
        String end;
        if ("month".equals(period)) {
            String ym = dateKey.length() >= 7 ? dateKey.substring(0, 7) : dateKey;
            start = ym + "-01";
            int y = Integer.parseInt(ym.substring(0, 4));
            int m = Integer.parseInt(ym.substring(5, 7));
            int last = lastDay(y, m);
            end = ym + "-" + String.format(Locale.CHINA, "%02d", last);
        } else {
            String year = dateKey.length() >= 4 ? dateKey.substring(0, 4) : dateKey;
            start = year + "-01-01";
            end = year + "-12-31";
        }
        double income = 0, expense = 0;
        int count = 0;
        Map<String, Double> categories = new TreeMap<>();
        Map<String, Double> incomeCategories = new TreeMap<>();
        Map<String, Double> channels = new TreeMap<>();
        Map<String, Double> incomeChannels = new TreeMap<>();
        Map<String, Double> expenseChannels = new TreeMap<>();
        try (Cursor c = db.rawQuery("SELECT kind, category, channel, amount FROM transactions WHERE date >= ? AND date <= ?", new String[]{start, end})) {
            while (c.moveToNext()) {
                String kind = c.getString(0);
                String category = c.getString(1);
                String channel = c.getString(2);
                double amount = c.getDouble(3);
                if (category == null || category.trim().isEmpty()) category = "未分类";
                count++;
                if ("income".equals(kind)) {
                    income += amount;
                    incomeCategories.put(category, incomeCategories.getOrDefault(category, 0.0) + amount);
                    incomeChannels.put(channel, incomeChannels.getOrDefault(channel, 0.0) + amount);
                } else if ("expense".equals(kind)) {
                    expense += amount;
                    categories.put(category, categories.getOrDefault(category, 0.0) + amount);
                    expenseChannels.put(channel, expenseChannels.getOrDefault(channel, 0.0) + amount);
                }
                channels.put(channel, channels.getOrDefault(channel, 0.0) + amount);
            }
        }
        JSONObject o = new JSONObject();
        o.put("income", round2(income));
        o.put("expense", round2(expense));
        o.put("balance", round2(income - expense));
        o.put("count", count);
        o.put("categories", mapJson(categories));
        o.put("income_categories", mapJson(incomeCategories));
        o.put("channels", mapJson(channels));
        o.put("income_channels", mapJson(incomeChannels));
        o.put("expense_channels", mapJson(expenseChannels));
        o.put("start", start);
        o.put("end", end);
        return o;
    }

    private static int lastDay(int y, int m) {
        java.util.Calendar cal = java.util.Calendar.getInstance();
        cal.set(y, m - 1, 1);
        return cal.getActualMaximum(java.util.Calendar.DAY_OF_MONTH);
    }

    private static JSONObject mapJson(Map<String, Double> map) throws Exception {
        JSONObject o = new JSONObject();
        for (Map.Entry<String, Double> e : map.entrySet()) o.put(e.getKey(), round2(e.getValue()));
        return o;
    }

    private static JSONObject dateRange(SQLiteDatabase db) throws Exception {
        String minMonth = null, maxMonth = null;
        List<String> months = new ArrayList<>();
        List<String> years = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT DISTINCT substr(date, 1, 7) AS m FROM transactions WHERE date IS NOT NULL AND date != '' ORDER BY m", null)) {
            while (c.moveToNext()) {
                String m = c.getString(0);
                months.add(m);
                if (minMonth == null) minMonth = m;
                maxMonth = m;
            }
        }
        try (Cursor c = db.rawQuery("SELECT DISTINCT substr(date, 1, 4) AS y FROM transactions WHERE date IS NOT NULL AND date != '' ORDER BY y DESC", null)) {
            while (c.moveToNext()) years.add(c.getString(0));
        }
        JSONObject o = new JSONObject();
        o.put("min_month", minMonth == null ? JSONObject.NULL : minMonth);
        o.put("max_month", maxMonth == null ? JSONObject.NULL : maxMonth);
        o.put("months", new JSONArray(months));
        o.put("years", new JSONArray(years));
        return o;
    }

    private static Map<String, String> parseQuery(String query) {
        Map<String, String> map = new TreeMap<>();
        if (query == null || query.isEmpty()) return map;
        for (String pair : query.split("&")) {
            int i = pair.indexOf('=');
            try {
                if (i >= 0) {
                    String k = java.net.URLDecoder.decode(pair.substring(0, i), "UTF-8");
                    String v = java.net.URLDecoder.decode(pair.substring(i + 1), "UTF-8");
                    map.put(k, v);
                }
            } catch (Exception ignored) {
            }
        }
        return map;
    }

    // ---------- 双端同步记录表（Android 端） ----------

    static String normTime(String s) {
        if (s == null) return nowDB();
        s = s.trim().replace('T', ' ');
        if (s.isEmpty()) return nowDB();
        return s.length() >= 19 ? s.substring(0, 19) : s;
    }

    static JSONObject buildTxSyncPayload(SQLiteDatabase db, String txUuid) throws Exception {
        try (Cursor c = db.rawQuery("SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, ''), sync_uuid, COALESCE(external_order_no, '') FROM transactions WHERE sync_uuid = ? LIMIT 1", new String[]{txUuid})) {
            if (!c.moveToFirst()) return null;
            String createdAt = normTime(c.getString(7));
            String txTime = LedgerRebuild.normalizeTimeOfDay(c.getString(6));
            if (txTime == null || txTime.isEmpty()) txTime = LedgerRebuild.timePartFromCreated(createdAt);
            JSONObject p = new JSONObject();
            p.put("sync_uuid", txUuid);
            p.put("kind", c.getString(0));
            p.put("category", c.getString(1));
            p.put("channel", c.getString(2));
            p.put("amount", round2(c.getDouble(3)));
            p.put("note", c.getString(4));
            p.put("date", c.getString(5));
            p.put("time", txTime);
            p.put("created_at", createdAt);
            String ext = c.getString(9);
            if (ext != null && !ext.trim().isEmpty()) p.put("external_order_no", ext.trim());
            JSONArray arr = new JSONArray();
            try (Cursor ac = db.rawQuery("SELECT COALESCE(sync_uuid, ''), file_name, COALESCE(mime_type, ''), COALESCE(size, 0), COALESCE(created_at, '') FROM transaction_attachments WHERE transaction_id = (SELECT id FROM transactions WHERE sync_uuid = ?) ORDER BY id", new String[]{txUuid})) {
                while (ac.moveToNext()) {
                    String au = ac.getString(0);
                    if (au == null || au.trim().isEmpty()) continue;
                    JSONObject a = new JSONObject();
                    a.put("attachment_uuid", au);
                    a.put("file_name", ac.getString(1));
                    a.put("mime_type", ac.getString(2));
                    a.put("size", ac.getLong(3));
                    a.put("created_at", normTime(ac.getString(4)));
                    arr.put(a);
                }
            }
            p.put("attachments", arr);
            return p;
        }
    }

    static JSONObject buildAssetSyncPayload(SQLiteDatabase db, String assetUuid) throws Exception {
        try (Cursor c = db.rawQuery("SELECT name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), sync_uuid, COALESCE(sync_opening_balance, balance), COALESCE(sync_manual_delta, 0), COALESCE(balance_pending, 0), COALESCE(balance_set_at, '') FROM assets WHERE sync_uuid = ? LIMIT 1", new String[]{assetUuid})) {
            if (!c.moveToFirst()) return null;
            JSONObject p = new JSONObject();
            p.put("sync_uuid", assetUuid);
            p.put("name", c.getString(0));
            p.put("kind", c.getString(1));
            p.put("balance", round2(c.getDouble(2)));
            p.put("note", c.getString(3));
            p.put("created_at", normTime(c.getString(4)));
            p.put("opening_balance", round2(c.getDouble(6) + c.getDouble(7)));
            p.put("manual_delta", 0.0);
            p.put("balance_pending", c.getInt(8) != 0);
            String setAt = LedgerRebuild.normalizeAnchor(c.getString(9));
            if (!setAt.isEmpty()) p.put("balance_set_at", setAt);
            return p;
        }
    }

    static void upsertLocalSyncRecord(SQLiteDatabase db, String entityType, String entityUuid, String action, JSONObject payload) throws Exception {
        if (entityUuid == null || entityUuid.trim().isEmpty()) return;
        ContentValues v = new ContentValues();
        v.put("entity_type", entityType);
        v.put("entity_uuid", entityUuid);
        v.put("action", action);
        v.put("op_uuid", UUID.randomUUID().toString());
        v.put("payload_json", payload == null ? new JSONObject().put("sync_uuid", entityUuid).toString() : payload.toString());
        v.put("pending", 1);
        v.put("updated_at", nowDB());
        db.insertWithOnConflict("sync_records", null, v, SQLiteDatabase.CONFLICT_REPLACE);
    }

    static void upsertLocalTransactionRecord(SQLiteDatabase db, String txUuid, String action) throws Exception {
        if (txUuid == null || txUuid.trim().isEmpty()) return;
        if ("delete".equals(action)) {
            JSONObject p = new JSONObject();
            p.put("sync_uuid", txUuid);
            upsertLocalSyncRecord(db, "transaction", txUuid, "delete", p);
            return;
        }
        JSONObject p = buildTxSyncPayload(db, txUuid);
        if (p != null) upsertLocalSyncRecord(db, "transaction", txUuid, "upsert", p);
    }

    static void upsertLocalAssetRecord(SQLiteDatabase db, String assetUuid) throws Exception {
        JSONObject p = buildAssetSyncPayload(db, assetUuid);
        if (p != null) upsertLocalSyncRecord(db, "asset", assetUuid, "upsert", p);
    }

    static void renameTxPayloadChannels(SQLiteDatabase db, String oldName, String newName) {
        if (oldName == null || newName == null || oldName.equals(newName)) return;
        try (Cursor c = db.rawQuery("SELECT entity_uuid, payload_json FROM sync_records WHERE entity_type = 'transaction' AND action = 'upsert'", null)) {
            List<String[]> updates = new ArrayList<>();
            while (c.moveToNext()) {
                try {
                    JSONObject p = new JSONObject(c.getString(1));
                    if (oldName.equals(p.optString("channel", ""))) {
                        p.put("channel", newName);
                        updates.add(new String[]{c.getString(0), p.toString()});
                    }
                } catch (Exception ignored) {
                }
            }
            for (String[] u : updates) {
                ContentValues v = new ContentValues();
                v.put("payload_json", u[1]);
                db.update("sync_records", v, "entity_type = 'transaction' AND entity_uuid = ?", new String[]{u[0]});
            }
        } catch (Exception ignored) {
        }
    }

    static void seedBaselineSyncRecords(SQLiteDatabase db) {
        try {
            db.beginTransaction();
            try {
                // 1) 老旧资产基线 = 当前余额 - 现存明细累计影响
                List<long[]> missingOpening = new ArrayList<>();
                List<String> names = new ArrayList<>();
                try (Cursor c = db.rawQuery("SELECT id, name, balance, sync_opening_balance FROM assets ORDER BY id", null)) {
                    while (c.moveToNext()) {
                        if (!c.isNull(3)) continue;
                        long id = c.getLong(0);
                        String name = c.getString(1);
                        double balance = c.getDouble(2);
                        double sum = 0;
                        try (Cursor tc = db.rawQuery("SELECT kind, amount FROM transactions WHERE channel = ? AND COALESCE(sync_derived, 0) = 0", new String[]{name})) {
                            while (tc.moveToNext()) {
                                double amt = tc.getDouble(1);
                                sum += "income".equals(tc.getString(0)) ? amt : -amt;
                            }
                        }
                        double opening = round2(balance - round2(sum));
                        ContentValues av = new ContentValues();
                        av.put("sync_opening_balance", opening);
                        av.put("sync_manual_delta", 0.0);
                        db.update("assets", av, "id = ?", new String[]{String.valueOf(id)});
                        missingOpening.add(new long[]{id});
                        names.add(name);
                    }
                }
                // 2) 资产基线记录
                List<String> assetUuids = new ArrayList<>();
                try (Cursor c = db.rawQuery("SELECT COALESCE(sync_uuid, '') FROM assets", null)) {
                    while (c.moveToNext()) {
                        String u = c.getString(0);
                        if (u != null && !u.isEmpty()) assetUuids.add(u);
                    }
                }
                for (String u : assetUuids) {
                    int count = 0;
                    try (Cursor c = db.rawQuery("SELECT COUNT(1) FROM sync_records WHERE entity_type = 'asset' AND entity_uuid = ?", new String[]{u})) {
                        if (c.moveToFirst()) count = c.getInt(0);
                    }
                    if (count > 0) continue;
                    JSONObject p = buildAssetSyncPayload(db, u);
                    if (p == null) continue;
                    ContentValues v = new ContentValues();
                    v.put("entity_type", "asset");
                    v.put("entity_uuid", u);
                    v.put("action", "upsert");
                    v.put("op_uuid", "base:asset:" + u);
                    v.put("payload_json", p.toString());
                    v.put("pending", 0);
                    v.put("updated_at", nowDB());
                    db.insertWithOnConflict("sync_records", null, v, SQLiteDatabase.CONFLICT_REPLACE);
                }
                // 3) 明细基线记录（跳过转账手续费派生明细）
                List<String> txUuids = new ArrayList<>();
                try (Cursor c = db.rawQuery("SELECT sync_uuid FROM transactions WHERE sync_uuid IS NOT NULL AND TRIM(sync_uuid) != '' AND COALESCE(sync_derived, 0) = 0", null)) {
                    while (c.moveToNext()) txUuids.add(c.getString(0));
                }
                for (String u : txUuids) {
                    int count = 0;
                    try (Cursor c = db.rawQuery("SELECT COUNT(1) FROM sync_records WHERE entity_type = 'transaction' AND entity_uuid = ?", new String[]{u})) {
                        if (c.moveToFirst()) count = c.getInt(0);
                    }
                    if (count > 0) continue;
                    JSONObject p = buildTxSyncPayload(db, u);
                    if (p == null) continue;
                    ContentValues v = new ContentValues();
                    v.put("entity_type", "transaction");
                    v.put("entity_uuid", u);
                    v.put("action", "upsert");
                    v.put("op_uuid", "base:transaction:" + u);
                    v.put("payload_json", p.toString());
                    v.put("pending", 0);
                    v.put("updated_at", nowDB());
                    db.insertWithOnConflict("sync_records", null, v, SQLiteDatabase.CONFLICT_REPLACE);
                }
                db.setTransactionSuccessful();
            } finally {
                db.endTransaction();
            }
        } catch (Exception ignored) {
        }
    }

    /** 刷新已同步记录的载荷，避免历史基线载荷（如缺少交易订单号/旧余额）在下次同步中被误判为冲突。 */
    static void refreshSyncedRecordPayloads(SQLiteDatabase db) {
        List<Object[]> updates = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT entity_type, entity_uuid, payload_json FROM sync_records WHERE pending = 0 AND action = 'upsert' AND entity_type IN ('transaction','asset')", null)) {
            while (c.moveToNext()) {
                String type = c.getString(0);
                String uuid = c.getString(1);
                String old = c.getString(2);
                try {
                    JSONObject p = "transaction".equals(type) ? buildTxSyncPayload(db, uuid) : buildAssetSyncPayload(db, uuid);
                    if (p != null && !p.toString().equals(old)) {
                        updates.add(new Object[]{type, uuid, p.toString()});
                    }
                } catch (Exception ignored) {
                }
            }
        }
        for (Object[] u : updates) {
            ContentValues v = new ContentValues();
            v.put("payload_json", (String) u[2]);
            db.update("sync_records", v, "entity_type = ? AND entity_uuid = ? AND pending = 0", new String[]{(String) u[0], (String) u[1]});
        }
    }

    static JSONArray exportSyncRecords(Context ctx) throws Exception {
        JSONArray arr = new JSONArray();
        try (SQLiteDatabase db = open(ctx)) {
            refreshSyncedRecordPayloads(db);
            try (Cursor c = db.rawQuery("SELECT entity_type, entity_uuid, action, op_uuid, payload_json, pending, COALESCE(updated_at, '') FROM sync_records ORDER BY entity_type, entity_uuid", null)) {
                while (c.moveToNext()) {
                    JSONObject o = new JSONObject();
                    o.put("entity_type", c.getString(0));
                    o.put("entity_uuid", c.getString(1));
                    o.put("action", c.getString(2));
                    o.put("op_uuid", c.getString(3));
                    try {
                        o.put("payload", new JSONObject(c.getString(4)));
                    } catch (Exception e) {
                        o.put("payload", new JSONObject());
                    }
                    o.put("pending", c.getInt(5) != 0);
                    o.put("updated_at", c.getString(6));
                    arr.put(o);
                }
            }
        }
        return arr;
    }

    static JSONArray syncConflicts(Context ctx) {
        JSONArray arr = new JSONArray();
        try (SQLiteDatabase db = open(ctx);
             Cursor c = db.rawQuery("SELECT entity_type, entity_uuid, COALESCE(pc_action, ''), COALESCE(pc_op_uuid, ''), COALESCE(pc_payload, '{}'), COALESCE(android_action, ''), COALESCE(android_op_uuid, ''), COALESCE(android_payload, '{}'), COALESCE(pc_summary, ''), COALESCE(android_summary, ''), COALESCE(resolution, ''), COALESCE(detected_at, '') FROM sync_conflicts ORDER BY detected_at, entity_type, entity_uuid", null)) {
            while (c.moveToNext()) {
                JSONObject o = new JSONObject();
                o.put("entity_type", c.getString(0));
                o.put("entity_uuid", c.getString(1));
                o.put("pc_action", c.getString(2));
                o.put("pc_op_uuid", c.getString(3));
                try { o.put("pc_payload", new JSONObject(c.getString(4))); } catch (Exception e) { o.put("pc_payload", new JSONObject()); }
                o.put("android_action", c.getString(5));
                o.put("android_op_uuid", c.getString(6));
                try { o.put("android_payload", new JSONObject(c.getString(7))); } catch (Exception e) { o.put("android_payload", new JSONObject()); }
                o.put("pc_summary", c.getString(8));
                o.put("android_summary", c.getString(9));
                o.put("resolution", c.getString(10));
                o.put("detected_at", c.getString(11));
                arr.put(o);
            }
        } catch (Exception ignored) {
        }
        return arr;
    }

    /** 将转账/还款本金并入资产期初基准并校准余额；资产流水只展示明细账本，不再生成独立流水行。 */
    static void adjustAssetOpeningAndroid(SQLiteDatabase db, String channel, double delta) throws Exception {
        long id;
        double balance;
        boolean hasOpening;
        double opening;
        try (Cursor c = db.rawQuery("SELECT id, balance, sync_opening_balance FROM assets WHERE name = ?", new String[]{channel})) {
            if (!c.moveToFirst()) throw new ApiError("资产账户“" + channel + "”不存在");
            id = c.getLong(0);
            balance = c.getDouble(1);
            hasOpening = !c.isNull(2);
            opening = hasOpening ? c.getDouble(2) : balance;
        }
        delta = round2(delta);
        ContentValues av = new ContentValues();
        av.put("balance", round2(round2(balance) + delta));
        av.put("sync_opening_balance", round2(round2(opening) + delta));
        av.put("sync_manual_delta", 0.0);
        db.update("assets", av, "id = ?", new String[]{String.valueOf(id)});
        LedgerRebuild.rebuildAssetLedger(db, id);
    }

    static void reconcileRemoteAttachmentsAndroid(Context ctx, SQLiteDatabase db, long txId, JSONArray atts, List<File> cleanup) throws Exception {
        Map<String, Object[]> existing = new HashMap<>();
        try (Cursor c = db.rawQuery("SELECT id, COALESCE(sync_uuid, ''), COALESCE(stored_name, '') FROM transaction_attachments WHERE transaction_id = ?", new String[]{String.valueOf(txId)})) {
            while (c.moveToNext()) {
                String su = c.getString(1);
                if (su != null && !su.isEmpty()) existing.put(su, new Object[]{c.getLong(0), c.getString(2)});
            }
        }
        Set<String> desired = new HashSet<>();
        if (atts != null) {
            for (int i = 0; i < atts.length(); i++) {
                JSONObject a = atts.optJSONObject(i);
                if (a == null) continue;
                String au = trim(a.optString("attachment_uuid"));
                if (au.isEmpty()) continue;
                desired.add(au);
                String name = sanitizeAttachmentName(a.optString("file_name", ""));
                if (name.isEmpty()) name = "附件";
                String mime = a.optString("mime_type", "");
                if (mime == null || mime.trim().isEmpty()) mime = mimeForName(name);
                long size = a.optLong("size", 0);
                String created = normTime(a.optString("created_at", ""));
                Object[] ex = existing.get(au);
                if (ex != null) {
                    ContentValues v = new ContentValues();
                    v.put("file_name", name);
                    v.put("mime_type", mime);
                    v.put("size", size);
                    v.put("created_at", created);
                    db.update("transaction_attachments", v, "id = ?", new String[]{String.valueOf((Long) ex[0])});
                } else {
                    String stored = attachmentSyncStoredName(au, name);
                    ContentValues v = new ContentValues();
                    v.put("transaction_id", txId);
                    v.put("file_name", name);
                    v.put("stored_name", stored);
                    v.put("mime_type", mime);
                    v.put("size", size);
                    v.put("created_at", created);
                    v.put("sync_uuid", au);
                    db.insertOrThrow("transaction_attachments", null, v);
                }
            }
        }
        for (Map.Entry<String, Object[]> e : existing.entrySet()) {
            if (desired.contains(e.getKey())) continue;
            db.delete("transaction_attachments", "id = ?", new String[]{String.valueOf((Long) e.getValue()[0])});
            String stored = (String) e.getValue()[1];
            if (stored != null && !stored.isEmpty()) cleanup.add(new File(attachmentsDir(ctx), stored));
        }
    }

    static void applyRemoteTransactionAndroid(Context ctx, SQLiteDatabase db, JSONObject rec, List<File> cleanup) throws Exception {
        String txUuid = rec.optString("entity_uuid", "");
        String action = rec.optString("action", "upsert");
        if ("delete".equals(action)) {
            long id = -1;
            String oldKind = "", oldCat = "", oldChannel = "", oldNote = "";
            double oldAmount = 0;
            try (Cursor c = db.rawQuery("SELECT id, kind, category, channel, amount, COALESCE(note, '') FROM transactions WHERE sync_uuid = ? LIMIT 1", new String[]{txUuid})) {
                if (!c.moveToFirst()) return;
                id = c.getLong(0);
                oldKind = c.getString(1);
                oldCat = c.getString(2);
                oldChannel = c.getString(3);
                oldAmount = c.getDouble(4);
                oldNote = c.getString(5);
            }
            try (Cursor c = db.rawQuery("SELECT stored_name FROM transaction_attachments WHERE transaction_id = ?", new String[]{String.valueOf(id)})) {
                while (c.moveToNext()) {
                    String s = c.getString(0);
                    if (s != null && !s.isEmpty()) cleanup.add(new File(attachmentsDir(ctx), new File(s).getName()));
                }
            }
            db.delete("transaction_attachments", "transaction_id = ?", new String[]{String.valueOf(id)});
            db.delete("transactions", "id = ?", new String[]{String.valueOf(id)});
            return;
        }
        JSONObject p = rec.optJSONObject("payload");
        if (p == null) p = new JSONObject(rec.optString("payload", "{}"));
        String kind = trim(p.optString("kind"));
        String category = trim(p.optString("category"));
        String channel = trim(p.optString("channel"));
        double amount = round2(toDouble(p.opt("amount"), 0));
        String note = trim(p.optString("note"));
        String date = trim(p.optString("date"));
        String created = normTime(p.optString("created_at", ""));
        String txTime = resolveTransactionTime(p.optString("time", ""), date, "", created);
        if ((!"income".equals(kind) && !"expense".equals(kind)) || channel.isEmpty() || amount <= 0) {
            throw new ApiError("明细记录内容不完整");
        }
        long id = -1;
        try (Cursor c = db.rawQuery("SELECT id FROM transactions WHERE sync_uuid = ? LIMIT 1", new String[]{txUuid})) {
            if (c.moveToFirst()) id = c.getLong(0);
        }
        String ext = p.has("external_order_no") ? trim(p.optString("external_order_no")) : "";
        if (!ext.isEmpty()) {
            try (Cursor c = db.rawQuery("SELECT id FROM transactions WHERE external_order_no = ? AND sync_uuid != ? LIMIT 1", new String[]{ext, txUuid})) {
                if (c.moveToFirst()) throw new ApiError("交易订单号已存在：" + ext);
            }
        }
        if (id < 0) {
            ContentValues v = new ContentValues();
            v.put("kind", kind);
            v.put("category", category);
            v.put("channel", channel);
            v.put("amount", amount);
            v.put("note", note);
            v.put("date", date);
            v.put("time", txTime);
            v.put("created_at", created);
            v.put("sync_uuid", txUuid);
            v.put("sync_derived", 0);
            if (!ext.isEmpty()) v.put("external_order_no", ext);
            id = db.insertOrThrow("transactions", null, v);
        } else {
            ContentValues v = new ContentValues();
            v.put("kind", kind);
            v.put("category", category);
            v.put("channel", channel);
            v.put("amount", amount);
            v.put("note", note);
            v.put("date", date);
            v.put("time", txTime);
            if (!ext.isEmpty()) v.put("external_order_no", ext);
            db.update("transactions", v, "id = ?", new String[]{String.valueOf(id)});
        }
        reconcileRemoteAttachmentsAndroid(ctx, db, id, p.optJSONArray("attachments"), cleanup);
    }

    static void applyRemoteAssetAndroid(SQLiteDatabase db, JSONObject rec, List<File> cleanup) throws Exception {
        String assetUuid = rec.optString("entity_uuid", "");
        String action = rec.optString("action", "upsert");
        if ("delete".equals(action)) {
            long id = -1;
            String name = "";
            try (Cursor c = db.rawQuery("SELECT id, name FROM assets WHERE sync_uuid = ? LIMIT 1", new String[]{assetUuid})) {
                if (c.moveToFirst()) { id = c.getLong(0); name = c.getString(1); }
            }
            if (id < 0) return;
            int used = 0;
            try (Cursor c = db.rawQuery("SELECT COUNT(1) FROM transactions WHERE channel = ?", new String[]{name})) {
                if (c.moveToFirst()) used = c.getInt(0);
            }
            if (used > 0) return;
            db.delete("assets", "id = ?", new String[]{String.valueOf(id)});
            return;
        }
        JSONObject p = rec.optJSONObject("payload");
        if (p == null) p = new JSONObject(rec.optString("payload", "{}"));
        String name = trim(p.optString("name"));
        if (name.isEmpty()) throw new ApiError("资产名称为空");
        String kind = trim(p.optString("kind"));
        if (kind.isEmpty()) kind = inferAssetKind(name);
        String note = trim(p.optString("note"));
        String created = normTime(p.optString("created_at", ""));
        double opening = round2(p.has("opening_balance") ? toDouble(p.opt("opening_balance"), toDouble(p.opt("balance"), 0)) : toDouble(p.opt("balance"), 0));
        double manual = round2(toDouble(p.opt("manual_delta"), 0));
        double base = round2(opening + manual);
        long id = -1;
        String oldName = "";
        boolean oldPending = false;
        try (Cursor c = db.rawQuery("SELECT id, name, COALESCE(balance_pending, 0) FROM assets WHERE sync_uuid = ? LIMIT 1", new String[]{assetUuid})) {
            if (c.moveToFirst()) { id = c.getLong(0); oldName = c.getString(1); oldPending = c.getInt(2) != 0; }
        }
        boolean pending = p.has("balance_pending") ? p.optBoolean("balance_pending", false) : oldPending;
        boolean pendingCleared = oldPending && !pending;
        String anchor = LedgerRebuild.normalizeAnchor(p.optString("balance_set_at", ""));
        if (!pending && anchor.isEmpty()) anchor = nowDB();
        if (id < 0) {
            try (Cursor c = db.rawQuery("SELECT 1 FROM assets WHERE name = ?", new String[]{name})) {
                if (c.moveToFirst()) throw new ApiError("资产账户名称已存在：" + name);
            }
            ContentValues v = new ContentValues();
            v.put("name", name);
            v.put("kind", kind);
            v.put("balance", pending ? 0.0 : base);
            v.put("note", note);
            v.put("created_at", created);
            v.put("sync_uuid", assetUuid);
            v.put("sync_opening_balance", pending ? 0.0 : base);
            v.put("sync_manual_delta", 0.0);
            v.put("balance_pending", pending ? 1 : 0);
            if (pending) v.putNull("balance_set_at");
            else v.put("balance_set_at", anchor);
            id = db.insertOrThrow("assets", null, v);
            if (!pending) LedgerRebuild.rebuildAssetLedger(db, id);
            return;
        }
        if (!oldName.equals(name)) {
            try (Cursor c = db.rawQuery("SELECT 1 FROM assets WHERE name = ? AND id != ?", new String[]{name, String.valueOf(id)})) {
                if (c.moveToFirst()) throw new ApiError("资产账户名称已存在：" + name);
            }
        }
        ContentValues v = new ContentValues();
        v.put("name", name);
        v.put("kind", kind);
        v.put("note", note);
        v.put("sync_opening_balance", pending ? 0.0 : base);
        v.put("sync_manual_delta", 0.0);
        v.put("balance_pending", pending ? 1 : 0);
        if (pending) {
            v.put("balance", 0.0);
            v.putNull("balance_set_at");
        } else if (pendingCleared) {
            v.put("balance", base);
            v.put("balance_set_at", anchor);
        } else {
            v.put("balance_set_at", anchor);
        }
        db.update("assets", v, "id = ?", new String[]{String.valueOf(id)});
        if (!oldName.equals(name)) {
            ContentValues tv = new ContentValues();
            tv.put("channel", name);
            db.update("transactions", tv, "channel = ?", new String[]{oldName});
            renameTxPayloadChannels(db, oldName, name);
        }
        if (!pending) LedgerRebuild.rebuildAssetLedger(db, id);
    }

    static void applyRemoteTransferAndroid(SQLiteDatabase db, JSONObject rec, List<File> cleanup) throws Exception {
        if ("delete".equals(rec.optString("action", "upsert"))) return;
        JSONObject p = rec.optJSONObject("payload");
        if (p == null) p = new JSONObject(rec.optString("payload", "{}"));
        String kind = trim(p.optString("kind"));
        if (!"repayment".equals(kind)) kind = "transfer";
        String source = trim(p.optString("source_asset"));
        String target = trim(p.optString("target_asset"));
        double amount = round2(toDouble(p.opt("amount"), 0));
        double fee = round2(toDouble(p.opt("fee"), 0));
        if (source.isEmpty() || target.isEmpty() || source.equals(target) || amount <= 0) throw new ApiError("转账记录内容不完整");
        String refType, reasonOut, reasonIn, feeReason, feeNotePrefix;
        if ("transfer".equals(kind)) {
            refType = "transfer";
            reasonOut = "资产转账转出：从" + source + "转给" + target;
            reasonIn = "资产转账转入：收到" + source + "转账";
            feeReason = "资产转账手续费：从" + source + "转给" + target;
            feeNotePrefix = "资产转账手续费";
        } else {
            refType = "repayment";
            reasonOut = "还款支出：用" + source + "为" + target + "还款";
            reasonIn = "还款到账：" + source + "为" + target + "还款";
            feeReason = "还款手续费：用" + source + "为" + target + "还款";
            feeNotePrefix = "还款手续费";
        }
        String feeTxUuid = trim(p.optString("fee_tx_uuid"));
        if (fee > 0 && !feeTxUuid.isEmpty()) {
            long feeId = -1;
            try (Cursor c = db.rawQuery("SELECT id FROM transactions WHERE sync_uuid = ? LIMIT 1", new String[]{feeTxUuid})) {
                if (c.moveToFirst()) feeId = c.getLong(0);
            }
            if (feeId < 0) {
                String category = trim(p.optString("fee_category"));
                if (category.isEmpty()) category = "其他";
                String note = feeNotePrefix;
                String pn = trim(p.optString("note"));
                if (!pn.isEmpty()) note += "；" + pn;
                String date = trim(p.optString("date"));
                if (date.isEmpty()) date = today();
                String created = normTime(p.optString("created_at", ""));
                String feeTime = resolveTransactionTime("", date, "", created);
                ContentValues tv = new ContentValues();
                tv.put("kind", "expense");
                tv.put("category", category);
                tv.put("channel", source);
                tv.put("amount", fee);
                tv.put("note", note);
                tv.put("date", date);
                tv.put("time", feeTime);
                tv.put("created_at", created);
                tv.put("sync_uuid", feeTxUuid);
                tv.put("sync_derived", 1);
                feeId = db.insertOrThrow("transactions", null, tv);
            }
        }
        // 本金不进入明细账本，折入资产期初基准以保留余额影响。
        adjustAssetOpeningAndroid(db, source, -amount);
        adjustAssetOpeningAndroid(db, target, amount);
        if (fee > 0) LedgerRebuild.rebuildAssetLedgerByName(db, source);
    }

    static void applyRemoteRecordAndroid(Context ctx, SQLiteDatabase db, JSONObject rec, List<File> cleanup) throws Exception {
        String type = rec.optString("entity_type", "");
        if ("transaction".equals(type)) applyRemoteTransactionAndroid(ctx, db, rec, cleanup);
        else if ("asset".equals(type)) applyRemoteAssetAndroid(db, rec, cleanup);
        else if ("asset_transfer".equals(type)) applyRemoteTransferAndroid(db, rec, cleanup);
    }

    static void applyAuthoritativeAndroid(SQLiteDatabase db, JSONObject auth) throws Exception {
        if (auth == null) return;
        JSONArray assets = auth.optJSONArray("assets");
        if (assets != null) {
            for (int i = 0; i < assets.length(); i++) {
                JSONObject a = assets.optJSONObject(i);
                if (a == null) continue;
                String su = a.optString("sync_uuid", "");
                if (su.isEmpty()) continue;
                ContentValues v = new ContentValues();
                boolean pending = a.has("balance_pending") && a.optBoolean("balance_pending", false);
                String anchor = LedgerRebuild.normalizeAnchor(a.optString("balance_set_at", ""));
                if (!pending && anchor.isEmpty()) anchor = nowDB();
                v.put("name", a.optString("name"));
                v.put("kind", a.optString("kind"));
                v.put("note", a.optString("note", ""));
                if (pending) {
                    v.put("balance", 0.0);
                    v.put("sync_opening_balance", 0.0);
                    v.put("balance_pending", 1);
                    v.putNull("balance_set_at");
                } else {
                    v.put("balance", round2(a.optDouble("balance", 0)));
                    v.put("sync_opening_balance", round2(a.optDouble("opening_balance", a.optDouble("balance", 0)) + a.optDouble("manual_delta", 0)));
                    v.put("balance_pending", 0);
                    v.put("balance_set_at", anchor);
                }
                v.put("sync_manual_delta", 0.0);
                String created = normTime(a.optString("created_at", ""));
                int updated = db.update("assets", v, "sync_uuid = ?", new String[]{su});
                if (updated == 0) {
                    long sameNameId = -1;
                    try (Cursor c = db.rawQuery("SELECT id FROM assets WHERE name = ? LIMIT 1", new String[]{a.optString("name")})) {
                        if (c.moveToFirst()) sameNameId = c.getLong(0);
                    }
                    v.put("sync_uuid", su);
                    v.put("created_at", created);
                    if (sameNameId > 0) {
                        db.update("assets", v, "id = ?", new String[]{String.valueOf(sameNameId)});
                    } else {
                        db.insertOrThrow("assets", null, v);
                    }
                } else if (a.has("created_at")) {
                    ContentValues cv = new ContentValues();
                    cv.put("created_at", created);
                    db.update("assets", cv, "sync_uuid = ?", new String[]{su});
                }
            }
        }
        // 资产流水不同步：由同步到的资产账户与明细在目标终端统一重算。
        LedgerRebuild.rebuildAllAssetLedgers(db);
        JSONArray ec = auth.optJSONArray("expense_categories");
        if (ec != null && ec.length() > 0) setMeta(db, "expense_categories", cleanList(ec).toString());
        JSONArray ic = auth.optJSONArray("income_categories");
        if (ic != null && ic.length() > 0) setMeta(db, "income_categories", cleanList(ic).toString());
    }

    static JSONObject applyPcSyncResult(Context ctx, JSONObject resp) throws Exception {
        JSONObject out = new JSONObject();
        boolean changed = false;
        boolean conflictsChanged = false;
        List<File> cleanup = new ArrayList<>();
        try (SQLiteDatabase db = open(ctx)) {
            String oldConflictSig = "";
            try (Cursor c = db.rawQuery("SELECT COUNT(1), COALESCE(MAX(detected_at), '') FROM sync_conflicts", null)) {
                if (c.moveToFirst()) oldConflictSig = c.getInt(0) + "|" + c.getString(1);
            }
            db.beginTransaction();
            try {
                JSONArray toApply = resp.optJSONArray("to_android");
                if (toApply != null) {
                    for (int i = 0; i < toApply.length(); i++) {
                        JSONObject rec = toApply.optJSONObject(i);
                        if (rec == null) continue;
                        try {
                            applyRemoteRecordAndroid(ctx, db, rec, cleanup);
                            ContentValues v = new ContentValues();
                            v.put("entity_type", rec.optString("entity_type"));
                            v.put("entity_uuid", rec.optString("entity_uuid"));
                            v.put("action", rec.optString("action", "upsert"));
                            v.put("op_uuid", rec.optString("op_uuid"));
                            JSONObject payload = rec.optJSONObject("payload");
                            v.put("payload_json", payload == null ? new JSONObject().toString() : payload.toString());
                            v.put("pending", 0);
                            v.put("updated_at", nowDB());
                            db.insertWithOnConflict("sync_records", null, v, SQLiteDatabase.CONFLICT_REPLACE);
                            changed = true;
                        } catch (Exception e) {
                            Log.w("LocalApi", "apply remote record failed: " + rec.optString("entity_type") + "/" + rec.optString("entity_uuid"), e);
                        }
                    }
                }
                JSONArray acks = resp.optJSONArray("ack_android");
                if (acks != null) {
                    for (int i = 0; i < acks.length(); i++) {
                        JSONObject a = acks.optJSONObject(i);
                        if (a == null) continue;
                        ContentValues v = new ContentValues();
                        v.put("pending", 0);
                        db.update("sync_records", v, "entity_type = ? AND entity_uuid = ? AND op_uuid = ?",
                                new String[]{a.optString("entity_type"), a.optString("entity_uuid"), a.optString("op_uuid")});
                    }
                }
                db.delete("sync_conflicts", null, null);
                JSONArray conflicts = resp.optJSONArray("conflicts");
                if (conflicts != null) {
                    for (int i = 0; i < conflicts.length(); i++) {
                        JSONObject c = conflicts.optJSONObject(i);
                        if (c == null) continue;
                        ContentValues v = new ContentValues();
                        v.put("entity_type", c.optString("entity_type"));
                        v.put("entity_uuid", c.optString("entity_uuid"));
                        v.put("pc_action", c.optString("pc_action"));
                        v.put("pc_op_uuid", c.optString("pc_op_uuid"));
                        JSONObject pp = c.optJSONObject("pc_payload");
                        v.put("pc_payload", pp == null ? "{}" : pp.toString());
                        v.put("android_action", c.optString("android_action"));
                        v.put("android_op_uuid", c.optString("android_op_uuid"));
                        JSONObject ap = c.optJSONObject("android_payload");
                        v.put("android_payload", ap == null ? "{}" : ap.toString());
                        v.put("pc_summary", c.optString("pc_summary"));
                        v.put("android_summary", c.optString("android_summary"));
                        v.put("resolution", c.optString("resolution"));
                        v.put("detected_at", c.optString("detected_at"));
                        db.insertWithOnConflict("sync_conflicts", null, v, SQLiteDatabase.CONFLICT_REPLACE);
                    }
                }
                // 明细同步落地后按记账时间统一重建资产流水，补记/改时间会重算后续流水。
                LedgerRebuild.rebuildAllAssetLedgers(db);
                JSONObject auth = resp.optJSONObject("authoritative");
                if (auth != null) {
                    applyAuthoritativeAndroid(db, auth);
                    changed = true;
                }
                db.setTransactionSuccessful();
            } finally {
                db.endTransaction();
            }
            String newConflictSig = "";
            try (Cursor c = db.rawQuery("SELECT COUNT(1), COALESCE(MAX(detected_at), '') FROM sync_conflicts", null)) {
                if (c.moveToFirst()) newConflictSig = c.getInt(0) + "|" + c.getString(1);
            }
            conflictsChanged = !oldConflictSig.equals(newConflictSig);
        }
        for (File f : cleanup) {
            if (f != null && f.exists()) f.delete();
        }
        out.put("changed", changed);
        out.put("conflicts_changed", conflictsChanged);
        return out;
    }

    // ---------- 同步队列与快照 ----------

    static void enqueue(SQLiteDatabase db, String uuid, String type, JSONObject payload) throws Exception {
        ContentValues v = new ContentValues();
        v.put("uuid", uuid);
        v.put("type", type);
        v.put("occurred_at", nowISO());
        v.put("payload_json", payload.toString());
        v.put("state", "pending");
        v.put("note", "");
        v.put("created_at", nowDB());
        db.insertOrThrow("sync_queue", null, v);
    }

    static JSONObject queueStats(Context ctx) {
        JSONObject o = new JSONObject();
        try (SQLiteDatabase db = open(ctx)) {
            o.put("pending", countSyncPending(db));
            o.put("failed", 0);
            int synced = 0;
            try (Cursor c = db.rawQuery("SELECT COUNT(*) FROM sync_records WHERE pending = 0", null)) {
                if (c.moveToFirst()) synced = c.getInt(0);
            }
            o.put("synced", synced);
        } catch (Exception e) {
            try {
                o.put("pending", 0);
                o.put("failed", 0);
                o.put("synced", 0);
            } catch (Exception ignored) {
            }
        }
        return o;
    }

    private static int countSyncPending(SQLiteDatabase db) {
        try (Cursor c = db.rawQuery("SELECT COUNT(*) FROM sync_records WHERE pending = 1", null)) {
            return c.moveToFirst() ? c.getInt(0) : 0;
        } catch (Exception e) {
            return 0;
        }
    }

    private static int countQueue(SQLiteDatabase db, String state) {
        try (Cursor c = db.rawQuery("SELECT COUNT(*) FROM sync_queue WHERE state = ?", new String[]{state})) {
            return c.moveToFirst() ? c.getInt(0) : 0;
        }
    }

    static JSONArray pendingEvents(Context ctx, int limit) {
        JSONArray arr = new JSONArray();
        try (SQLiteDatabase db = open(ctx);
             Cursor c = db.rawQuery("SELECT id, uuid, type, occurred_at, payload_json FROM sync_queue WHERE state = 'pending' ORDER BY id LIMIT ?", new String[]{String.valueOf(limit)})) {
            while (c.moveToNext()) {
                JSONObject o = new JSONObject();
                o.put("queue_id", c.getLong(0));
                o.put("uuid", c.getString(1));
                o.put("type", c.getString(2));
                o.put("occurred_at", c.getString(3));
                o.put("payload", new JSONObject(c.getString(4)));
                arr.put(o);
            }
        } catch (Exception ignored) {
        }
        return arr;
    }

    static void markQueueResult(Context ctx, JSONArray results) {
        try (SQLiteDatabase db = open(ctx)) {
            db.beginTransaction();
            try {
                for (int i = 0; i < results.length(); i++) {
                    JSONObject r = results.optJSONObject(i);
                    if (r == null) continue;
                    String uuid = r.optString("uuid");
                    String type = r.optString("type");
                    String result = r.optString("result");
                    String note = r.optString("note");
                    ContentValues v = new ContentValues();
                    if ("accepted".equals(result) || "duplicate".equals(result)) {
                        v.put("state", "synced");
                        v.put("note", note);
                        db.update("sync_queue", v, "uuid = ? AND type = ? AND state = 'pending'", new String[]{uuid, type});
                    } else {
                        v.put("state", "failed");
                        v.put("note", note.isEmpty() ? "PC 端拒绝" : note);
                        db.update("sync_queue", v, "uuid = ? AND type = ? AND state = 'pending'", new String[]{uuid, type});
                    }
                }
                db.setTransactionSuccessful();
            } finally {
                db.endTransaction();
            }
        } catch (Exception ignored) {
        }
    }

    static JSONObject exportSnapshot(Context ctx) throws Exception {
        JSONObject snap = new JSONObject();
        try (SQLiteDatabase db = open(ctx)) {
            JSONArray txns = new JSONArray();
            try (Cursor c = db.rawQuery("SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '') FROM transactions ORDER BY date, COALESCE(time, ''), id", null)) {
                while (c.moveToNext()) {
                    String created = c.getString(7);
                    String txTime = LedgerRebuild.normalizeTimeOfDay(c.getString(6));
                    if (txTime == null || txTime.isEmpty()) txTime = LedgerRebuild.timePartFromCreated(created);
                    JSONObject t = new JSONObject();
                    t.put("kind", c.getString(0));
                    t.put("category", c.getString(1));
                    t.put("channel", c.getString(2));
                    t.put("amount", round2(c.getDouble(3)));
                    t.put("note", c.getString(4));
                    t.put("date", c.getString(5));
                    t.put("time", txTime);
                    t.put("created_at", created);
                    t.put("sync_uuid", c.getString(8));
                    txns.put(t);
                }
            }
            snap.put("transactions", txns);

            JSONArray assets = new JSONArray();
            try (Cursor c = db.rawQuery("SELECT name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, ''), COALESCE(sync_opening_balance, balance), COALESCE(sync_manual_delta, 0), COALESCE(balance_pending, 0), COALESCE(balance_set_at, '') FROM assets ORDER BY id", null)) {
                while (c.moveToNext()) {
                    JSONObject a = new JSONObject();
                    a.put("name", c.getString(0));
                    a.put("kind", c.getString(1));
                    a.put("balance", round2(c.getDouble(2)));
                    a.put("note", c.getString(3));
                    a.put("created_at", c.getString(4));
                    a.put("sync_uuid", c.getString(5));
                    a.put("opening_balance", round2(c.getDouble(6) + c.getDouble(7)));
                    a.put("manual_delta", 0.0);
                    a.put("balance_pending", c.getInt(8) != 0);
                    String setAt = LedgerRebuild.normalizeAnchor(c.getString(9));
                    if (!setAt.isEmpty()) a.put("balance_set_at", setAt);
                    assets.put(a);
                }
            }
            snap.put("assets", assets);

            String ec = getMeta(db, "expense_categories");
            String ic = getMeta(db, "income_categories");
            try { snap.put("expense_categories", ec == null ? new JSONArray() : new JSONArray(ec)); } catch (Exception e) { snap.put("expense_categories", new JSONArray()); }
            try { snap.put("income_categories", ic == null ? new JSONArray() : new JSONArray(ic)); } catch (Exception e) { snap.put("income_categories", new JSONArray()); }

            JSONArray attachments = new JSONArray();
            try (Cursor c = db.rawQuery(
                    "SELECT a.sync_uuid, t.sync_uuid, a.file_name, a.mime_type, COALESCE(a.size, 0), COALESCE(a.created_at, '') " +
                            "FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id " +
                            "WHERE a.sync_uuid IS NOT NULL AND a.sync_uuid != '' AND t.sync_uuid IS NOT NULL AND t.sync_uuid != ''", null)) {
                while (c.moveToNext()) {
                    JSONObject a = new JSONObject();
                    a.put("attachment_uuid", c.getString(0));
                    a.put("transaction_sync_uuid", c.getString(1));
                    a.put("file_name", c.getString(2));
                    a.put("mime_type", c.getString(3));
                    a.put("size", c.getLong(4));
                    a.put("created_at", c.getString(5));
                    attachments.put(a);
                }
            }
            snap.put("attachments", attachments);
        }
        return snap;
    }

    // 建立连接后按 PC 快照比对本地差异，重新生成待同步队列。
    // 之前已同步过的历史记录在 sync_queue 中是 synced 状态，不会再次推送；
    // 当连接的是新 PC / 空账本时，通过快照比对重新创建 asset.create / transaction.create / attachment.add 等待同步事件。
    static JSONObject rebuildPendingDiff(Context ctx, JSONObject snap) {
        JSONObject out = new JSONObject();
        int assetsCreated = 0, txCreated = 0, txUpdated = 0, attachmentsAdded = 0, balancesFixed = 0, preservedCount = 0;
        try (SQLiteDatabase db = open(ctx)) {
            db.beginTransaction();
            try {
                ensureLocalSyncUuids(db);

                Map<String, JSONObject> pcAssetsByUuid = new HashMap<>();
                Map<String, JSONObject> pcAssetsByName = new HashMap<>();
                JSONArray pcAssetArr = snap == null ? null : snap.optJSONArray("assets");
                if (pcAssetArr != null) {
                    for (int i = 0; i < pcAssetArr.length(); i++) {
                        JSONObject a = pcAssetArr.optJSONObject(i);
                        if (a == null) continue;
                        String uuid = a.optString("sync_uuid", "");
                        String name = trim(a.optString("name", ""));
                        if (!uuid.isEmpty()) pcAssetsByUuid.put(uuid, a);
                        if (!name.isEmpty()) pcAssetsByName.put(name, a);
                    }
                }

                Map<String, JSONObject> pcTxByUuid = new HashMap<>();
                JSONArray pcTxArr = snap == null ? null : snap.optJSONArray("transactions");
                if (pcTxArr != null) {
                    for (int i = 0; i < pcTxArr.length(); i++) {
                        JSONObject t = pcTxArr.optJSONObject(i);
                        if (t == null) continue;
                        String uuid = t.optString("sync_uuid", "");
                        if (!uuid.isEmpty()) pcTxByUuid.put(uuid, t);
                    }
                }

                Set<String> pcAttachmentUuids = new HashSet<>();
                JSONArray pcAttArr = snap == null ? null : snap.optJSONArray("attachments");
                boolean pcAttachmentInfo = pcAttArr != null;
                if (pcAttArr != null) {
                    for (int i = 0; i < pcAttArr.length(); i++) {
                        JSONObject a = pcAttArr.optJSONObject(i);
                        if (a == null) continue;
                        String uuid = a.optString("attachment_uuid", "");
                        if (!uuid.isEmpty()) pcAttachmentUuids.add(uuid);
                    }
                }

                // 保留尚未同步的删除/转账事件，其余队列记录按差异重新生成。
                List<Object[]> preserved = new ArrayList<>();
                try (Cursor c = db.rawQuery(
                        "SELECT uuid, type, occurred_at, payload_json FROM sync_queue " +
                                "WHERE state = 'pending' AND type IN ('transaction.delete','attachment.delete','asset.transfer') ORDER BY id", null)) {
                    while (c.moveToNext()) {
                        preserved.add(new Object[]{c.getString(0), c.getString(1), c.getString(2), c.getString(3)});
                    }
                }
                db.delete("sync_queue", null, null);
                for (Object[] row : preserved) {
                    insertQueueRaw(db, (String) row[0], (String) row[1], (String) row[2], (String) row[3]);
                }
                preservedCount = preserved.size();

                // 读取本地明细，与 PC 快照按 sync_uuid 比对。
                List<JSONObject> localTxns = new ArrayList<>();
                try (Cursor c = db.rawQuery(
                        "SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(sync_uuid, '') FROM transactions ORDER BY id", null)) {
                    while (c.moveToNext()) {
                        JSONObject t = new JSONObject();
                        t.put("kind", c.getString(0));
                        t.put("category", c.getString(1));
                        t.put("channel", c.getString(2));
                        t.put("amount", round2(c.getDouble(3)));
                        t.put("note", c.getString(4));
                        t.put("date", c.getString(5));
                        String txTime = LedgerRebuild.normalizeTimeOfDay(c.getString(6));
                        t.put("time", txTime == null ? "" : txTime);
                        t.put("sync_uuid", c.getString(7));
                        localTxns.add(t);
                    }
                }
                List<Object[]> txEvents = new ArrayList<>();
                Map<String, Double> balanceDelta = new HashMap<>();
                for (JSONObject t : localTxns) {
                    String uuid = t.optString("sync_uuid", "");
                    if (uuid.isEmpty()) continue;
                    String kind = t.optString("kind", "");
                    String category = t.optString("category", "");
                    String channel = t.optString("channel", "");
                    double amount = round2(t.optDouble("amount", 0));
                    String note = t.optString("note", "");
                    String date = t.optString("date", "");
                    String txTime = t.optString("time", "");
                    JSONObject pc = pcTxByUuid.get(uuid);
                    if (pc == null) {
                        txEvents.add(new Object[]{uuid, "transaction.create", txPayload(kind, category, channel, amount, note, date, txTime)});
                        txCreated++;
                        addBalanceDelta(balanceDelta, channel, txDelta(kind, amount));
                    } else if (!sameLocalPcTx(t, pc)) {
                        txEvents.add(new Object[]{uuid, "transaction.update", txPayload(kind, category, channel, amount, note, date, txTime)});
                        txUpdated++;
                        String oldChannel = trim(pc.optString("channel", ""));
                        double oldDelta = txDelta(pc.optString("kind", ""), pc.optDouble("amount", 0));
                        double newDelta = txDelta(kind, amount);
                        if (oldChannel.equals(channel)) {
                            addBalanceDelta(balanceDelta, channel, newDelta - oldDelta);
                        } else {
                            addBalanceDelta(balanceDelta, oldChannel, -oldDelta);
                            addBalanceDelta(balanceDelta, channel, newDelta);
                        }
                    }
                }

                // 资产差异：缺失账户生成 asset.create（初始余额按待同步明细倒推，避免与 transaction.create 重复加减）；
                // PC 已有账户但预计余额与本地不一致时，最后补一条 asset.balance_fix。
                List<Object[]> assetEvents = new ArrayList<>();
                List<Object[]> balanceFixEvents = new ArrayList<>();
                try (Cursor c = db.rawQuery(
                        "SELECT name, kind, balance, COALESCE(note, ''), COALESCE(sync_uuid, '') FROM assets ORDER BY id", null)) {
                    while (c.moveToNext()) {
                        String name = c.getString(0);
                        String kind = c.getString(1);
                        double balance = round2(c.getDouble(2));
                        String note = c.getString(3);
                        String uuid = c.getString(4);
                        JSONObject pc = pcAssetsByUuid.get(uuid);
                        if (pc == null) pc = pcAssetsByName.get(name);
                        double delta = balanceDelta.containsKey(name) ? balanceDelta.get(name) : 0;
                        if (pc == null) {
                            JSONObject payload = new JSONObject();
                            payload.put("name", name);
                            payload.put("kind", kind);
                            payload.put("balance", round2(balance - delta));
                            payload.put("note", note);
                            assetEvents.add(new Object[]{uuid, "asset.create", payload});
                            assetsCreated++;
                            if (!preserved.isEmpty()) {
                                JSONObject fix = new JSONObject();
                                fix.put("name", name);
                                fix.put("balance", balance);
                                balanceFixEvents.add(new Object[]{UUID.randomUUID().toString(), "asset.balance_fix", fix});
                                balancesFixed++;
                            }
                        } else {
                            double projected = round2(pc.optDouble("balance", 0) + delta);
                            if (Math.abs(projected - balance) >= 0.005) {
                                JSONObject payload = new JSONObject();
                                payload.put("name", name);
                                payload.put("balance", balance);
                                balanceFixEvents.add(new Object[]{UUID.randomUUID().toString(), "asset.balance_fix", payload});
                                balancesFixed++;
                            }
                        }
                    }
                }

                // 附件差异：PC 快照中没有的附件重新生成 attachment.add。
                List<Object[]> attachmentEvents = new ArrayList<>();
                try (Cursor c = db.rawQuery(
                        "SELECT a.sync_uuid, t.sync_uuid, a.file_name, a.mime_type, COALESCE(a.size, 0), COALESCE(a.created_at, '') " +
                                "FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id " +
                                "WHERE a.sync_uuid IS NOT NULL AND a.sync_uuid != '' AND t.sync_uuid IS NOT NULL AND t.sync_uuid != '' ORDER BY a.id", null)) {
                    while (c.moveToNext()) {
                        String attUuid = c.getString(0);
                        String txUuid = c.getString(1);
                        if (pcAttachmentInfo && pcAttachmentUuids.contains(attUuid)) continue;
                        JSONObject payload = attachmentPayload(attUuid, txUuid, c.getString(2), c.getString(3), c.getLong(4), c.getString(5));
                        attachmentEvents.add(new Object[]{attUuid, "attachment.add", payload});
                        attachmentsAdded++;
                    }
                }

                for (Object[] e : assetEvents) enqueue(db, (String) e[0], (String) e[1], (JSONObject) e[2]);
                for (Object[] e : txEvents) enqueue(db, (String) e[0], (String) e[1], (JSONObject) e[2]);
                for (Object[] e : attachmentEvents) enqueue(db, (String) e[0], (String) e[1], (JSONObject) e[2]);
                for (Object[] e : balanceFixEvents) enqueue(db, (String) e[0], (String) e[1], (JSONObject) e[2]);

                db.setTransactionSuccessful();
                out.put("ok", true);
                out.put("assets_created", assetsCreated);
                out.put("transactions_created", txCreated);
                out.put("transactions_updated", txUpdated);
                out.put("attachments_added", attachmentsAdded);
                out.put("balances_fixed", balancesFixed);
                out.put("preserved_pending", preservedCount);
            } finally {
                db.endTransaction();
            }
        } catch (Exception e) {
            try {
                out.put("ok", false);
                out.put("message", e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage());
            } catch (Exception ignored) {
            }
        }
        return out;
    }

    private static void ensureLocalSyncUuids(SQLiteDatabase db) {
        for (String table : new String[]{"assets", "transactions", "transaction_attachments"}) {
            List<Long> ids = new ArrayList<>();
            try (Cursor c = db.rawQuery("SELECT id FROM " + table + " WHERE sync_uuid IS NULL OR sync_uuid = ''", null)) {
                while (c.moveToNext()) ids.add(c.getLong(0));
            }
            for (Long id : ids) {
                ContentValues v = new ContentValues();
                v.put("sync_uuid", UUID.randomUUID().toString());
                db.update(table, v, "id = ?", new String[]{String.valueOf(id)});
            }
        }
    }

    private static boolean sameLocalPcTx(JSONObject local, JSONObject pc) {
        return trim(local.optString("kind", "")).equals(trim(pc.optString("kind", "")))
                && trim(local.optString("category", "")).equals(trim(pc.optString("category", "")))
                && trim(local.optString("channel", "")).equals(trim(pc.optString("channel", "")))
                && Math.abs(round2(local.optDouble("amount", 0)) - round2(pc.optDouble("amount", 0))) < 0.005
                && trim(local.optString("note", "")).equals(trim(pc.optString("note", "")))
                && trim(local.optString("date", "")).equals(trim(pc.optString("date", "")))
                && trim(local.optString("time", "")).equals(trim(pc.optString("time", "")));
    }

    private static double txDelta(String kind, double amount) {
        double a = round2(amount);
        return "income".equals(trim(kind)) ? a : -a;
    }

    private static void addBalanceDelta(Map<String, Double> map, String channel, double delta) {
        if (channel == null || channel.isEmpty()) return;
        double cur = map.containsKey(channel) ? map.get(channel) : 0;
        map.put(channel, round2(cur + delta));
    }

    private static void insertQueueRaw(SQLiteDatabase db, String uuid, String type, String occurredAt, String payloadJson) {
        ContentValues v = new ContentValues();
        v.put("uuid", uuid);
        v.put("type", type);
        v.put("occurred_at", occurredAt == null || occurredAt.isEmpty() ? nowISO() : occurredAt);
        v.put("payload_json", payloadJson == null || payloadJson.isEmpty() ? "{}" : payloadJson);
        v.put("state", "pending");
        v.put("note", "");
        v.put("created_at", nowDB());
        db.insertOrThrow("sync_queue", null, v);
    }

    // 从 Android 端初始化到 PC 成功后，本地队列数据已全部进入 PC，标记为已同步避免再次重推。
    static void markAllQueueSynced(Context ctx) {
        try (SQLiteDatabase db = open(ctx)) {
            ContentValues v = new ContentValues();
            v.put("state", "synced");
            v.put("note", "已初始化到 PC 端");
            db.update("sync_queue", v, "state != 'synced'", null);
        } catch (Exception ignored) {
        }
    }

    static void resetSyncBaselineAfterSnapshot(Context ctx) {
        try (SQLiteDatabase db = open(ctx)) {
            db.beginTransaction();
            try {
                db.delete("sync_records", null, null);
                db.delete("sync_conflicts", null, null);
                db.setTransactionSuccessful();
            } finally {
                db.endTransaction();
            }
            setMeta(db, "sync_baseline_version", null);
            seedBaselineSyncRecords(db);
            setMeta(db, "sync_baseline_version", "1");
        } catch (Exception ignored) {
        }
    }

    static int pendingCount(Context ctx) {
        try (SQLiteDatabase db = open(ctx)) {
            return countSyncPending(db);
        } catch (Exception e) {
            return 0;
        }
    }

    static void applySnapshot(Context ctx, JSONObject snap) throws Exception {
        try (SQLiteDatabase db = open(ctx)) {
            List<String> oldStoredFiles = allStoredAttachmentNames(db);
            Map<String, String> existingAttachmentByUuid = new TreeMap<>();
            try (Cursor c = db.rawQuery("SELECT COALESCE(sync_uuid, ''), stored_name FROM transaction_attachments", null)) {
                while (c.moveToNext()) {
                    String su = c.getString(0);
                    String stored = c.getString(1);
                    if (su != null && !su.isEmpty() && stored != null && !stored.isEmpty()) {
                        existingAttachmentByUuid.put(su, new File(stored).getName());
                    }
                }
            }
            Set<String> usedStored = new HashSet<>();
            File attachDir = attachmentsDir(ctx);
            db.beginTransaction();
            try {
                db.delete("transaction_attachments", null, null);
                db.delete("transactions", null, null);
                db.delete("assets", null, null);
                // 以 PC 端快照为准全量覆盖：连同待同步/失败队列一起清空，避免旧事件再次回推造成重复。
                db.delete("sync_queue", null, null);
                db.delete("sync_records", null, null);
                db.delete("sync_conflicts", null, null);

                JSONArray assets = snap.optJSONArray("assets");
                if (assets != null) {
                    for (int i = 0; i < assets.length(); i++) {
                        JSONObject a = assets.getJSONObject(i);
                        ContentValues v = new ContentValues();
                        boolean pending = a.has("balance_pending") && a.optBoolean("balance_pending", false);
                        String anchor = LedgerRebuild.normalizeAnchor(a.optString("balance_set_at", ""));
                        if (!pending && anchor.isEmpty()) anchor = nowDB();
                        v.put("name", a.optString("name"));
                        v.put("kind", a.optString("kind", inferAssetKind(a.optString("name"))));
                        v.put("note", a.optString("note", ""));
                        v.put("created_at", a.optString("created_at", ""));
                        String su = a.optString("sync_uuid", "");
                        v.put("sync_uuid", su);
                        v.put("sync_manual_delta", 0.0);
                        if (pending) {
                            v.put("balance", 0.0);
                            v.put("sync_opening_balance", 0.0);
                            v.put("balance_pending", 1);
                            v.putNull("balance_set_at");
                        } else {
                            v.put("balance", round2(a.optDouble("balance", 0)));
                            v.put("sync_opening_balance", round2(a.optDouble("opening_balance", a.optDouble("balance", 0)) + a.optDouble("manual_delta", 0)));
                            v.put("balance_pending", 0);
                            v.put("balance_set_at", anchor);
                        }
                        db.insertOrThrow("assets", null, v);
                    }
                }

                JSONArray txns = snap.optJSONArray("transactions");
                Map<String, Long> txIdBySyncUuid = new TreeMap<>();
                if (txns != null) {
                    for (int i = 0; i < txns.length(); i++) {
                        JSONObject t = txns.getJSONObject(i);
                        ContentValues v = new ContentValues();
                        v.put("kind", t.optString("kind"));
                        v.put("category", t.optString("category"));
                        v.put("channel", t.optString("channel"));
                        v.put("amount", round2(t.optDouble("amount", 0)));
                        v.put("note", t.optString("note", ""));
                        String txDate = t.optString("date");
                        String txCreated = t.optString("created_at", "");
                        String txTime = resolveTransactionTime(t.optString("time", ""), txDate, "", txCreated);
                        v.put("date", txDate);
                        v.put("time", txTime);
                        v.put("created_at", txCreated);
                        String su = t.optString("sync_uuid", "");
                        v.put("sync_uuid", su);
                        long id = db.insertOrThrow("transactions", null, v);
                        if (!su.isEmpty()) txIdBySyncUuid.put(su, id);
                    }
                }
                // 资产流水不随快照同步：按资产账户与明细记账时间重算完整流水链与余额。
                LedgerRebuild.fillMissingOpeningBalances(db);
                LedgerRebuild.rebuildAllAssetLedgers(db);

                // 恢复 PC 端附件元数据：优先复用本地已有的同 uuid 文件，新附件使用确定性文件名。
                JSONArray atts = snap.optJSONArray("attachments");
                if (atts != null && atts.length() > 0) {
                    for (int i = 0; i < atts.length(); i++) {
                        JSONObject a = atts.optJSONObject(i);
                        if (a == null) continue;
                        String attUuid = a.optString("attachment_uuid", "");
                        String txUuid = a.optString("transaction_sync_uuid", "");
                        if (attUuid.isEmpty() || txUuid.isEmpty()) continue;
                        Long txId = txIdBySyncUuid.get(txUuid);
                        if (txId == null) continue;
                        String name = sanitizeAttachmentName(a.optString("file_name", ""));
                        if (name.isEmpty()) name = "附件";
                        String stored = existingAttachmentByUuid.get(attUuid);
                        File file = stored == null ? null : new File(attachDir, stored);
                        if (file == null || !file.isFile()) {
                            stored = attachmentSyncStoredName(attUuid, name);
                            file = new File(attachDir, stored);
                        }
                        if (!file.isFile()) continue; // 文件尚未下载成功时跳过，避免产生打不开的附件记录
                        String storedName = file.getName();
                        String mime = a.optString("mime_type", "");
                        if (mime == null || mime.trim().isEmpty()) mime = mimeForName(name);
                        long size = a.optLong("size", 0);
                        if (size <= 0) size = file.length();
                        String createdAt = a.optString("created_at", "");
                        if (createdAt == null || createdAt.isEmpty()) createdAt = nowDB();
                        ContentValues v = new ContentValues();
                        v.put("transaction_id", txId);
                        v.put("file_name", name);
                        v.put("stored_name", storedName);
                        v.put("mime_type", mime);
                        v.put("size", size);
                        v.put("created_at", createdAt);
                        v.put("sync_uuid", attUuid);
                        db.insertOrThrow("transaction_attachments", null, v);
                        usedStored.add(storedName);
                    }
                }

                JSONArray ec = snap.optJSONArray("expense_categories");
                if (ec != null && ec.length() > 0) setMeta(db, "expense_categories", cleanList(ec).toString());
                JSONArray ic = snap.optJSONArray("income_categories");
                if (ic != null && ic.length() > 0) setMeta(db, "income_categories", cleanList(ic).toString());

                db.setTransactionSuccessful();
            } finally {
                db.endTransaction();
            }
            // 全量快照覆盖后重建双端同步记录基线，避免下一次同步误判。
            setMeta(db, "sync_baseline_version", null);
            seedBaselineSyncRecords(db);
            setMeta(db, "sync_baseline_version", "1");
            // 仅清理不再被快照引用的旧附件文件，保留复用中的本地文件。
            if (oldStoredFiles != null) {
                for (String name : oldStoredFiles) {
                    if (name == null || name.isEmpty()) continue;
                    String baseName = new File(name).getName();
                    if (usedStored.contains(baseName)) continue;
                    File file = new File(attachDir, baseName);
                    if (file.exists()) file.delete();
                }
            }
        }
    }

    // ---------- 明细附件 ----------

    private static File attachmentsDir(Context ctx) {
        File dir = new File(ctx.getApplicationContext().getFilesDir(), "attachments");
        if (!dir.exists()) dir.mkdirs();
        return dir;
    }

    private static File stagingDir(Context ctx) {
        File dir = new File(ctx.getApplicationContext().getFilesDir(), "attachment_staging");
        if (!dir.exists()) dir.mkdirs();
        return dir;
    }

    static String mimeForName(String name) {
        String ext = "";
        if (name != null) {
            int dot = name.lastIndexOf('.');
            if (dot >= 0 && dot < name.length() - 1) ext = name.substring(dot + 1).toLowerCase(Locale.US);
        }
        if (ext.isEmpty()) return "application/octet-stream";
        try {
            String m = MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext);
            if (m != null && !m.isEmpty()) return m;
        } catch (Exception ignored) {
        }
        switch (ext) {
            case "jpg":
            case "jpeg":
                return "image/jpeg";
            case "png":
                return "image/png";
            case "gif":
                return "image/gif";
            case "webp":
                return "image/webp";
            case "bmp":
                return "image/bmp";
            case "heic":
            case "heif":
                return "image/heic";
            case "pdf":
                return "application/pdf";
            case "txt":
                return "text/plain";
            default:
                return "application/octet-stream";
        }
    }

    private static String sanitizeAttachmentName(String name) {
        if (name == null) return "";
        int slash = Math.max(name.lastIndexOf('/'), name.lastIndexOf('\\'));
        if (slash >= 0) name = name.substring(slash + 1);
        name = name.replaceAll("[\\p{Cntrl}]", "").trim();
        if (name.isEmpty() || ".".equals(name) || "..".equals(name)) return "";
        if (name.length() > 200) name = name.substring(0, 200);
        return name;
    }

    private static String attachmentExt(String name) {
        if (name == null) return "";
        int dot = name.lastIndexOf('.');
        if (dot < 0 || dot >= name.length() - 1) return "";
        String ext = name.substring(dot + 1).toLowerCase(Locale.US);
        if (ext.length() < 1 || ext.length() > 10) return "";
        for (int i = 0; i < ext.length(); i++) {
            char ch = ext.charAt(i);
            if (!((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9'))) return "";
        }
        return "." + ext;
    }

    private static String readTextFile(File file) throws Exception {
        try (InputStream in = new FileInputStream(file); ByteArrayOutputStream out = new ByteArrayOutputStream()) {
            byte[] buf = new byte[4096];
            int n;
            while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
            return new String(out.toByteArray(), StandardCharsets.UTF_8);
        }
    }

    private static void writeTextFile(File file, String text) throws Exception {
        try (OutputStream out = new FileOutputStream(file)) {
            out.write(text.getBytes(StandardCharsets.UTF_8));
        }
    }

    private static void copyFile(File src, File dst) throws Exception {
        try (InputStream in = new FileInputStream(src); OutputStream out = new FileOutputStream(dst)) {
            byte[] buf = new byte[8192];
            int n;
            while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
            out.flush();
        }
    }

    private static boolean validStagingId(String id) {
        return id != null && id.matches("[a-zA-Z0-9-]{8,64}");
    }

    /**
     * 把 Android Uri（文件选择器或相机输出）复制到应用内部暂存目录，返回暂存元数据。
     * 由 MainActivity 在选择文件/拍照回调中调用，随后由 attachStagedFiles 挂到明细上。
     */
    static JSONObject stageAttachment(Context ctx, Uri uri, String fallbackName, String fallbackMime) throws Exception {
        Context app = ctx.getApplicationContext();
        ContentResolver cr = app.getContentResolver();
        String displayName = "";
        long declaredSize = -1;
        Cursor c = null;
        try {
            c = cr.query(uri, new String[]{OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE}, null, null, null);
            if (c != null && c.moveToFirst()) {
                int ni = c.getColumnIndex(OpenableColumns.DISPLAY_NAME);
                if (ni >= 0 && !c.isNull(ni)) displayName = c.getString(ni);
                int si = c.getColumnIndex(OpenableColumns.SIZE);
                if (si >= 0 && !c.isNull(si)) declaredSize = c.getLong(si);
            }
        } catch (Exception ignored) {
        } finally {
            if (c != null) c.close();
        }
        String name = sanitizeAttachmentName(displayName);
        if (name.isEmpty()) name = sanitizeAttachmentName(fallbackName);
        if (name.isEmpty()) name = "附件";
        String mime = "";
        try {
            mime = cr.getType(uri);
        } catch (Exception ignored) {
        }
        if (mime == null || mime.trim().isEmpty()) mime = fallbackMime == null ? "" : fallbackMime.trim();
        if (mime.isEmpty()) mime = mimeForName(name);
        if (declaredSize > MAX_ATTACHMENT_BYTES) throw new ApiError("单个附件不能超过 20MB");

        File dir = stagingDir(app);
        String stagingId = UUID.randomUUID().toString();
        File bin = new File(dir, stagingId + ".bin");
        File metaFile = new File(dir, stagingId + ".json");
        long total = 0;
        boolean copied = false;
        try (InputStream in = cr.openInputStream(uri); OutputStream out = new FileOutputStream(bin)) {
            if (in == null) throw new ApiError("无法读取所选文件");
            byte[] buf = new byte[8192];
            int n;
            while ((n = in.read(buf)) > 0) {
                total += n;
                if (total > MAX_ATTACHMENT_BYTES) throw new ApiError("单个附件不能超过 20MB");
                out.write(buf, 0, n);
            }
            out.flush();
            copied = true;
        } catch (ApiError e) {
            throw e;
        } catch (Exception e) {
            String msg = e.getMessage();
            throw new ApiError("读取附件失败" + (msg == null || msg.isEmpty() ? "" : "：" + msg));
        } finally {
            if (!copied) bin.delete();
        }
        if (total <= 0) {
            bin.delete();
            throw new ApiError("所选文件为空");
        }
        JSONObject meta = new JSONObject();
        meta.put("staging_id", stagingId);
        meta.put("name", name);
        meta.put("mime", mime);
        meta.put("size", total);
        meta.put("created_at", nowDB());
        try {
            writeTextFile(metaFile, meta.toString());
        } catch (Exception e) {
            bin.delete();
            metaFile.delete();
            throw new ApiError("保存附件失败");
        }
        return meta;
    }

    private static JSONArray listAttachments(SQLiteDatabase db, long txId) throws Exception {
        JSONArray arr = new JSONArray();
        try (Cursor c = db.rawQuery(
                "SELECT id, transaction_id, file_name, stored_name, mime_type, COALESCE(size, 0), COALESCE(created_at, '') " +
                        "FROM transaction_attachments WHERE transaction_id = ? ORDER BY id ASC",
                new String[]{String.valueOf(txId)})) {
            while (c.moveToNext()) {
                JSONObject o = new JSONObject();
                o.put("id", c.getLong(0));
                o.put("transaction_id", c.getLong(1));
                o.put("file_name", c.getString(2));
                o.put("stored_name", c.getString(3));
                o.put("mime_type", c.getString(4));
                o.put("size", c.getLong(5));
                o.put("created_at", c.getString(6));
                arr.put(o);
            }
        }
        return arr;
    }

    private static JSONObject fillAttachments(SQLiteDatabase db, JSONObject tx) throws Exception {
        tx.put("attachments", listAttachments(db, tx.getLong("id")));
        return tx;
    }

    private static JSONArray listTransactionAttachments(SQLiteDatabase db, long txId) throws Exception {
        try (Cursor c = db.rawQuery("SELECT 1 FROM transactions WHERE id = ?", new String[]{String.valueOf(txId)})) {
            if (!c.moveToFirst()) throw new ApiError("记录不存在");
        }
        return listAttachments(db, txId);
    }

    private static JSONObject attachmentPayload(String attachmentUuid, String txUuid, String fileName, String mime, long size, String createdAt) throws Exception {
        JSONObject p = new JSONObject();
        p.put("attachment_uuid", attachmentUuid);
        p.put("transaction_uuid", txUuid);
        p.put("file_name", fileName == null || fileName.isEmpty() ? "附件" : fileName);
        p.put("mime_type", mime == null ? "" : mime);
        p.put("size", size);
        p.put("created_at", createdAt == null ? "" : createdAt);
        return p;
    }

    private static String transactionSyncUuid(SQLiteDatabase db, long txId) {
        String uuid = "";
        try (Cursor c = db.rawQuery("SELECT COALESCE(sync_uuid, '') FROM transactions WHERE id = ?", new String[]{String.valueOf(txId)})) {
            if (c.moveToFirst()) uuid = c.getString(0);
        } catch (Exception ignored) {
        }
        if (uuid == null || uuid.isEmpty()) {
            uuid = UUID.randomUUID().toString();
            ContentValues v = new ContentValues();
            v.put("sync_uuid", uuid);
            db.update("transactions", v, "id = ?", new String[]{String.valueOf(txId)});
        }
        return uuid;
    }

    // 根据明细同步标识读取本机最新明细内容，用于附件上传前在 PC 端确保关联明细存在。
    static JSONObject transactionPayloadBySyncUuid(Context ctx, String syncUuid) {
        if (syncUuid == null || syncUuid.isEmpty()) return null;
        try (SQLiteDatabase db = open(ctx);
             Cursor c = db.rawQuery(
                     "SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(time, '') FROM transactions WHERE sync_uuid = ? LIMIT 1",
                     new String[]{syncUuid})) {
            if (!c.moveToFirst()) return null;
            return txPayload(c.getString(0), c.getString(1), c.getString(2), c.getDouble(3), c.getString(4), c.getString(5), c.getString(6));
        } catch (Exception e) {
            return null;
        }
    }

    static String attachmentFilePath(Context ctx, String syncUuid) {
        if (syncUuid == null || syncUuid.isEmpty()) return null;
        try (SQLiteDatabase db = open(ctx);
             Cursor c = db.rawQuery("SELECT stored_name FROM transaction_attachments WHERE sync_uuid = ? LIMIT 1", new String[]{syncUuid})) {
            if (!c.moveToFirst()) return null;
            String stored = c.getString(0);
            if (stored == null || stored.isEmpty()) return null;
            File file = new File(attachmentsDir(ctx), new File(stored).getName());
            return file.isFile() ? file.getAbsolutePath() : null;
        } catch (Exception e) {
            return null;
        }
    }

    static boolean hasLocalAttachmentFile(Context ctx, String syncUuid) {
        return attachmentFilePath(ctx, syncUuid) != null;
    }

    // PC 端附件下载到本地时使用确定性文件名，保证 applySnapshot 写入的 stored_name 与实际文件一致。
    static String attachmentSyncStoredName(String syncUuid, String fileName) {
        String safe = syncUuid == null ? "" : syncUuid.replaceAll("[^A-Za-z0-9_-]", "");
        if (safe.isEmpty()) safe = UUID.randomUUID().toString().replace("-", "");
        return "sync_" + safe + attachmentExt(sanitizeAttachmentName(fileName));
    }

    static File attachmentSyncTargetFile(Context ctx, String syncUuid, String fileName) {
        return new File(attachmentsDir(ctx), attachmentSyncStoredName(syncUuid, fileName));
    }

    private static JSONArray attachStagedFiles(Context ctx, SQLiteDatabase db, long txId, JSONObject in) throws Exception {
        JSONArray ids = in.optJSONArray("staging_ids");
        if (ids == null || ids.length() == 0) throw new ApiError("请选择要上传的附件");
        List<String> stageIds = new ArrayList<>();
        for (int i = 0; i < ids.length(); i++) {
            String sid = trim(ids.optString(i));
            if (!sid.isEmpty() && !stageIds.contains(sid)) stageIds.add(sid);
        }
        if (stageIds.isEmpty()) throw new ApiError("请选择要上传的附件");
        try (Cursor c = db.rawQuery("SELECT 1 FROM transactions WHERE id = ?", new String[]{String.valueOf(txId)})) {
            if (!c.moveToFirst()) throw new ApiError("记录不存在");
        }
        int existing = 0;
        try (Cursor c = db.rawQuery("SELECT COUNT(1) FROM transaction_attachments WHERE transaction_id = ?", new String[]{String.valueOf(txId)})) {
            if (c.moveToFirst()) existing = c.getInt(0);
        }
        if (existing + stageIds.size() > MAX_ATTACHMENTS_PER_TX) {
            throw new ApiError("每笔记录最多上传 " + MAX_ATTACHMENTS_PER_TX + " 个附件");
        }
        File attachDir = attachmentsDir(ctx);
        File stageDir = stagingDir(ctx);
        List<File> movedFiles = new ArrayList<>();
        List<File> stagedToDelete = new ArrayList<>();
        db.beginTransaction();
        try {
            String txSyncUuid = transactionSyncUuid(db, txId);
            for (String sid : stageIds) {
                if (!validStagingId(sid)) throw new ApiError("附件已失效，请重新选择");
                File bin = new File(stageDir, sid + ".bin");
                File metaFile = new File(stageDir, sid + ".json");
                if (!bin.isFile() || !metaFile.isFile()) throw new ApiError("附件已失效，请重新选择");
                JSONObject meta = new JSONObject(readTextFile(metaFile));
                String name = sanitizeAttachmentName(meta.optString("name", ""));
                if (name.isEmpty()) name = "附件";
                String mime = meta.optString("mime", "");
                if (mime == null || mime.trim().isEmpty()) mime = mimeForName(name);
                long size = bin.length();
                if (size <= 0) throw new ApiError("附件为空，无法上传");
                if (size > MAX_ATTACHMENT_BYTES) throw new ApiError("单个附件不能超过 20MB");
                String stored = UUID.randomUUID().toString().replace("-", "") + attachmentExt(name);
                File target = new File(attachDir, stored);
                movedFiles.add(target);
                copyFile(bin, target);
                String attachmentUuid = UUID.randomUUID().toString();
                String createdAt = nowDB();
                ContentValues v = new ContentValues();
                v.put("transaction_id", txId);
                v.put("file_name", name);
                v.put("stored_name", stored);
                v.put("mime_type", mime);
                v.put("size", size);
                v.put("created_at", createdAt);
                v.put("sync_uuid", attachmentUuid);
                db.insertOrThrow("transaction_attachments", null, v);
                stagedToDelete.add(bin);
                stagedToDelete.add(metaFile);
            }
            if (txSyncUuid != null && !txSyncUuid.isEmpty()) {
                upsertLocalTransactionRecord(db, txSyncUuid, "upsert");
            }
            for (File f : stagedToDelete) {
                if (f.exists()) f.delete();
            }
            db.setTransactionSuccessful();
        } catch (Exception e) {
            for (File f : movedFiles) {
                if (f.exists()) f.delete();
            }
            throw e;
        } finally {
            db.endTransaction();
        }
        return listAttachments(db, txId);
    }

    private static JSONObject deleteAttachment(Context ctx, SQLiteDatabase db, long id) throws Exception {
        String storedName = null;
        String syncUuid = "";
        String txSyncUuid = "";
        try (Cursor c = db.rawQuery("SELECT a.stored_name, COALESCE(a.sync_uuid, ''), COALESCE(t.sync_uuid, '') FROM transaction_attachments a JOIN transactions t ON t.id = a.transaction_id WHERE a.id = ?", new String[]{String.valueOf(id)})) {
            if (!c.moveToFirst()) throw new ApiError("附件不存在");
            storedName = c.getString(0);
            syncUuid = c.getString(1);
            txSyncUuid = c.getString(2);
        }
        db.beginTransaction();
        try {
            db.delete("transaction_attachments", "id = ?", new String[]{String.valueOf(id)});
            if (!txSyncUuid.isEmpty()) upsertLocalTransactionRecord(db, txSyncUuid, "upsert");
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
        if (storedName != null && !storedName.isEmpty()) {
            File file = new File(attachmentsDir(ctx), new File(storedName).getName());
            if (file.exists()) file.delete();
        }
        JSONObject o = new JSONObject();
        o.put("ok", true);
        return o;
    }

    private static JSONObject discardStagedAttachments(Context ctx, JSONObject in) throws Exception {
        JSONArray ids = in.optJSONArray("staging_ids");
        if (ids != null) {
            File dir = stagingDir(ctx);
            for (int i = 0; i < ids.length(); i++) {
                String sid = trim(ids.optString(i));
                if (!validStagingId(sid)) continue;
                new File(dir, sid + ".bin").delete();
                new File(dir, sid + ".json").delete();
            }
        }
        JSONObject o = new JSONObject();
        o.put("ok", true);
        return o;
    }

    private static List<String> storedNamesForTx(SQLiteDatabase db, long txId) {
        List<String> names = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT stored_name FROM transaction_attachments WHERE transaction_id = ?", new String[]{String.valueOf(txId)})) {
            while (c.moveToNext()) {
                String n = c.getString(0);
                if (n != null && !n.isEmpty()) names.add(n);
            }
        } catch (Exception ignored) {
        }
        return names;
    }

    private static List<String> allStoredAttachmentNames(SQLiteDatabase db) {
        List<String> names = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT stored_name FROM transaction_attachments", null)) {
            while (c.moveToNext()) {
                String n = c.getString(0);
                if (n != null && !n.isEmpty()) names.add(n);
            }
        } catch (Exception ignored) {
        }
        return names;
    }

    private static void cleanupStoredFiles(Context ctx, List<String> storedNames) {
        if (storedNames == null || storedNames.isEmpty()) return;
        File dir = attachmentsDir(ctx);
        for (String name : storedNames) {
            if (name == null || name.isEmpty()) continue;
            File file = new File(dir, new File(name).getName());
            if (file.exists()) file.delete();
        }
    }

    static String getDeviceId(Context ctx) {
        try (SQLiteDatabase db = open(ctx)) {
            String id = getMeta(db, "device_id");
            if (id == null || id.isEmpty()) {
                id = UUID.randomUUID().toString();
                setMeta(db, "device_id", id);
            }
            return id;
        }
    }
}