package com.xiaoxiao.accountbook;

import android.database.Cursor;
import android.database.SQLException;
import android.database.sqlite.SQLiteDatabase;

import org.json.JSONObject;

import java.util.ArrayList;
import java.util.List;
import java.util.Locale;

/**
 * 资产余额校准工具：
 * 资产流水直接查询明细账本（transactions），不再维护 asset_ledgers 表。
 * 这里只根据资产期初基准与明细净变动校准 assets.balance。
 */
final class LedgerRebuild {

    private LedgerRebuild() {
    }

    static String trim(String s) {
        return s == null ? "" : s.trim();
    }

    static String nowTimeDB() {
        return new java.text.SimpleDateFormat("HH:mm:ss", Locale.CHINA).format(new java.util.Date());
    }

    /** 规范 HH:mm 或 HH:mm:ss；空返回 ""，非法返回 null。 */
    static String normalizeTimeOfDay(String v) {
        v = trim(v);
        if (v.isEmpty()) return "";
        if (v.length() == 5) v = v + ":00";
        if (!v.matches("([01]\\d|2[0-3]):[0-5]\\d:[0-5]\\d")) return null;
        return v;
    }

    static String timePartFromCreated(String s) {
        s = trim(s).replace('T', ' ');
        if (s.length() >= 19) {
            String t = normalizeTimeOfDay(s.substring(11, 19));
            if (t != null && !t.isEmpty()) return t;
        }
        return "00:00:00";
    }

    static String txOccurredAt(String date, String timeStr, String createdAt) {
        String t = normalizeTimeOfDay(timeStr);
        if (t == null || t.isEmpty()) t = timePartFromCreated(createdAt);
        return trim(date) + " " + t;
    }

    static String normalizeAnchor(String s) {
        s = trim(s).replace('T', ' ');
        if (s.isEmpty()) return "";
        if (s.length() >= 19) return s.substring(0, 19);
        return s;
    }

    /** 只统计记账时间严格晚于 anchor 的明细净变动；设置余额之前的明细不改变余额。 */
    private static double transactionNetAfter(SQLiteDatabase db, String assetName, String anchor) {
        double net = 0.0;
        try (Cursor c = db.rawQuery("SELECT kind, amount, date, COALESCE(time, ''), COALESCE(created_at, '') FROM transactions WHERE channel = ?", new String[]{assetName})) {
            while (c.moveToNext()) {
                String occurred = normalizeAnchor(txOccurredAt(c.getString(2), c.getString(3), c.getString(4)));
                if (occurred.compareTo(anchor) <= 0) continue;
                double amt = LocalApi.round2(c.getDouble(1));
                net = LocalApi.round2(net + ("income".equals(c.getString(0)) ? amt : -amt));
            }
        }
        return net;
    }

    /** 按余额锚点及锚点之后的明细账本重新计算 assets.balance。 */
    static void rebuildAssetLedger(SQLiteDatabase db, long assetID) throws Exception {
        String assetName;
        double assetBalance;
        int pending;
        boolean hasOpening;
        double opening;
        String anchor;
        try (Cursor c = db.rawQuery("SELECT name, balance, COALESCE(balance_pending, 0), sync_opening_balance, balance_set_at FROM assets WHERE id = ?", new String[]{String.valueOf(assetID)})) {
            if (!c.moveToFirst()) return;
            assetName = c.getString(0);
            assetBalance = c.getDouble(1);
            pending = c.getInt(2);
            hasOpening = !c.isNull(3);
            opening = hasOpening ? c.getDouble(3) : 0.0;
            anchor = c.isNull(4) ? "" : normalizeAnchor(c.getString(4));
        }
        if (pending != 0) return;
        if (anchor.isEmpty()) {
            android.content.ContentValues av = new android.content.ContentValues();
            av.put("sync_opening_balance", LocalApi.round2(assetBalance));
            av.put("sync_manual_delta", 0.0);
            av.put("balance_set_at", LocalApi.nowDB());
            db.update("assets", av, "id = ?", new String[]{String.valueOf(assetID)});
            return;
        }
        double txNet = transactionNetAfter(db, assetName, anchor);
        double base = hasOpening ? LocalApi.round2(opening) : LocalApi.round2(LocalApi.round2(assetBalance) - txNet);
        double finalBalance = LocalApi.round2(base + txNet);
        if (LocalApi.round2(assetBalance) != finalBalance || !hasOpening || LocalApi.round2(opening) != base) {
            android.content.ContentValues av = new android.content.ContentValues();
            av.put("balance", finalBalance);
            av.put("sync_opening_balance", base);
            av.put("sync_manual_delta", 0.0);
            av.put("balance_set_at", anchor);
            db.update("assets", av, "id = ?", new String[]{String.valueOf(assetID)});
        }
    }

