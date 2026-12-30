package com.xiaoxiao.accountbook;

import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;

import org.json.JSONArray;
import org.json.JSONObject;
import org.xmlpull.v1.XmlPullParser;
import org.xmlpull.v1.XmlPullParserFactory;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Calendar;
import java.util.Date;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.TimeZone;
import java.util.UUID;
import java.util.zip.ZipEntry;
import java.util.zip.ZipInputStream;

/**
 * 微信支付账单 xlsx 导入（与 PC 端保持同一套映射、去重、自动建账户与待设置余额规则）。
 * 分类留空供用户后续补全；支付方式「零钱」与所有收入统一计入「微信零钱」。
 */
final class WechatBillImporter {

    private static final String WECHAT_ZERO_WALLET = "微信零钱";
    private static final String IMPORT_NOTE = "微信账单导入自动创建";
    private static final int MAX_XML_BYTES = 64 * 1024 * 1024;

    private WechatBillImporter() {
    }

    static class RawRow {
        String occurredAt = "";
        String counterparty = "";
        String product = "";
        String direction = "";
        String amount = "";
        String payment = "";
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

    static JSONObject importWechat(Context ctx, String fileName, byte[] raw) throws Exception {
        JSONObject result = new JSONObject();
        result.put("provider", "wechat");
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
        int duplicateCount = 0;
        List<ImportRow> prepared = new ArrayList<>();
        Set<String> seenOrders = new HashSet<>();
        for (RawRow row : rows) {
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
            String kind = resolveKind(row.direction);
            if (kind == null) {
                invalidCount++;
                continue;
            }
            ImportRow ir = new ImportRow();
            ir.date = dt[0];
            ir.time = dt[1];
            ir.kind = kind;
            ir.category = "";
            ir.channel = normalizeChannel(row.payment, kind);
            ir.amount = amount;
            ir.note = buildNote(row.counterparty, row.product);
            ir.orderNo = orderNo;
            prepared.add(ir);
        }
        result.put("invalid_count", invalidCount);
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
        byte[] sharedStringsBytes = null;
        byte[] worksheetBytes = null;

        try (ZipInputStream zip = new ZipInputStream(new ByteArrayInputStream(raw))) {
            ZipEntry entry;
            while ((entry = zip.getNextEntry()) != null) {
                String name = entry.getName();
                if (entry.isDirectory()) continue;
                if ("xl/sharedStrings.xml".equals(name)) {
                    sharedStringsBytes = readEntryBytes(zip, MAX_XML_BYTES);
                } else if (name.startsWith("xl/worksheets/sheet") && name.endsWith(".xml")) {
                    if (worksheetBytes == null || "xl/worksheets/sheet1.xml".equals(name)) {
                        worksheetBytes = readEntryBytes(zip, MAX_XML_BYTES);
                    }
                }
            }
        } catch (Exception e) {
            throw new LocalApi.ApiError("无法读取微信账单文件，请确认选择的是微信导出的支付账单 xlsx");
        }
        if (worksheetBytes == null) {
            throw new LocalApi.ApiError("未找到微信账单工作表，请确认选择的是微信导出的支付账单 xlsx");
        }

        List<String> sharedStrings = sharedStringsBytes == null ? new ArrayList<>() : parseSharedStrings(sharedStringsBytes);
        List<List<String>> records = parseWorksheetRows(worksheetBytes, sharedStrings);
        if (records.isEmpty()) throw new LocalApi.ApiError("微信账单文件为空");

        int headerRow = -1;
        for (int i = 0; i < records.size(); i++) {
            List<String> header = records.get(i);
            if (headerIndex(header, "交易时间") >= 0
                    && headerIndex(header, "交易单号") >= 0
                    && headerIndex(header, "金额(元)", "金额（元）", "金额") >= 0) {
                headerRow = i;
                break;
            }
        }
        if (headerRow < 0) {
            throw new LocalApi.ApiError("未找到微信账单表头，请确认选择的是微信导出的支付账单 xlsx");
        }

        List<String> header = records.get(headerRow);
        int timeIdx = headerIndex(header, "交易时间");
        int counterpartyIdx = headerIndex(header, "交易对方");
        int productIdx = headerIndex(header, "商品");
        int directionIdx = headerIndex(header, "收/支", "收支");
        int amountIdx = headerIndex(header, "金额(元)", "金额（元）", "金额");
        int paymentIdx = headerIndex(header, "支付方式");
        int orderIdx = headerIndex(header, "交易单号");
        if (timeIdx < 0 || counterpartyIdx < 0 || productIdx < 0 || directionIdx < 0
                || amountIdx < 0 || paymentIdx < 0 || orderIdx < 0) {
            throw new LocalApi.ApiError("微信账单表头缺少必要列，请使用微信导出的支付账单 xlsx");
        }

        List<RawRow> out = new ArrayList<>();
        for (int i = headerRow + 1; i < records.size(); i++) {
            List<String> record = records.get(i);
            RawRow row = new RawRow();
            row.occurredAt = field(record, timeIdx);
            row.counterparty = field(record, counterpartyIdx);
            row.product = field(record, productIdx);
            row.direction = field(record, directionIdx);
            row.amount = field(record, amountIdx);
            row.payment = field(record, paymentIdx);
            row.orderNo = field(record, orderIdx);
            if (row.occurredAt.isEmpty() && row.orderNo.isEmpty() && row.amount.isEmpty() && row.direction.isEmpty()) continue;
            out.add(row);
        }
        return out;
    }

