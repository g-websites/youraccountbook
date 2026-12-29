package com.xiaoxiao.accountbook;

import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;

import org.json.JSONObject;

import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;

/**
 * 按明细的记账日期 + 时分秒统一重建资产流水：
 * 保留初始余额、手动调整、转账/还款本金等非明细流水，清理旧明细流水（含历史撤销行），
 * 再按事件时间升序重新串联 balance_before / balance_after 并回写资产余额。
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

    private static boolean isTransactionLedgerRef(String refType) {
        String r = trim(refType).toLowerCase(Locale.US);
        return "transaction".equals(r) || "transfer_fee".equals(r) || "repayment_fee".equals(r) || "sync_fee".equals(r);
    }

    private static String normalizeLedgerTimestamp(String v) {
        v = trim(v).replace('T', ' ');
        if (v.length() >= 19) return v.substring(0, 19);
        if (v.length() == 16) return v + ":00";
        if (v.length() == 10) return v + " 00:00:00";
        return v;
    }

    private static String reasonKey(long id, double delta) {
        return id + "|" + String.format(Locale.US, "%.2f", LocalApi.round2(delta));
    }

    private static class LedgerEvent {
        String time;
        int priority;
        long seq;
        long preservedId;
        long txId;
        double change;
        String reason;
    }

    static void rebuildAssetLedger(SQLiteDatabase db, long assetID) throws Exception {
        String assetName;
        String assetCreated;
        double assetBalance;
        try (Cursor c = db.rawQuery("SELECT name, balance, COALESCE(created_at, '') FROM assets WHERE id = ?", new String[]{String.valueOf(assetID)})) {
            if (!c.moveToFirst()) return;
            assetName = c.getString(0);
            assetBalance = c.getDouble(1);
            assetCreated = c.getString(2);
        }

        Map<String, String> oldReason = new HashMap<>();
        List<LedgerEvent> events = new ArrayList<>();
        List<Long> deleteIds = new ArrayList<>();
        try (Cursor c = db.rawQuery("SELECT id, COALESCE(ref_type, ''), ref_id, change_amount, COALESCE(reason, ''), COALESCE(created_at, '') FROM asset_ledgers WHERE asset_id = ? ORDER BY id", new String[]{String.valueOf(assetID)})) {
            while (c.moveToNext()) {
                long id = c.getLong(0);
                String refType = c.getString(1);
                boolean hasRef = !c.isNull(2);
                long refId = hasRef ? c.getLong(2) : 0;
                double change = LocalApi.round2(c.getDouble(3));
                String reason = c.getString(4);
                String createdAt = c.getString(5);
                if (isTransactionLedgerRef(refType)) {
                    if (hasRef) oldReason.put(reasonKey(refId, change), reason);
                    deleteIds.add(id);
                    continue;
                }
                String evTime = normalizeLedgerTimestamp(createdAt);
                if (evTime.isEmpty()) evTime = normalizeLedgerTimestamp(assetCreated);
                int priority = reason.contains("初始余额") ? 0 : 2;
                LedgerEvent ev = new LedgerEvent();
                ev.time = evTime;
                ev.priority = priority;
                ev.seq = id;
                ev.preservedId = id;
                ev.change = change;
                ev.reason = reason;
                events.add(ev);
            }
        }
        for (Long id : deleteIds) {
            db.delete("asset_ledgers", "id = ?", new String[]{String.valueOf(id)});
        }

        try (Cursor c = db.rawQuery(
                "SELECT id, kind, amount, category, COALESCE(note, ''), date, COALESCE(time, ''), COALESCE(created_at, ''), COALESCE(sync_derived, 0) " +
                        "FROM transactions WHERE channel = ? ORDER BY date, COALESCE(time, ''), id", new String[]{assetName})) {
            while (c.moveToNext()) {
                long id = c.getLong(0);
                String kind = c.getString(1);
                double amount = LocalApi.round2(c.getDouble(2));
                String category = c.getString(3);
                String note = c.getString(4);
                String date = c.getString(5);
                String txTime = c.getString(6);
                String createdAt = c.getString(7);
                int derived = c.getInt(8);
                double change = LocalApi.round2("income".equals(kind) ? amount : -amount);
                String reason = oldReason.get(reasonKey(id, change));
                if (reason == null || trim(reason).isEmpty()) {
                    if (derived != 0 && !trim(note).isEmpty()) {
                        reason = note;
                    } else {
                        reason = category == null ? "" : category;
                        if (!trim(note).isEmpty()) reason = reason + "（" + note + "）";
                        if (trim(reason).isEmpty()) reason = "income".equals(kind) ? "收入记账" : "支出记账";
                    }
                }
                LedgerEvent ev = new LedgerEvent();
                ev.time = txOccurredAt(date, txTime, createdAt);
                ev.priority = 1;
                ev.seq = id;
                ev.txId = id;
                ev.change = change;
                ev.reason = reason;
                events.add(ev);
            }
        }

        Collections.sort(events, new Comparator<LedgerEvent>() {
            @Override
            public int compare(LedgerEvent a, LedgerEvent b) {
                // 初始余额是流水链起点，始终排在最前（补记更早时间的明细也不改变这一点）。
                if (a.priority == 0 || b.priority == 0) {
                    if (a.priority != b.priority) return Integer.compare(a.priority, b.priority);
                    return Long.compare(a.seq, b.seq);
                }
                int c = a.time.compareTo(b.time);
                if (c != 0) return c;
                c = Integer.compare(a.priority, b.priority);
                if (c != 0) return c;
                return Long.compare(a.seq, b.seq);
            }
        });

        double running = 0.0;
        for (LedgerEvent ev : events) {
            double before = LocalApi.round2(running);
            double after = LocalApi.round2(running + ev.change);
            running = after;
            if (ev.preservedId > 0) {
                android.content.ContentValues uv = new android.content.ContentValues();
                uv.put("asset_name", assetName);
                uv.put("balance_before", before);
                uv.put("balance_after", after);
                db.update("asset_ledgers", uv, "id = ?", new String[]{String.valueOf(ev.preservedId)});
                continue;
            }
            android.content.ContentValues lv = new android.content.ContentValues();
            lv.put("asset_id", assetID);
            lv.put("asset_name", assetName);
            lv.put("change_amount", ev.change);
            lv.put("balance_before", before);
            lv.put("balance_after", after);
            lv.put("reason", ev.reason == null ? "" : ev.reason);
            lv.put("ref_type", "transaction");
            lv.put("ref_id", ev.txId);
            lv.put("created_at", ev.time);
            db.insertOrThrow("asset_ledgers", null, lv);
        }
        if (LocalApi.round2(assetBalance) != LocalApi.round2(running)) {
            android.content.ContentValues av = new android.content.ContentValues();
            av.put("balance", LocalApi.round2(running));
            db.update("assets", av, "id = ?", new String[]{String.valueOf(assetID)});
        }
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

    // ---------- 旧库升级：补齐 time、重建流水、补齐历史同步载荷 ----------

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