    /** 用户填写当前余额：以当前时刻为锚点，此前明细视为已被余额吸收。 */
    static void reversePendingAssetBalance(SQLiteDatabase db, long assetID, String assetName, double targetBalance) throws Exception {
        targetBalance = LocalApi.round2(targetBalance);
        android.content.ContentValues av = new android.content.ContentValues();
        av.put("balance", targetBalance);
        av.put("sync_opening_balance", targetBalance);
        av.put("sync_manual_delta", 0.0);
        av.put("balance_pending", 0);
        av.put("balance_set_at", LocalApi.nowDB());
        db.update("assets", av, "id = ?", new String[]{String.valueOf(assetID)});
        rebuildAssetLedger(db, assetID);
    }

    static void rebuildAssetLedgerByName(SQLiteDatabase db, String name) throws Exception {
        name = trim(name);
        if (name.isEmpty()) return;
        long id = -1;
        try (Cursor c = db.rawQuery("SELECT id FROM assets WHERE name = ? LIMIT 1", new String[]{name})) {
            if (c.moveToFirst()) id = c.getLong(0);
        }
        if (id >= 0) rebuildAssetLedger(db, id);
    }

    static void rebuildAssetLedgersForNames(SQLiteDatabase db, String... names) throws Exception {
        List<String> seen = new ArrayList<>();
        for (String name : names) {
            name = trim(name);
            if (name.isEmpty() || seen.contains(name)) continue;
            seen.add(name);
            rebuildAssetLedgerByName(db, name);
        }
    }