    private static byte[] readEntryBytes(InputStream in, int maxBytes) throws Exception {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        int total = 0;
        while ((n = in.read(buf)) != -1) {
            total += n;
            if (total > maxBytes) throw new LocalApi.ApiError("微信账单文件内容过大");
            out.write(buf, 0, n);
        }
        return out.toByteArray();
    }

    private static XmlPullParser newParser(byte[] xml) throws Exception {
        XmlPullParserFactory factory = XmlPullParserFactory.newInstance();
        factory.setNamespaceAware(false);
        XmlPullParser parser = factory.newPullParser();
        parser.setInput(new ByteArrayInputStream(xml), StandardCharsets.UTF_8.name());
        return parser;
    }

    private static List<String> parseSharedStrings(byte[] xml) throws Exception {
        List<String> out = new ArrayList<>();
        XmlPullParser parser = newParser(xml);
        int event = parser.getEventType();
        StringBuilder current = null;
        while (event != XmlPullParser.END_DOCUMENT) {
            String name = parser.getName();
            if (event == XmlPullParser.START_TAG) {
                if ("si".equals(name)) {
                    current = new StringBuilder();
                } else if ("t".equals(name) && current != null) {
                    current.append(parser.nextText());
                    event = parser.next();
                    continue;
                }
            } else if (event == XmlPullParser.END_TAG && "si".equals(name) && current != null) {
                out.add(current.toString());
                current = null;
            }
            event = parser.next();
        }
        return out;
    }

    private static List<List<String>> parseWorksheetRows(byte[] xml, List<String> sharedStrings) throws Exception {
        List<List<String>> rows = new ArrayList<>();
        XmlPullParser parser = newParser(xml);
        int event = parser.getEventType();
        List<String> currentRow = null;
        int nextCol = 0;
        int cellCol = -1;
        String cellType = "";
        boolean inCell = false;
        String cellRaw = null;
        StringBuilder cellText = new StringBuilder();

        while (event != XmlPullParser.END_DOCUMENT) {
            String name = parser.getName();
            if (event == XmlPullParser.START_TAG) {
                if ("row".equals(name)) {
                    currentRow = new ArrayList<>();
                    nextCol = 0;
                } else if ("c".equals(name)) {
                    String ref = parser.getAttributeValue(null, "r");
                    int col = columnIndex(ref);
                    if (col < 0) col = nextCol;
                    cellCol = col;
                    nextCol = col + 1;
                    String type = parser.getAttributeValue(null, "t");
                    cellType = type == null ? "" : type;
                    cellRaw = null;
                    cellText.setLength(0);
                    inCell = true;
                } else if (inCell && "v".equals(name)) {
                    cellRaw = parser.nextText();
                    event = parser.next();
                    continue;
                } else if (inCell && "t".equals(name)) {
                    cellText.append(parser.nextText());
                    event = parser.next();
                    continue;
                }
            } else if (event == XmlPullParser.END_TAG) {
                if ("c".equals(name) && inCell) {
                    if (currentRow != null && cellCol >= 0) {
                        String value;
                        if ("s".equals(cellType)) {
                            int idx = parseIntSafe(cellRaw);
                            value = idx >= 0 && idx < sharedStrings.size() ? sharedStrings.get(idx) : "";
                        } else if ("inlineStr".equals(cellType)) {
                            value = cellText.toString();
                        } else if ("str".equals(cellType) || "b".equals(cellType) || "e".equals(cellType)) {
                            value = cellRaw == null ? "" : cellRaw;
                        } else {
                            value = cellRaw == null ? cellText.toString() : cellRaw;
                        }
                        while (currentRow.size() <= cellCol) currentRow.add("");
                        currentRow.set(cellCol, value == null ? "" : value);
                    }
                    inCell = false;
                    cellCol = -1;
                    cellRaw = null;
                    cellText.setLength(0);
                } else if ("row".equals(name)) {
                    if (currentRow != null) rows.add(currentRow);
                    currentRow = null;
                }
            }
            event = parser.next();
        }
        return rows;
    }

