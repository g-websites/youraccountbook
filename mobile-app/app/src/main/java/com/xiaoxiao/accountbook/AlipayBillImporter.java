package com.xiaoxiao.accountbook;

import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;

import org.json.JSONArray;
import org.json.JSONObject;

import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.Charset;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Date;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;

/**
 * 支付宝交易明细 CSV 导入（与 PC 端保持同一套映射、去重、自动建账户与待设置余额规则）。
 */
final class AlipayBillImporter {

    private static final String ALIPAY_ACCOUNT_BALANCE = "支付宝账户余额";
    private static final String IMPORT_NOTE = "支付宝账单导入自动创建";

    private AlipayBillImporter() {
    }

    static class RawRow {
        String occurredAt = "";
        String category = "";
        String counterparty = "";
        String product = "";
        String direction = "";
        String amount = "";
        String payment = "";
        String status = "";
        String orderNo = "";
    }

    static class ImportRow {
        String date;
        String time;
        String kind;
        String category;
        String channel;
        double amount;
        String note;
        String orderNo;
    }

    static JSONObject importAlipay(Context ctx, String fileName, byte[] raw) throws Exception {
        JSONObject result = new JSONObject();
        result.put("provider", "alipay");
        result.put("file_name", fileName == null ? "" : fileName);
        result.put("total", 0);
        result.put("imported", 0);
        result.put("expense_count", 0);
        result.put("income_count", 0);
        result.put("duplicate_count", 0);
        result.put("internal_count", 0);
        result.put("invalid_count", 0);
        result.put("created_accounts", new JSONArray());
        result.put("existing_accounts", new JSONArray());
        if (raw == null || raw.length == 0) throw new LocalApi.ApiError("账单文件为空");
        if (raw.length > 20 * 1024 * 1024) throw new LocalApi.ApiError("账单文件不能超过 20MB");

        List<RawRow> rows = parseRows(raw);
        result.put("total", rows.size());
        if (rows.isEmpty()) return result;

        int invalidCount = 0;
        int internalCount = 0;
        int duplicateCount = 0;
        List<ImportRow> prepared = new ArrayList<>();
        Set<String> seenOrders = new HashSet<>();
        for (RawRow row : rows) {
            // 余额宝-自动转入属于支付宝资产内部划转；余额宝与支付宝账户余额已归为同一账户，跳过避免虚增收支。
            if (row.product.contains("余额宝-自动转入")) {
                internalCount++;
                continue;
            }
            String orderNo = row.orderNo.trim();
            if (orderNo.isEmpty()) {
                invalidCount++;
                continue;
            }
            if (seenOrders.contains(orderNo)) {
                duplicateCount++;
                continue;
            }
            seenOrders.add(orderNo);

            String[] dt = parseDateTime(row.occurredAt);
            if (dt == null) {
                invalidCount++;
                continue;
            }
            Double amount = parseAmount(row.amount);
            if (amount == null) {
                invalidCount++;
                continue;
            }
            String kind = resolveKind(row.direction, row.status, row.category, row.product);
            if (kind == null) {
                invalidCount++;
                continue;
            }
            String category = row.category.trim();
            if (category.isEmpty()) category = "其他";
            category = truncateChars(category, 30);
            String channel = normalizeChannel(row.payment);
            ImportRow ir = new ImportRow();
            ir.date = dt[0];
            ir.time = dt[1];
            ir.kind = kind;
            ir.category = category;
            ir.channel = channel;
            ir.amount = amount;
            ir.note = buildNote(row.counterparty, row.product);
            ir.orderNo = orderNo;
            prepared.add(ir);
        }
        result.put("invalid_count", invalidCount);
        result.put("internal_count", internalCount);
        result.put("duplicate_count", duplicateCount);
        if (prepared.isEmpty()) return result;

        int imported = 0;
        int expenseCount = 0;
        int incomeCount = 0;
        JSONArray createdAccounts = new JSONArray();
        JSONArray existingAccounts = new JSONArray();

        try (SQLiteDatabase db = LocalApi.open(ctx)) {
            db.beginTransaction();
            try {
                Map<String, long[]> assetMap = new HashMap<>();
                Map<String, String> assetUuidMap = new HashMap<>();
                try (Cursor c = db.rawQuery("SELECT id, name, COALESCE(sync_uuid, '') FROM assets ORDER BY id", null)) {
                    while (c.moveToNext()) {
                        String name = c.getString(1);
                        if (assetMap.containsKey(name)) continue;
                        assetMap.put(name, new long[]{c.getLong(0)});
                        assetUuidMap.put(name, c.getString(2));
                    }
                }
                Set<String> createdSet = new HashSet<>();
                Set<String> existingSet = new HashSet<>();
                List<Long> rebuildIds = new ArrayList<>();

                for (ImportRow row : prepared) {
                    boolean dupInDb = false;
                    try (Cursor c = db.rawQuery("SELECT id FROM transactions WHERE external_order_no = ? LIMIT 1", new String[]{row.orderNo})) {
                        dupInDb = c.moveToFirst();
                    }
                    if (dupInDb) {
                        duplicateCount++;
                        continue;
                    }

                    long assetId;
                    String assetUuid;
                    long[] existing = assetMap.get(row.channel);
                    if (existing == null) {
                        String now = LocalApi.nowDB();
                        assetUuid = UUID.randomUUID().toString();
                        ContentValues av = new ContentValues();
                        av.put("name", row.channel);
                        av.put("kind", LocalApi.inferAssetKind(row.channel));
                        av.put("balance", 0.0);
                        av.put("note", IMPORT_NOTE);
                        av.put("created_at", now);
                        av.put("sync_uuid", assetUuid);
                        av.put("sync_opening_balance", 0.0);
                        av.put("sync_manual_delta", 0.0);
                        av.put("balance_pending", 1);
                        assetId = db.insertOrThrow("assets", null, av);
                        LocalApi.upsertLocalAssetRecord(db, assetUuid);
                        assetMap.put(row.channel, new long[]{assetId});
                        assetUuidMap.put(row.channel, assetUuid);
                        if (createdSet.add(row.channel)) createdAccounts.put(row.channel);
                    } else {
                        assetId = existing[0];
                        assetUuid = assetUuidMap.get(row.channel);
                        if (assetUuid == null || assetUuid.isEmpty()) {
                            assetUuid = UUID.randomUUID().toString();
                            ContentValues uv = new ContentValues();
                            uv.put("sync_uuid", assetUuid);
                            db.update("assets", uv, "id = ?", new String[]{String.valueOf(assetId)});
                            assetUuidMap.put(row.channel, assetUuid);
                        }
                        if (!createdSet.contains(row.channel) && existingSet.add(row.channel)) {
                            existingAccounts.put(row.channel);
                            rebuildIds.add(assetId);
                        }
                    }

                    String txUuid = UUID.randomUUID().toString();
                    String occurredAt = row.date + " " + row.time;
                    ContentValues tv = new ContentValues();
                    tv.put("kind", row.kind);
                    tv.put("category", row.category);
                    tv.put("channel", row.channel);
                    tv.put("amount", row.amount);
                    tv.put("note", row.note);
                    tv.put("date", row.date);
                    tv.put("time", row.time);
                    tv.put("created_at", occurredAt);
                    tv.put("sync_uuid", txUuid);
                    tv.put("sync_derived", 0);
                    tv.put("external_order_no", row.orderNo);
                    db.insertOrThrow("transactions", null, tv);
                    LocalApi.upsertLocalTransactionRecord(db, txUuid, "upsert");
                    imported++;
                    if ("income".equals(row.kind)) incomeCount++;
                    else expenseCount++;
                }
                for (Long id : rebuildIds) {
                    LedgerRebuild.rebuildAssetLedger(db, id);
                }
                result.put("imported", imported);
                result.put("expense_count", expenseCount);
                result.put("income_count", incomeCount);
                result.put("duplicate_count", duplicateCount);
                result.put("created_accounts", createdAccounts);
                result.put("existing_accounts", existingAccounts);
                db.setTransactionSuccessful();
            } finally {
                db.endTransaction();
            }
        }
        return result;
    }