    static void rebuildAllAssetLedgers(SQLiteDatabase db) throws Exception {
        List<Long> ids = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT id FROM assets ORDER BY id", null)) {
            while (c.moveToNext()) ids.add(c.getLong(0));
        }
        for (Long id : ids) rebuildAssetLedger(db, id);
    }

    /** 为尚无余额锚点的非待设置资产以当前余额和当前时刻建立锚点（余额不变）。 */
    static void fillMissingOpeningBalances(SQLiteDatabase db) {
        android.content.ContentValues av = new android.content.ContentValues();
        av.put("balance_set_at", LocalApi.nowDB());
        db.execSQL("UPDATE assets SET sync_opening_balance = balance, sync_manual_delta = 0, balance_set_at = ? " +
                "WHERE COALESCE(balance_pending, 0) = 0 AND (balance_set_at IS NULL OR TRIM(balance_set_at) = '')",
                new Object[]{LocalApi.nowDB()});
    }

    static void migrateBalanceAnchorV9(SQLiteDatabase db) {
        android.content.ContentValues av = new android.content.ContentValues();
        av.put("balance_set_at", LocalApi.nowDB());
        db.execSQL("UPDATE assets SET sync_opening_balance = balance, sync_manual_delta = 0, balance_set_at = ? " +
                "WHERE COALESCE(balance_pending, 0) = 0 AND (balance_set_at IS NULL OR TRIM(balance_set_at) = '')",
                new Object[]{LocalApi.nowDB()});
        try {
            rebuildAllAssetLedgers(db);
        } catch (Exception ignored) {
        }
    }

    // ---------- 旧库升级：补齐 time、重算余额、补齐历史同步载荷 ----------

    /** 升级到 v8：删除 asset_ledgers 表，并把旧余额折成新的期初基准（资产余额保持不变）。 */
    static void migrateDropAssetLedgersV8(SQLiteDatabase db) {
        boolean exists = false;
        try (Cursor c = db.rawQuery("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'asset_ledgers'", null)) {
            exists = c.moveToFirst();
        }
        if (!exists) return;
        List<Object[]> rows = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT id, name, balance, COALESCE(sync_manual_delta, 0), COALESCE(balance_pending, 0) FROM assets ORDER BY id", null)) {
            while (c.moveToNext()) rows.add(new Object[]{c.getLong(0), c.getString(1), c.getDouble(2), c.getDouble(3), c.getInt(4)});
        }
        for (Object[] row : rows) {
            long id = (Long) row[0];
            double bal = (Double) row[2];
            int pending = (Integer) row[4];
            if (pending != 0) continue;
            android.content.ContentValues av = new android.content.ContentValues();
            av.put("sync_opening_balance", LocalApi.round2(bal));
            av.put("sync_manual_delta", 0.0);
            av.put("balance_set_at", LocalApi.nowDB());
            db.update("assets", av, "id = ?", new String[]{String.valueOf(id)});
        }
        db.execSQL("DROP TABLE IF EXISTS asset_ledgers");
        try {
            rebuildAllAssetLedgers(db);
        } catch (Exception ignored) {
        }
    }

    static void migrateTransactionTimeV5(SQLiteDatabase db) {
        db.execSQL("UPDATE transactions SET time = COALESCE(NULLIF(substr(replace(COALESCE(created_at,''),'T',' '),12,8),''),'00:00:00') " +
                "WHERE time IS NULL OR TRIM(time) = ''");
        try {
            rebuildAllAssetLedgers(db);
        } catch (Exception ignored) {
        }
        patchSyncRecordsTime(db);
        patchSyncConflictsTime(db);
        LocalApi.setMeta(db, "transaction_time_ledger_v1", "1");
    }

    private static boolean patchPayloadTime(SQLiteDatabase db, JSONObject m, String uuid) throws Exception {
        String raw = trim(m.optString("time", ""));
        if (!raw.isEmpty()) {
            String norm = normalizeTimeOfDay(raw);
            if (norm != null && !norm.isEmpty()) {
                if (!norm.equals(raw)) {
                    m.put("time", norm);
                    return true;
                }
                return false;
            }
        }
        String t = "";
        if (uuid != null && !uuid.isEmpty()) {
            try (Cursor c = db.rawQuery("SELECT COALESCE(time, ''), COALESCE(created_at, '') FROM transactions WHERE sync_uuid = ? LIMIT 1", new String[]{uuid})) {
                if (c.moveToFirst()) {
                    String nt = normalizeTimeOfDay(c.getString(0));
                    if (nt != null && !nt.isEmpty()) t = nt;
                    if (t.isEmpty()) t = timePartFromCreated(c.getString(1));
                }
            }
        }
        if (t.isEmpty()) t = timePartFromCreated(m.optString("created_at", ""));
        if (t.isEmpty()) t = "00:00:00";
        m.put("time", t);
        return true;
    }

    private static void patchSyncRecordsTime(SQLiteDatabase db) {
        List<String[]> items = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT entity_uuid, payload_json FROM sync_records WHERE entity_type = 'transaction' AND action != 'delete'", null)) {
            while (c.moveToNext()) items.add(new String[]{c.getString(0), c.getString(1)});
        } catch (Exception e) {
            return;
        }
        for (String[] it : items) {
            try {
                JSONObject m = new JSONObject(it[1]);
                if (!patchPayloadTime(db, m, it[0])) continue;
                android.content.ContentValues v = new android.content.ContentValues();
                v.put("payload_json", m.toString());
                db.update("sync_records", v, "entity_type = 'transaction' AND entity_uuid = ?", new String[]{it[0]});
            } catch (Exception ignored) {
            }
        }
    }

    private static void patchSyncConflictsTime(SQLiteDatabase db) {
        List<String[]> items = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT entity_uuid, COALESCE(pc_payload, '{}'), COALESCE(android_payload, '{}'), COALESCE(pc_action, ''), COALESCE(android_action, '') FROM sync_conflicts WHERE entity_type = 'transaction'", null)) {
            while (c.moveToNext()) items.add(new String[]{c.getString(0), c.getString(1), c.getString(2), c.getString(3), c.getString(4)});
        } catch (Exception e) {
            return;
        }
        for (String[] it : items) {
            String pcAction = it.length > 3 ? it[3] : "";
            String andAction = it.length > 4 ? it[4] : "";
            boolean changed = false;
            String pcNew = it[1], andNew = it[2];
            if (!"delete".equals(pcAction)) {
                try {
                    JSONObject m = new JSONObject(it[1]);
                    if (patchPayloadTime(db, m, it[0])) {
                        pcNew = m.toString();
                        changed = true;
                    }
                } catch (Exception ignored) {
                }
            }
            if (!"delete".equals(andAction)) {
                try {
                    JSONObject m = new JSONObject(it[2]);
                    if (patchPayloadTime(db, m, it[0])) {
                        andNew = m.toString();
                        changed = true;
                    }
                } catch (Exception ignored) {
                }
            }
            if (!changed) continue;
            android.content.ContentValues v = new android.content.ContentValues();
            v.put("pc_payload", pcNew);
            v.put("android_payload", andNew);
            db.update("sync_conflicts", v, "entity_type = 'transaction' AND entity_uuid = ?", new String[]{it[0]});
        }
    }
}
