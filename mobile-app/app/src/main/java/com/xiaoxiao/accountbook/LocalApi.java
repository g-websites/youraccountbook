package com.xiaoxiao.accountbook;

import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.database.sqlite.SQLiteOpenHelper;

import org.json.JSONArray;
import org.json.JSONObject;

import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Date;
import java.util.Iterator;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.TreeMap;
import java.util.UUID;

/**
 * 移动端本地账本：SQLite 存储 + 与 PC 端口径一致的业务规则，并对需要同步的改动写入 sync_queue。
 * 路由风格对齐 PC 端 /api/*，由 WebView JS 通过桥接同步调用。
 */
public class LocalApi {

    static final String DB_NAME = "accountbook.db";
    static final int DB_VERSION = 1;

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
            createTables(db);
        }
    }

    private static void createTables(SQLiteDatabase db) {
        db.execSQL("CREATE TABLE IF NOT EXISTS transactions (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL, category TEXT NOT NULL, " +
                "channel TEXT NOT NULL, amount REAL NOT NULL, note TEXT, date TEXT NOT NULL, " +
                "created_at TEXT, sync_uuid TEXT)");
        db.execSQL("CREATE INDEX IF NOT EXISTS ix_transactions_sync_uuid ON transactions (sync_uuid)");
        db.execSQL("CREATE TABLE IF NOT EXISTS assets (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, kind TEXT NOT NULL, " +
                "balance REAL NOT NULL DEFAULT 0, note TEXT, created_at TEXT, sync_uuid TEXT)");
        db.execSQL("CREATE TABLE IF NOT EXISTS asset_ledgers (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, asset_id INTEGER NOT NULL, asset_name TEXT NOT NULL, " +
                "change_amount REAL NOT NULL, balance_before REAL NOT NULL, balance_after REAL NOT NULL, " +
                "reason TEXT, ref_type TEXT, ref_id INTEGER, created_at TEXT)");
        db.execSQL("CREATE TABLE IF NOT EXISTS sync_queue (" +
                "id INTEGER PRIMARY KEY AUTOINCREMENT, uuid TEXT NOT NULL, type TEXT NOT NULL, " +
                "occurred_at TEXT NOT NULL, payload_json TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'pending', " +
                "note TEXT, created_at TEXT)");
        db.execSQL("CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT)");
    }

    static synchronized SQLiteDatabase open(Context ctx) {
        SQLiteDatabase db = new DbHelper(ctx.getApplicationContext()).getWritableDatabase();
        seedDefaults(db);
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
                return assetLedger(db, id);
            }
            if (p.startsWith("/api/assets/") && method.equals("PUT")) {
                long id = Long.parseLong(p.split("/")[3]);
                return updateAsset(db, id, in);
            }

            if (p.equals("/api/transactions") && method.equals("GET")) return listTransactions(db, query);
            if (p.equals("/api/transactions") && method.equals("POST")) return createTransaction(db, in);
            if (p.startsWith("/api/transactions/") && method.equals("PUT")) {
                long id = Long.parseLong(p.split("/")[3]);
                return updateTransaction(db, id, in);
            }
            if (p.startsWith("/api/transactions/") && method.equals("DELETE")) {
                long id = Long.parseLong(p.split("/")[3]);
                return deleteTransaction(db, id);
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
        return o;
    }

    private static JSONArray listAssets(SQLiteDatabase db) throws Exception {
        JSONArray arr = new JSONArray();
        try (Cursor c = db.rawQuery("SELECT id, name, kind, balance, note, created_at, sync_uuid FROM assets ORDER BY id", null)) {
            while (c.moveToNext()) arr.put(assetJson(c));
        }
        return arr;
    }

    private static JSONObject assetLedger(SQLiteDatabase db, long assetId) throws Exception {
        JSONObject out = new JSONObject();
        try (Cursor c = db.rawQuery("SELECT id, name, kind, balance, note, created_at, sync_uuid FROM assets WHERE id = ?", new String[]{String.valueOf(assetId)})) {
            if (!c.moveToFirst()) throw new ApiError("资产账户不存在");
            out.put("asset", assetJson(c));
        }
        JSONArray items = new JSONArray();
        try (Cursor c = db.rawQuery("SELECT id, asset_id, asset_name, change_amount, balance_before, balance_after, reason, ref_type, ref_id, created_at FROM asset_ledgers WHERE asset_id = ? ORDER BY id DESC", new String[]{String.valueOf(assetId)})) {
            while (c.moveToNext()) {
                JSONObject o = new JSONObject();
                o.put("id", c.getLong(0));
                o.put("asset_id", c.getLong(1));
                o.put("asset_name", c.getString(2));
                o.put("change_amount", round2(c.getDouble(3)));
                o.put("balance_before", round2(c.getDouble(4)));
                o.put("balance_after", round2(c.getDouble(5)));
                o.put("reason", c.isNull(6) ? "" : c.getString(6));
                o.put("ref_type", c.isNull(7) ? "" : c.getString(7));
                o.put("ref_id", c.isNull(8) ? JSONObject.NULL : c.getLong(8));
                o.put("created_at", c.isNull(9) ? "" : c.getString(9));
                items.put(o);
            }
        }
        out.put("items", items);
        return out;
    }

    private static JSONObject createAsset(SQLiteDatabase db, JSONObject in) throws Exception {
        String name = trim(in.optString("name"));
        if (name.isEmpty()) throw new ApiError("请输入账户名称");
        if (name.length() > 30) throw new ApiError("账户名称不能超过 30 个字符");
        String kind = trim(in.optString("kind"));
        if (kind.isEmpty()) kind = inferAssetKind(name);
        double balance = round2(toDouble(in.opt("balance"), 0));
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
            v.put("balance", balance);
            v.put("note", note);
            v.put("created_at", now);
            v.put("sync_uuid", uuid);
            long id = db.insertOrThrow("assets", null, v);
            ContentValues lv = new ContentValues();
            lv.put("asset_id", id);
            lv.put("asset_name", name);
            lv.put("change_amount", balance);
            lv.put("balance_before", 0);
            lv.put("balance_after", balance);
            lv.put("reason", "登记资产初始余额");
            lv.put("ref_type", "asset");
            lv.put("ref_id", id);
            lv.put("created_at", now);
            db.insertOrThrow("asset_ledgers", null, lv);
            JSONObject payload = new JSONObject();
            payload.put("name", name);
            payload.put("kind", kind);
            payload.put("balance", balance);
            payload.put("note", note);
            enqueue(db, uuid, "asset.create", payload);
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
        db.beginTransaction();
        try {
            try (Cursor c = db.rawQuery("SELECT name, kind, balance, note FROM assets WHERE id = ?", new String[]{String.valueOf(id)})) {
                if (!c.moveToFirst()) throw new ApiError("资产账户不存在");
                name = c.getString(0);
                newKind = in.has("kind") && !trim(in.optString("kind")).isEmpty() ? trim(in.optString("kind")) : c.getString(1);
                oldBalance = round2(c.getDouble(2));
                note = in.has("note") ? trim(in.optString("note")) : (c.isNull(3) ? "" : c.getString(3));
            }
            newBalance = in.has("balance") ? round2(toDouble(in.opt("balance"), oldBalance)) : oldBalance;
            ContentValues v = new ContentValues();
            v.put("kind", newKind);
            v.put("balance", newBalance);
            v.put("note", note);
            db.update("assets", v, "id = ?", new String[]{String.valueOf(id)});
            if (newBalance != oldBalance) {
                ContentValues lv = new ContentValues();
                lv.put("asset_id", id);
                lv.put("asset_name", name);
                lv.put("change_amount", round2(newBalance - oldBalance));
                lv.put("balance_before", oldBalance);
                lv.put("balance_after", newBalance);
                lv.put("reason", "调整资产余额");
                lv.put("ref_type", "asset");
                lv.put("ref_id", id);
                lv.put("created_at", nowDB());
                db.insertOrThrow("asset_ledgers", null, lv);
                JSONObject payload = new JSONObject();
                payload.put("name", name);
                payload.put("balance", newBalance);
                enqueue(db, UUID.randomUUID().toString(), "asset.balance_fix", payload);
            }
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
        return assetLedger(db, id);
    }

    private static void adjustAsset(SQLiteDatabase db, String channel, String kind, double amount, boolean reverse,
                                    String category, Long refId, String note) throws Exception {
        long id;
        String name;
        double balance;
        try (Cursor c = db.rawQuery("SELECT id, name, balance FROM assets WHERE name = ?", new String[]{channel})) {
            if (!c.moveToFirst()) throw new ApiError("资产账户“" + channel + "”不存在，请先在资产台账登记该账户");
            id = c.getLong(0);
            name = c.getString(1);
            balance = c.getDouble(2);
        }
        double before = round2(balance);
        double delta = "income".equals(kind) ? amount : -amount;
        if (reverse) delta = -delta;
        delta = round2(delta);
        double after = round2(before + delta);
        ContentValues av = new ContentValues();
        av.put("balance", after);
        db.update("assets", av, "id = ?", new String[]{String.valueOf(id)});
        String action = category == null || category.isEmpty() ? ("income".equals(kind) ? "收入记账" : "支出记账") : category;
        if (note != null && !note.isEmpty()) action = action + "（" + note + "）";
        if (reverse) action = "撤销" + action;
        ContentValues lv = new ContentValues();
        lv.put("asset_id", id);
        lv.put("asset_name", name);
        lv.put("change_amount", delta);
        lv.put("balance_before", before);
        lv.put("balance_after", after);
        lv.put("reason", action);
        lv.put("ref_type", "transaction");
        if (refId == null) lv.putNull("ref_id");
        else lv.put("ref_id", refId);
        lv.put("created_at", nowDB());
        db.insertOrThrow("asset_ledgers", null, lv);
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
        o.put("created_at", c.isNull(c.getColumnIndexOrThrow("created_at")) ? "" : c.getString(c.getColumnIndexOrThrow("created_at")));
        o.put("sync_uuid", c.isNull(c.getColumnIndexOrThrow("sync_uuid")) ? "" : c.getString(c.getColumnIndexOrThrow("sync_uuid")));
        return o;
    }

    private static JSONArray listTransactions(SQLiteDatabase db, String query) throws Exception {
        Map<String, String> q = parseQuery(query);
        StringBuilder sql = new StringBuilder("SELECT id, kind, category, channel, amount, note, date, created_at, sync_uuid FROM transactions WHERE 1=1");
        List<String> args = new ArrayList<>();
        String kind = q.get("kind");
        if (kind != null && !kind.isEmpty() && !"all".equals(kind)) {
            sql.append(" AND kind = ?");
            args.add(kind);
        }
        String cat = q.get("category");
        if (cat != null && !cat.isEmpty() && !"all".equals(cat)) {
            sql.append(" AND category = ?");
            args.add(cat);
        }
        String kw = q.get("keyword");
        if (kw != null && !kw.isEmpty()) {
            sql.append(" AND (note LIKE ? OR category LIKE ? OR channel LIKE ?)");
            String like = "%" + kw + "%";
            args.add(like);
            args.add(like);
            args.add(like);
        }
        String period = q.get("period");
        String dateKey = q.get("date_key");
        if (period != null && dateKey != null && !dateKey.isEmpty()) {
            if ("month".equals(period)) {
                sql.append(" AND substr(date, 1, 7) = ?");
                args.add(dateKey.length() > 7 ? dateKey.substring(0, 7) : dateKey);
            } else if ("year".equals(period)) {
                sql.append(" AND substr(date, 1, 4) = ?");
                args.add(dateKey.length() > 4 ? dateKey.substring(0, 4) : dateKey);
            }
        }
        sql.append(" ORDER BY date DESC, id DESC");
        JSONArray arr = new JSONArray();
        try (Cursor c = db.rawQuery(sql.toString(), args.toArray(new String[0]))) {
            while (c.moveToNext()) arr.put(txJson(c));
        }
        return arr;
    }

    private static JSONObject getTx(SQLiteDatabase db, long id) throws Exception {
        try (Cursor c = db.rawQuery("SELECT id, kind, category, channel, amount, note, date, created_at, sync_uuid FROM transactions WHERE id = ?", new String[]{String.valueOf(id)})) {
            if (!c.moveToFirst()) throw new ApiError("记录不存在");
            return txJson(c);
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
            v.put("created_at", now);
            v.put("sync_uuid", uuid);
            long id = db.insertOrThrow("transactions", null, v);
            adjustAsset(db, channel, kind, amount, false, category, id, note);
            JSONObject payload = txPayload(kind, category, channel, amount, note, date);
            enqueue(db, uuid, "transaction.create", payload);
            db.setTransactionSuccessful();
            created = getTx(db, id);
        } finally {
            db.endTransaction();
        }
        return created;
    }

    private static JSONObject txPayload(String kind, String category, String channel, double amount, String note, String date) throws Exception {
        JSONObject payload = new JSONObject();
        payload.put("kind", kind);
        payload.put("category", category);
        payload.put("channel", channel);
        payload.put("amount", round2(amount));
        payload.put("note", note == null ? "" : note);
        payload.put("date", date);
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
            validateTx(db, kind, category, channel, amount, date);
            String oldUuid = old.optString("sync_uuid");
            if (oldUuid == null || oldUuid.isEmpty()) {
                oldUuid = UUID.randomUUID().toString();
            }
            adjustAsset(db, old.getString("channel"), old.getString("kind"), old.getDouble("amount"), true,
                    old.getString("category"), id, old.getString("note"));
            adjustAsset(db, channel, kind, amount, false, category, id, note);
            ContentValues v = new ContentValues();
            v.put("kind", kind);
            v.put("category", category);
            v.put("channel", channel);
            v.put("amount", amount);
            v.put("note", note);
            v.put("date", date);
            v.put("sync_uuid", oldUuid);
            db.update("transactions", v, "id = ?", new String[]{String.valueOf(id)});
            enqueue(db, oldUuid, "transaction.update", txPayload(kind, category, channel, amount, note, date));
            db.setTransactionSuccessful();
            updated = getTx(db, id);
        } finally {
            db.endTransaction();
        }
        return updated;
    }

    private static JSONObject deleteTransaction(SQLiteDatabase db, long id) throws Exception {
        db.beginTransaction();
        try {
            JSONObject old = getTx(db, id);
            String uuid = old.optString("sync_uuid");
            if (uuid == null || uuid.isEmpty()) uuid = UUID.randomUUID().toString();
            adjustAsset(db, old.getString("channel"), old.getString("kind"), old.getDouble("amount"), true,
                    old.getString("category"), id, old.getString("note"));
            db.delete("transactions", "id = ?", new String[]{String.valueOf(id)});
            enqueue(db, uuid, "transaction.delete", txPayload(old.getString("kind"), old.getString("category"),
                    old.getString("channel"), old.getDouble("amount"), old.getString("note"), old.getString("date")));
            db.setTransactionSuccessful();
        } finally {
            db.endTransaction();
        }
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
            o.put("pending", countQueue(db, "pending"));
            o.put("failed", countQueue(db, "failed"));
            o.put("synced", countQueue(db, "synced"));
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
            try (Cursor c = db.rawQuery("SELECT kind, category, channel, amount, COALESCE(note, ''), date, COALESCE(created_at, ''), COALESCE(sync_uuid, '') FROM transactions ORDER BY date, id", null)) {
                while (c.moveToNext()) {
                    JSONObject t = new JSONObject();
                    t.put("kind", c.getString(0));
                    t.put("category", c.getString(1));
                    t.put("channel", c.getString(2));
                    t.put("amount", round2(c.getDouble(3)));
                    t.put("note", c.getString(4));
                    t.put("date", c.getString(5));
                    t.put("created_at", c.getString(6));
                    t.put("sync_uuid", c.getString(7));
                    txns.put(t);
                }
            }
            snap.put("transactions", txns);

            JSONArray assets = new JSONArray();
            try (Cursor c = db.rawQuery("SELECT name, kind, balance, COALESCE(note, ''), COALESCE(created_at, ''), COALESCE(sync_uuid, '') FROM assets ORDER BY id", null)) {
                while (c.moveToNext()) {
                    JSONObject a = new JSONObject();
                    a.put("name", c.getString(0));
                    a.put("kind", c.getString(1));
                    a.put("balance", round2(c.getDouble(2)));
                    a.put("note", c.getString(3));
                    a.put("created_at", c.getString(4));
                    a.put("sync_uuid", c.getString(5));
                    assets.put(a);
                }
            }
            snap.put("assets", assets);

            JSONArray ledgers = new JSONArray();
            try (Cursor c = db.rawQuery("SELECT asset_id, asset_name, change_amount, balance_before, balance_after, COALESCE(reason, ''), COALESCE(ref_type, ''), ref_id, COALESCE(created_at, '') FROM asset_ledgers ORDER BY asset_id, id", null)) {
                while (c.moveToNext()) {
                    JSONObject l = new JSONObject();
                    l.put("asset_id", c.getLong(0));
                    l.put("asset_name", c.getString(1));
                    l.put("change_amount", round2(c.getDouble(2)));
                    l.put("balance_before", round2(c.getDouble(3)));
                    l.put("balance_after", round2(c.getDouble(4)));
                    l.put("reason", c.getString(5));
                    l.put("ref_type", c.getString(6));
                    if (c.isNull(7)) l.put("ref_id", JSONObject.NULL);
                    else l.put("ref_id", c.getLong(7));
                    l.put("created_at", c.getString(8));
                    ledgers.put(l);
                }
            }
            snap.put("asset_ledgers", ledgers);

            String ec = getMeta(db, "expense_categories");
            String ic = getMeta(db, "income_categories");
            try { snap.put("expense_categories", ec == null ? new JSONArray() : new JSONArray(ec)); } catch (Exception e) { snap.put("expense_categories", new JSONArray()); }
            try { snap.put("income_categories", ic == null ? new JSONArray() : new JSONArray(ic)); } catch (Exception e) { snap.put("income_categories", new JSONArray()); }
        }
        return snap;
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

    static void applySnapshot(Context ctx, JSONObject snap) throws Exception {
        try (SQLiteDatabase db = open(ctx)) {
            db.beginTransaction();
            try {
                db.delete("transactions", null, null);
                db.delete("asset_ledgers", null, null);
                db.delete("assets", null, null);
                db.delete("sync_queue", "state != 'failed'", null);

                JSONArray assets = snap.optJSONArray("assets");
                Map<String, Long> nameToId = new TreeMap<>();
                if (assets != null) {
                    for (int i = 0; i < assets.length(); i++) {
                        JSONObject a = assets.getJSONObject(i);
                        ContentValues v = new ContentValues();
                        v.put("name", a.optString("name"));
                        v.put("kind", a.optString("kind", inferAssetKind(a.optString("name"))));
                        v.put("balance", round2(a.optDouble("balance", 0)));
                        v.put("note", a.optString("note", ""));
                        v.put("created_at", a.optString("created_at", ""));
                        String su = a.optString("sync_uuid", "");
                        v.put("sync_uuid", su);
                        long id = db.insertOrThrow("assets", null, v);
                        nameToId.put(a.optString("name"), id);
                    }
                }

                JSONArray ledgers = snap.optJSONArray("asset_ledgers");
                if (ledgers != null) {
                    for (int i = 0; i < ledgers.length(); i++) {
                        JSONObject l = ledgers.getJSONObject(i);
                        String assetName = l.optString("asset_name");
                        Long assetId = nameToId.get(assetName);
                        ContentValues v = new ContentValues();
                        v.put("asset_id", assetId == null ? l.optLong("asset_id") : assetId);
                        v.put("asset_name", assetName);
                        v.put("change_amount", round2(l.optDouble("change_amount", 0)));
                        v.put("balance_before", round2(l.optDouble("balance_before", 0)));
                        v.put("balance_after", round2(l.optDouble("balance_after", 0)));
                        v.put("reason", l.optString("reason", ""));
                        v.put("ref_type", l.optString("ref_type", ""));
                        if (l.isNull("ref_id") || l.opt("ref_id") == null) v.putNull("ref_id");
                        else v.put("ref_id", l.optLong("ref_id"));
                        v.put("created_at", l.optString("created_at", ""));
                        db.insertOrThrow("asset_ledgers", null, v);
                    }
                }

                JSONArray txns = snap.optJSONArray("transactions");
                if (txns != null) {
                    for (int i = 0; i < txns.length(); i++) {
                        JSONObject t = txns.getJSONObject(i);
                        ContentValues v = new ContentValues();
                        v.put("kind", t.optString("kind"));
                        v.put("category", t.optString("category"));
                        v.put("channel", t.optString("channel"));
                        v.put("amount", round2(t.optDouble("amount", 0)));
                        v.put("note", t.optString("note", ""));
                        v.put("date", t.optString("date"));
                        v.put("created_at", t.optString("created_at", ""));
                        v.put("sync_uuid", t.optString("sync_uuid", ""));
                        db.insertOrThrow("transactions", null, v);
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