    private static int columnIndex(String ref) {
        if (ref == null || ref.isEmpty()) return -1;
        int col = 0;
        int count = 0;
        for (int i = 0; i < ref.length(); i++) {
            char ch = ref.charAt(i);
            if (ch >= 'A' && ch <= 'Z') {
                col = col * 26 + (ch - 'A' + 1);
                count++;
            } else if (ch >= 'a' && ch <= 'z') {
                col = col * 26 + (ch - 'a' + 1);
                count++;
            } else {
                break;
            }
        }
        return count > 0 ? col - 1 : -1;
    }

    private static int parseIntSafe(String s) {
        if (s == null) return -1;
        try {
            return (int) Math.floor(Double.parseDouble(s.trim()));
        } catch (Exception e) {
            return -1;
        }
    }

    private static int headerIndex(List<String> header, String... names) {
        Map<String, Integer> map = new HashMap<>();
        for (int i = 0; i < header.size(); i++) {
            String raw = header.get(i);
            if (raw == null) raw = "";
            String key = raw.replace("\uFEFF", "").replace(" ", "").replace("\t", "").replace("\r", "").replace("\n", "").trim();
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
        String v = record.get(idx);
        return v == null ? "" : v.trim();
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
        try {
            double serial = Double.parseDouble(s);
            if (!Double.isNaN(serial) && !Double.isInfinite(serial) && serial > 0) {
                long days = (long) Math.floor(serial);
                double frac = serial - days;
                long secs = Math.round(frac * 86400.0);
                Calendar cal = Calendar.getInstance(TimeZone.getTimeZone("UTC"));
                cal.clear();
                cal.set(1899, Calendar.DECEMBER, 30, 0, 0, 0);
                cal.add(Calendar.DAY_OF_MONTH, (int) days);
                cal.add(Calendar.SECOND, (int) secs);
                Date d = cal.getTime();
                SimpleDateFormat dateFmt = new SimpleDateFormat("yyyy-MM-dd", Locale.CHINA);
                dateFmt.setTimeZone(TimeZone.getTimeZone("UTC"));
                SimpleDateFormat timeFmt = new SimpleDateFormat("HH:mm:ss", Locale.CHINA);
                timeFmt.setTimeZone(TimeZone.getTimeZone("UTC"));
                return new String[]{dateFmt.format(d), timeFmt.format(d)};
            }
        } catch (NumberFormatException ignored) {
        }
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

    private static String resolveKind(String direction) {
        direction = direction == null ? "" : direction.trim();
        if ("支出".equals(direction)) return "expense";
        if ("收入".equals(direction)) return "income";
        return null;
    }

    private static String normalizeChannel(String raw, String kind) {
        if ("income".equals(kind)) return WECHAT_ZERO_WALLET;
        String s = raw == null ? "" : raw.trim();
        if (s.isEmpty() || "/".equals(s)) return WECHAT_ZERO_WALLET;
        if ("零钱".equals(s) || WECHAT_ZERO_WALLET.equals(s)) return WECHAT_ZERO_WALLET;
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