    static List<RawRow> parseRows(byte[] raw) throws Exception {
        String text = decodeCsv(raw);
        text = text.replace("\r\n", "\n").replace('\r', '\n');
        String[] lines = text.split("\n", -1);
        int headerLine = -1;
        for (int i = 0; i < lines.length; i++) {
            String clean = lines[i].replace("\uFEFF", "").trim();
            if (clean.contains("交易时间") && clean.contains("金额") && clean.contains("交易订单号")) {
                headerLine = i;
                break;
            }
        }
        if (headerLine < 0) throw new LocalApi.ApiError("未找到支付宝账单表头，请确认选择的是支付宝导出的交易明细 CSV");

        StringBuilder sb = new StringBuilder();
        for (int i = headerLine; i < lines.length; i++) {
            if (i > headerLine) sb.append('\n');
            sb.append(lines[i]);
        }
        List<List<String>> records = parseCsv(sb.toString());
        if (records.isEmpty()) throw new LocalApi.ApiError("读取表头失败：账单文件为空");
        List<String> header = records.get(0);
        int timeIdx = headerIndex(header, "交易时间");
        int categoryIdx = headerIndex(header, "交易分类");
        int counterpartyIdx = headerIndex(header, "交易对方");
        int productIdx = headerIndex(header, "商品说明");
        int directionIdx = headerIndex(header, "收/支", "收支");
        int amountIdx = headerIndex(header, "金额");
        int paymentIdx = headerIndex(header, "收/付款方式", "收付款方式");
        int statusIdx = headerIndex(header, "交易状态");
        int orderIdx = headerIndex(header, "交易订单号");
        if (timeIdx < 0 || categoryIdx < 0 || counterpartyIdx < 0 || productIdx < 0 || directionIdx < 0
                || amountIdx < 0 || paymentIdx < 0 || statusIdx < 0 || orderIdx < 0) {
            throw new LocalApi.ApiError("账单表头缺少必要列，请使用支付宝导出的交易明细 CSV");
        }

        List<RawRow> out = new ArrayList<>();
        for (int i = 1; i < records.size(); i++) {
            List<String> record = records.get(i);
            RawRow row = new RawRow();
            row.occurredAt = field(record, timeIdx);
            row.category = field(record, categoryIdx);
            row.counterparty = field(record, counterpartyIdx);
            row.product = field(record, productIdx);
            row.direction = field(record, directionIdx);
            row.amount = field(record, amountIdx);
            row.payment = field(record, paymentIdx);
            row.status = field(record, statusIdx);
            row.orderNo = field(record, orderIdx);
            if (row.occurredAt.isEmpty() && row.orderNo.isEmpty() && row.amount.isEmpty()) continue;
            out.add(row);
        }
        return out;
    }

    private static String decodeCsv(byte[] data) throws Exception {
        int offset = 0;
        if (data.length >= 3 && (data[0] & 0xFF) == 0xEF && (data[1] & 0xFF) == 0xBB && (data[2] & 0xFF) == 0xBF) {
            offset = 3;
        }
        String utf8 = tryDecodeUtf8(data, offset);
        if (utf8 != null && utf8.contains("交易时间")) return utf8.replace("\uFEFF", "");
        try {
            Charset gb = Charset.forName("GB18030");
            return new String(data, gb).replace("\uFEFF", "");
        } catch (Exception e) {
            if (utf8 != null) return utf8.replace("\uFEFF", "");
            throw new LocalApi.ApiError("无法识别账单文件编码");
        }
    }

    private static String tryDecodeUtf8(byte[] data, int offset) {
        try {
            return StandardCharsets.UTF_8.newDecoder()
                    .onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT)
                    .decode(ByteBuffer.wrap(data, offset, data.length - offset)).toString();
        } catch (CharacterCodingException e) {
            return null;
        }
    }

    private static int headerIndex(List<String> header, String... names) {
        Map<String, Integer> map = new HashMap<>();
        for (int i = 0; i < header.size(); i++) {
            String key = header.get(i).replace("\uFEFF", "").replace(" ", "").replace("\t", "").trim();
            map.put(key, i);
        }
        for (String name : names) {
            Integer idx = map.get(name);
            if (idx != null) return idx;
        }
        return -1;
    }

    private static String field(List<String> record, int idx) {
        if (idx < 0 || idx >= record.size()) return "";
        return record.get(idx) == null ? "" : record.get(idx).trim();
    }

    static List<List<String>> parseCsv(String text) {
        List<List<String>> rows = new ArrayList<>();
        List<String> row = new ArrayList<>();
        StringBuilder field = new StringBuilder();
        boolean inQuotes = false;
        int len = text.length();
        for (int i = 0; i < len; i++) {
            char ch = text.charAt(i);
            if (inQuotes) {
                if (ch == '"') {
                    if (i + 1 < len && text.charAt(i + 1) == '"') {
                        field.append('"');
                        i++;
                    } else {
                        inQuotes = false;
                    }
                } else {
                    field.append(ch);
                }
                continue;
            }
            if (ch == '"') {
                inQuotes = true;
            } else if (ch == ',') {
                row.add(field.toString());
                field.setLength(0);
            } else if (ch == '\r') {
                // skip CR, newline handled by LF
            } else if (ch == '\n') {
                row.add(field.toString());
                field.setLength(0);
                rows.add(row);
                row = new ArrayList<>();
            } else {
                field.append(ch);
            }
        }
        if (field.length() > 0 || !row.isEmpty()) {
            row.add(field.toString());
            rows.add(row);
        }
        return rows;
    }

    private static Double parseAmount(String raw) {
        if (raw == null) return null;
        String s = raw.trim()
                .replace(",", "").replace("，", "")
                .replace("¥", "").replace("￥", "")
                .replace(" ", "").replace("\t", "");
        if (s.isEmpty()) return null;
        try {
            double v = Double.parseDouble(s);
            if (Double.isNaN(v) || Double.isInfinite(v) || v <= 0) return null;
            return LocalApi.round2(v);
        } catch (Exception e) {
            return null;
        }
    }

    private static String[] parseDateTime(String raw) {
        if (raw == null) return null;
        String s = raw.trim();
        if (s.isEmpty()) return null;
        String[] patterns = {
                "yyyy-MM-dd HH:mm:ss", "yyyy-MM-dd HH:mm",
                "yyyy/MM/dd HH:mm:ss", "yyyy/MM/dd HH:mm",
                "yyyy-MM-dd", "yyyy/MM/dd"
        };
        for (String p : patterns) {
            try {
                SimpleDateFormat fmt = new SimpleDateFormat(p, Locale.CHINA);
                fmt.setLenient(false);
                Date d = fmt.parse(s);
                if (d == null) continue;
                String date = new SimpleDateFormat("yyyy-MM-dd", Locale.CHINA).format(d);
                String time = new SimpleDateFormat("HH:mm:ss", Locale.CHINA).format(d);
                return new String[]{date, time};
            } catch (Exception ignored) {
            }
        }
        return null;
    }

    private static String resolveKind(String direction, String status, String category, String product) {
        direction = direction == null ? "" : direction.trim();
        status = status == null ? "" : status.trim();
        category = category == null ? "" : category.trim();
        product = product == null ? "" : product;
        if ("支出".equals(direction)) return "expense";
        if ("收入".equals(direction)) return "income";
        if ("不计收支".equals(direction)) {
            if ("退款成功".equals(status) || product.trim().startsWith("退款")
                    || category.equals("退款") || product.contains("收益发放")) {
                return "income";
            }
            return "expense";
        }
        return null;
    }

    private static String normalizeChannel(String raw) {
        String s = raw == null ? "" : raw.trim();
        int idx = -1;
        int i1 = s.indexOf('&');
        int i2 = s.indexOf('＆');
        if (i1 >= 0) idx = i1;
        if (i2 >= 0 && (idx < 0 || i2 < idx)) idx = i2;
        if (idx >= 0) s = s.substring(0, idx).trim();
        if (s.isEmpty() || "账户余额".equals(s) || "余额宝".equals(s) || ALIPAY_ACCOUNT_BALANCE.equals(s)) {
            return ALIPAY_ACCOUNT_BALANCE;
        }
        if (s.startsWith("余额宝")) return ALIPAY_ACCOUNT_BALANCE;
        return truncateChars(s, 30);
    }

    private static String buildNote(String counterparty, String product) {
        String a = counterparty == null ? "" : counterparty.trim();
        String b = product == null ? "" : product.trim();
        if (a.isEmpty()) return truncateChars(b, 300);
        if (b.isEmpty()) return truncateChars(a, 300);
        return truncateChars(a + " " + b, 300);
    }

    private static String truncateChars(String s, int maxCodePoints) {
        if (s == null) return "";
        int count = s.codePointCount(0, s.length());
        if (count <= maxCodePoints) return s;
        int end = s.offsetByCodePoints(0, maxCodePoints);
        return s.substring(0, end);
    }
}
