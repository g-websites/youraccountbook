package com.xiaoxiao.accountbook;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.Intent;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Matrix;
import android.graphics.pdf.PdfRenderer;
import android.media.ExifInterface;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.provider.MediaStore;
import android.provider.OpenableColumns;
import android.util.Base64;
import android.view.ActionMode;
import android.view.ViewGroup;
import android.webkit.JavascriptInterface;
import android.webkit.ValueCallback;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.InputStream;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public class MainActivity extends Activity {

    private static final int REQ_PICK_ATTACHMENTS = 1001;
    private static final int REQ_TAKE_PHOTO = 1002;
    private static final int REQ_PICK_BILL = 1003;

    private WebView webView;
    private String pendingAttachmentCallbackId;
    private String pendingBillCallbackId;
    private Uri pendingCameraUri;
    private File pendingCameraFile;
    private final ExecutorService executor = Executors.newSingleThreadExecutor();
    // 附件预览（图片缩放/旋转、PDF 逐页渲染）独立线程，避免阻塞同步请求
    private final ExecutorService previewExecutor = Executors.newSingleThreadExecutor();
    // 在线/下线通知单独串行执行，保证「上线」与「下线」请求按顺序到达 PC 端
    private final ExecutorService presenceExecutor = Executors.newSingleThreadExecutor();
    private final Handler heartbeatHandler = new Handler(Looper.getMainLooper());
    private final Runnable heartbeatRunnable = new Runnable() {
        @Override
        public void run() {
            if (SyncClient.isPaired(MainActivity.this) && !executor.isShutdown()) {
                executor.execute(new Runnable() {
                    @Override
                    public void run() {
                        boolean applied = SyncClient.heartbeat(MainActivity.this);
                        if (applied) notifyRemoteDataChanged();
                    }
                });
            }
            heartbeatHandler.postDelayed(this, 3000);
        }
    };

    private void notifyRemoteDataChanged() {
        runOnUiThread(new Runnable() {
            @Override
            public void run() {
                if (webView != null) {
                    webView.evaluateJavascript("window.__onRemoteSync && window.__onRemoteSync();", null);
                }
            }
        });
    }

    private void sendPresence(final boolean online) {
        if (!SyncClient.isPaired(this) || presenceExecutor.isShutdown()) return;
        presenceExecutor.execute(new Runnable() {
            @Override
            public void run() {
                SyncClient.sendPresence(MainActivity.this, online);
            }
        });
    }

    @Override
    protected void onResume() {
        super.onResume();
        heartbeatHandler.removeCallbacks(heartbeatRunnable);
        // 打开 APP / 回到前台：立即主动告诉 PC 端「上线了」
        sendPresence(true);
        heartbeatHandler.postDelayed(heartbeatRunnable, 3000);
    }

    @Override
    protected void onPause() {
        heartbeatHandler.removeCallbacks(heartbeatRunnable);
        // 退出 APP / 切到后台 / 锁屏：立即主动告诉 PC 端「下线了」
        sendPresence(false);
        super.onPause();
    }

    @SuppressLint("SetJavaScriptEnabled")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        getWindow().setStatusBarColor(Color.rgb(246, 245, 240));
        getWindow().setNavigationBarColor(Color.rgb(255, 255, 255));
        getWindow().getDecorView().setSystemUiVisibility(android.view.View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR);

        webView = new WebView(this) {
            @Override
            public ActionMode startActionMode(ActionMode.Callback callback) {
                return null;
            }

            @Override
            public ActionMode startActionMode(ActionMode.Callback callback, int type) {
                return null;
            }
        };
        webView.setLayoutParams(new ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        webView.setBackgroundColor(Color.rgb(246, 245, 240));
        WebSettings s = webView.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(true);
        s.setCacheMode(WebSettings.LOAD_NO_CACHE);
        s.setSupportZoom(false);
        s.setBuiltInZoomControls(false);
        s.setTextZoom(100);
        webView.clearCache(true);
        webView.setWebViewClient(new WebViewClient());
        webView.addJavascriptInterface(new Bridge(), "Android");
        setContentView(webView);
        webView.loadUrl("file:///android_asset/www/index.html?v=" + System.currentTimeMillis());
    }

    private void sendResult(final String callbackId, final JSONObject result) {
        final String js = "window.__bridgeResult && window.__bridgeResult(" + JSONObject.quote(callbackId == null ? "" : callbackId) + "," + result.toString() + ");";
        runOnUiThread(new Runnable() {
            @Override
            public void run() {
                if (webView != null) webView.evaluateJavascript(js, null);
            }
        });
    }

    @Override
    public void onBackPressed() {
        if (webView == null) {
            super.onBackPressed();
            return;
        }
        webView.evaluateJavascript("(window.__handleBack && window.__handleBack()) ? true : false", new ValueCallback<String>() {
            @Override
            public void onReceiveValue(String value) {
                if (!"true".equals(value)) {
                    moveTaskToBack(true);
                }
            }
        });
    }

    @Override
    protected void onDestroy() {
        heartbeatHandler.removeCallbacks(heartbeatRunnable);
        // 手动退出（清理任务/返回退出）时再补发一次下线通知，并短暂等待发送完成
        sendPresence(false);
        presenceExecutor.shutdown();
        try {
            presenceExecutor.awaitTermination(700, java.util.concurrent.TimeUnit.MILLISECONDS);
        } catch (InterruptedException ignored) {
            Thread.currentThread().interrupt();
        }
        executor.shutdownNow();
        previewExecutor.shutdownNow();
        if (webView != null) {
            webView.removeJavascriptInterface("Android");
            webView.destroy();
            webView = null;
        }
        super.onDestroy();
    }

    private JSONObject attachmentResponse(boolean ok, JSONArray items, JSONArray errors, String error, boolean cancelled) {
        JSONObject r = new JSONObject();
        try {
            r.put("ok", ok);
            r.put("items", items == null ? new JSONArray() : items);
            r.put("errors", errors == null ? new JSONArray() : errors);
            if (error != null && !error.isEmpty()) r.put("error", error);
            if (cancelled) r.put("cancelled", true);
        } catch (Exception ignored) {
        }
        return r;
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode == REQ_TAKE_PHOTO) {
            final String callbackId = pendingAttachmentCallbackId;
            final Uri uri = pendingCameraUri;
            final File photoFile = pendingCameraFile;
            pendingAttachmentCallbackId = null;
            pendingCameraUri = null;
            pendingCameraFile = null;
            if (resultCode != RESULT_OK) {
                if (photoFile != null && photoFile.exists()) photoFile.delete();
                sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(), "已取消拍照", true));
                return;
            }
            if (uri == null) {
                if (photoFile != null && photoFile.exists()) photoFile.delete();
                sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(), "未获取到照片", false));
                return;
            }
            final String fallbackName = photoFile != null ? photoFile.getName() : ("photo_" + System.currentTimeMillis() + ".jpg");
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject r;
                    try {
                        JSONObject meta = LocalApi.stageAttachment(MainActivity.this, uri, fallbackName, "image/jpeg");
                        JSONArray items = new JSONArray();
                        items.put(meta);
                        r = attachmentResponse(true, items, new JSONArray(), null, false);
                    } catch (Exception e) {
                        String msg = e.getMessage();
                        r = attachmentResponse(false, new JSONArray(), new JSONArray(),
                                msg == null || msg.isEmpty() ? "拍照附件保存失败" : msg, false);
                    } finally {
                        if (photoFile != null && photoFile.exists()) photoFile.delete();
                    }
                    sendResult(callbackId, r);
                }
            });
            return;
        }
        if (requestCode == REQ_PICK_ATTACHMENTS) {
            final String callbackId = pendingAttachmentCallbackId;
            pendingAttachmentCallbackId = null;
            if (resultCode != RESULT_OK) {
                sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(), "已取消选择", true));
                return;
            }
            final List<Uri> uris = new ArrayList<>();
            if (data != null) {
                ClipData clip = data.getClipData();
                if (clip != null) {
                    for (int i = 0; i < clip.getItemCount(); i++) {
                        Uri u = clip.getItemAt(i).getUri();
                        if (u != null) uris.add(u);
                    }
                } else if (data.getData() != null) {
                    uris.add(data.getData());
                }
            }
            if (uris.isEmpty()) {
                sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(), "未选择文件", true));
                return;
            }
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONArray items = new JSONArray();
                    JSONArray errors = new JSONArray();
                    for (Uri uri : uris) {
                        try {
                            items.put(LocalApi.stageAttachment(MainActivity.this, uri, null, null));
                        } catch (Exception e) {
                            String msg = e.getMessage();
                            errors.put(msg == null || msg.isEmpty() ? "读取附件失败" : msg);
                        }
                    }
                    JSONObject r = new JSONObject();
                    try {
                        r.put("ok", items.length() > 0);
                        r.put("items", items);
                        r.put("errors", errors);
                        if (items.length() == 0 && errors.length() > 0) r.put("error", errors.optString(0));
                        else if (items.length() > 0 && errors.length() > 0) r.put("message", "部分附件读取失败");
                    } catch (Exception ignored) {
                    }
                    sendResult(callbackId, r);
                }
            });
            return;
        }
        if (requestCode == REQ_PICK_BILL) {
            final String callbackId = pendingBillCallbackId;
            pendingBillCallbackId = null;
            if (resultCode != RESULT_OK || data == null || data.getData() == null) {
                JSONObject r = new JSONObject();
                try { r.put("ok", false); r.put("cancelled", true); r.put("error", "已取消选择"); } catch (Exception ignored) {}
                sendResult(callbackId, r);
                return;
            }
            final Uri uri = data.getData();
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject r = new JSONObject();
                    try {
                        String name = queryDisplayName(uri);
                        byte[] bytes = readUriBytes(uri, 20 * 1024 * 1024);
                        JSONObject result;
                        if (isXlsxBillFile(name, bytes)) {
                            result = WechatBillImporter.importWechat(MainActivity.this, name, bytes);
                        } else {
                            result = AlipayBillImporter.importAlipay(MainActivity.this, name, bytes);
                        }
                        r.put("ok", true);
                        r.put("result", result);
                    } catch (Exception e) {
                        String msg = e.getMessage();
                        try {
                            r.put("ok", false);
                            r.put("error", msg == null || msg.isEmpty() ? "账单导入失败" : msg);
                        } catch (Exception ignored) {}
                    }
                    sendResult(callbackId, r);
                }
            });
        }
    }

    private boolean isXlsxBillFile(String name, byte[] bytes) {
        if (name != null && name.toLowerCase(Locale.ROOT).endsWith(".xlsx")) return true;
        return bytes != null && bytes.length >= 4 && bytes[0] == 'P' && bytes[1] == 'K' && bytes[2] == 3 && bytes[3] == 4;
    }

    private String queryDisplayName(Uri uri) {
        String name = "";
        try (Cursor c = getContentResolver().query(uri, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (c != null && c.moveToFirst()) name = c.getString(0);
        } catch (Exception ignored) {
        }
        if (name == null || name.trim().isEmpty()) {
            String path = uri.getLastPathSegment();
            name = path == null || path.trim().isEmpty() ? "alipay.csv" : path;
        }
        return name;
    }

    private byte[] readUriBytes(Uri uri, int maxBytes) throws Exception {
        try (InputStream in = getContentResolver().openInputStream(uri);
             ByteArrayOutputStream out = new ByteArrayOutputStream()) {
            if (in == null) throw new Exception("无法打开账单文件");
            byte[] buf = new byte[8192];
            int n;
            int total = 0;
            while ((n = in.read(buf)) != -1) {
                total += n;
                if (total > maxBytes) throw new Exception("账单文件不能超过 20MB");
                out.write(buf, 0, n);
            }
            return out.toByteArray();
        }
    }

    class Bridge {
        @JavascriptInterface
        public String call(String method, String path, String body) {
            return LocalApi.handle(MainActivity.this, method, path, body);
        }

        @JavascriptInterface
        public void pickAttachments(final String callbackId) {
            runOnUiThread(new Runnable() {
                @Override
                public void run() {
                    if (pendingAttachmentCallbackId != null) {
                        sendResult(pendingAttachmentCallbackId, attachmentResponse(false, new JSONArray(), new JSONArray(), "已取消上一次选择", false));
                    }
                    Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT);
                    intent.addCategory(Intent.CATEGORY_OPENABLE);
                    intent.setType("*/*");
                    intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                    intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                    pendingAttachmentCallbackId = callbackId;
                    try {
                        startActivityForResult(intent, REQ_PICK_ATTACHMENTS);
                    } catch (ActivityNotFoundException e) {
                        Intent fallback = new Intent(Intent.ACTION_GET_CONTENT);
                        fallback.addCategory(Intent.CATEGORY_OPENABLE);
                        fallback.setType("*/*");
                        fallback.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
                        fallback.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                        try {
                            startActivityForResult(fallback, REQ_PICK_ATTACHMENTS);
                        } catch (Exception ex) {
                            pendingAttachmentCallbackId = null;
                            sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(), "无法打开文件选择器", false));
                        }
                    } catch (Exception e) {
                        pendingAttachmentCallbackId = null;
                        String msg = e.getMessage();
                        sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(),
                                "无法打开文件选择器" + (msg == null || msg.isEmpty() ? "" : "：" + msg), false));
                    }
                }
            });
        }

        @JavascriptInterface
        public void pickBillFile(final String callbackId) {
            runOnUiThread(new Runnable() {
                @Override
                public void run() {
                    if (pendingBillCallbackId != null) {
                        JSONObject old = new JSONObject();
                        try { old.put("ok", false); old.put("cancelled", true); old.put("error", "已取消上一次选择"); } catch (Exception ignored) {}
                        sendResult(pendingBillCallbackId, old);
                    }
                    Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT);
                    intent.addCategory(Intent.CATEGORY_OPENABLE);
                    intent.setType("*/*");
                    intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                    pendingBillCallbackId = callbackId;
                    try {
                        startActivityForResult(intent, REQ_PICK_BILL);
                    } catch (ActivityNotFoundException e) {
                        Intent fallback = new Intent(Intent.ACTION_GET_CONTENT);
                        fallback.addCategory(Intent.CATEGORY_OPENABLE);
                        fallback.setType("*/*");
                        fallback.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                        try {
                            startActivityForResult(fallback, REQ_PICK_BILL);
                        } catch (Exception ex) {
                            pendingBillCallbackId = null;
                            JSONObject r = new JSONObject();
                            try { r.put("ok", false); r.put("error", "无法打开文件选择器"); } catch (Exception ignored) {}
                            sendResult(callbackId, r);
                        }
                    } catch (Exception e) {
                        pendingBillCallbackId = null;
                        JSONObject r = new JSONObject();
                        try { r.put("ok", false); r.put("error", "无法打开文件选择器"); } catch (Exception ignored) {}
                        sendResult(callbackId, r);
                    }
                }
            });
        }

        @JavascriptInterface
        public void takePhoto(final String callbackId) {
            runOnUiThread(new Runnable() {
                @Override
                public void run() {
                    try {
                        File dir = new File(getCacheDir(), "camera");
                        if (!dir.exists() && !dir.mkdirs()) throw new Exception("无法创建缓存目录");
                        File out = new File(dir, "photo_" + System.currentTimeMillis() + ".jpg");
                        if (out.exists()) out.delete();
                        Uri uri = AttachmentFileProvider.uriForFile(MainActivity.this, out);
                        Intent intent = new Intent(MediaStore.ACTION_IMAGE_CAPTURE);
                        intent.putExtra(MediaStore.EXTRA_OUTPUT, uri);
                        intent.addFlags(Intent.FLAG_GRANT_WRITE_URI_PERMISSION | Intent.FLAG_GRANT_READ_URI_PERMISSION);
                        intent.setClipData(ClipData.newRawUri("photo", uri));
                        pendingAttachmentCallbackId = callbackId;
                        pendingCameraUri = uri;
                        pendingCameraFile = out;
                        startActivityForResult(intent, REQ_TAKE_PHOTO);
                    } catch (Exception e) {
                        pendingAttachmentCallbackId = null;
                        pendingCameraUri = null;
                        pendingCameraFile = null;
                        String msg = e.getMessage();
                        sendResult(callbackId, attachmentResponse(false, new JSONArray(), new JSONArray(),
                                "无法启动相机" + (msg == null || msg.isEmpty() ? "" : "：" + msg), false));
                    }
                }
            });
        }

        private File resolveAttachmentFile(String source, String key) throws Exception {
            if (key == null || key.isEmpty()) throw new Exception("附件不存在");
            if ("staging".equals(source)) {
                if (!key.matches("[a-zA-Z0-9-]{8,64}")) throw new Exception("附件已失效，请重新选择");
                return new File(new File(getFilesDir(), "attachment_staging"), key + ".bin");
            }
            if (source != null && !source.isEmpty() && !"stored".equals(source)) throw new Exception("附件不存在");
            if (key.contains("/") || key.contains("\\") || key.contains("..")) throw new Exception("附件名称不合法");
            return new File(new File(getFilesDir(), "attachments"), key);
        }

        private boolean isImageAttachment(String mime, String displayName) {
            String m = mime == null ? "" : mime.trim().toLowerCase(Locale.US);
            String n = displayName == null ? "" : displayName.trim().toLowerCase(Locale.US);
            if (m.startsWith("image/")) return true;
            return n.endsWith(".jpg") || n.endsWith(".jpeg") || n.endsWith(".png") || n.endsWith(".gif")
                    || n.endsWith(".webp") || n.endsWith(".bmp") || n.endsWith(".heic") || n.endsWith(".heif");
        }

        private JSONObject renderImagePreview(File file) throws Exception {
            BitmapFactory.Options bounds = new BitmapFactory.Options();
            bounds.inJustDecodeBounds = true;
            BitmapFactory.decodeFile(file.getAbsolutePath(), bounds);
            if (bounds.outWidth <= 0 || bounds.outHeight <= 0) throw new Exception("无法解析该图片");
            int maxSide = Math.max(bounds.outWidth, bounds.outHeight);
            int sample = 1;
            while (maxSide / sample > 2000) sample *= 2;
            BitmapFactory.Options opts = new BitmapFactory.Options();
            opts.inSampleSize = sample;
            Bitmap bitmap = BitmapFactory.decodeFile(file.getAbsolutePath(), opts);
            if (bitmap == null) throw new Exception("无法解析该图片");
            try {
                int orientation = ExifInterface.ORIENTATION_NORMAL;
                try {
                    ExifInterface exif = new ExifInterface(file.getAbsolutePath());
                    orientation = exif.getAttributeInt(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL);
                } catch (Exception ignored) {
                }
                Matrix matrix = new Matrix();
                if (orientation == ExifInterface.ORIENTATION_ROTATE_90) matrix.postRotate(90);
                else if (orientation == ExifInterface.ORIENTATION_ROTATE_180) matrix.postRotate(180);
                else if (orientation == ExifInterface.ORIENTATION_ROTATE_270) matrix.postRotate(270);
                else if (orientation == ExifInterface.ORIENTATION_FLIP_HORIZONTAL) matrix.postScale(-1, 1);
                else if (orientation == ExifInterface.ORIENTATION_FLIP_VERTICAL) matrix.postScale(1, -1);
                else if (orientation == ExifInterface.ORIENTATION_TRANSPOSE) { matrix.postRotate(90); matrix.postScale(-1, 1); }
                else if (orientation == ExifInterface.ORIENTATION_TRANSVERSE) { matrix.postRotate(270); matrix.postScale(-1, 1); }
                if (!matrix.isIdentity()) {
                    Bitmap rotated = Bitmap.createBitmap(bitmap, 0, 0, bitmap.getWidth(), bitmap.getHeight(), matrix, true);
                    if (rotated != bitmap) bitmap.recycle();
                    bitmap = rotated;
                }
                Bitmap encoded = bitmap;
                boolean tempEncoded = false;
                if (bitmap.hasAlpha()) {
                    encoded = Bitmap.createBitmap(bitmap.getWidth(), bitmap.getHeight(), Bitmap.Config.ARGB_8888);
                    Canvas canvas = new Canvas(encoded);
                    canvas.drawColor(Color.WHITE);
                    canvas.drawBitmap(bitmap, 0, 0, null);
                    tempEncoded = true;
                }
                try {
                    ByteArrayOutputStream out = new ByteArrayOutputStream();
                    boolean ok = encoded.compress(Bitmap.CompressFormat.JPEG, 85, out);
                    if (!ok || out.size() == 0) throw new Exception("图片编码失败");
                    String dataUrl = "data:image/jpeg;base64," + Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP);
                    JSONObject r = new JSONObject();
                    r.put("data_url", dataUrl);
                    r.put("width", encoded.getWidth());
                    r.put("height", encoded.getHeight());
                    return r;
                } finally {
                    if (tempEncoded) encoded.recycle();
                }
            } finally {
                if (!bitmap.isRecycled()) bitmap.recycle();
            }
        }

        private int getPdfPageCount(File file) throws Exception {
            try (ParcelFileDescriptor pfd = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)) {
                PdfRenderer renderer;
                try {
                    renderer = new PdfRenderer(pfd);
                } catch (SecurityException e) {
                    throw new Exception("PDF 已加密，无法预览");
                }
                try {
                    int count = renderer.getPageCount();
                    if (count <= 0) throw new Exception("PDF 文件为空或已损坏");
                    return count;
                } finally {
                    renderer.close();
                }
            }
        }

        private JSONObject renderPdfPageData(File file, int pageIndex) throws Exception {
            try (ParcelFileDescriptor pfd = ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)) {
                PdfRenderer renderer;
                try {
                    renderer = new PdfRenderer(pfd);
                } catch (SecurityException e) {
                    throw new Exception("PDF 已加密，无法预览");
                }
                try {
                    int count = renderer.getPageCount();
                    if (pageIndex < 0 || pageIndex >= count) throw new Exception("页码超出范围");
                    PdfRenderer.Page page = renderer.openPage(pageIndex);
                    try {
                        int pw = page.getWidth();
                        int ph = page.getHeight();
                        if (pw <= 0 || ph <= 0) throw new Exception("PDF 页面为空");
                        float scale = Math.min(2.0f, Math.min(1400f / pw, 4000f / ph));
                        int width = Math.max(1, Math.round(pw * scale));
                        int height = Math.max(1, Math.round(ph * scale));
                        Bitmap bitmap = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888);
                        try {
                            bitmap.eraseColor(Color.WHITE);
                            page.render(bitmap, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY);
                            ByteArrayOutputStream out = new ByteArrayOutputStream();
                            boolean ok = bitmap.compress(Bitmap.CompressFormat.JPEG, 85, out);
                            if (!ok || out.size() == 0) throw new Exception("PDF 页面渲染失败");
                            JSONObject r = new JSONObject();
                            r.put("data_url", "data:image/jpeg;base64," + Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP));
                            r.put("width", width);
                            r.put("height", height);
                            return r;
                        } finally {
                            bitmap.recycle();
                        }
                    } finally {
                        page.close();
                    }
                } finally {
                    renderer.close();
                }
            }
        }

        @JavascriptInterface
        public void previewAttachment(final String source, final String key, final String mime, final String displayName, final String callbackId) {
            previewExecutor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject res = new JSONObject();
                    try {
                        File file = resolveAttachmentFile(source, key);
                        if (!file.isFile()) throw new Exception("附件文件不存在");
                        String m = mime == null ? "" : mime.trim().toLowerCase(Locale.US);
                        String n = displayName == null ? "" : displayName.trim().toLowerCase(Locale.US);
                        boolean isPdf = m.equals("application/pdf") || m.startsWith("application/pdf;") || n.endsWith(".pdf");
                        if (isPdf) {
                            res.put("ok", true);
                            res.put("kind", "pdf");
                            res.put("page_count", getPdfPageCount(file));
                        } else if (isImageAttachment(m, n)) {
                            JSONObject img = renderImagePreview(file);
                            res.put("ok", true);
                            res.put("kind", "image");
                            res.put("data_url", img.getString("data_url"));
                            res.put("width", img.getInt("width"));
                            res.put("height", img.getInt("height"));
                        } else {
                            throw new Exception("暂不支持预览此类型附件");
                        }
                    } catch (Throwable e) {
                        String msg = e.getMessage();
                        if (msg == null || msg.trim().isEmpty()) msg = "无法预览附件";
                        try {
                            res = new JSONObject();
                            res.put("ok", false);
                            res.put("error", msg);
                        } catch (Exception ignored) {
                        }
                    }
                    sendResult(callbackId, res);
                }
            });
        }

        @JavascriptInterface
        public void renderPdfPage(final String source, final String key, final int pageIndex, final String callbackId) {
            previewExecutor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject res = new JSONObject();
                    try {
                        File file = resolveAttachmentFile(source, key);
                        if (!file.isFile()) throw new Exception("附件文件不存在");
                        JSONObject page = renderPdfPageData(file, pageIndex);
                        res.put("ok", true);
                        res.put("data_url", page.getString("data_url"));
                        res.put("width", page.getInt("width"));
                        res.put("height", page.getInt("height"));
                    } catch (Throwable e) {
                        String msg = e.getMessage();
                        if (msg == null || msg.trim().isEmpty()) msg = "PDF 渲染失败";
                        try {
                            res = new JSONObject();
                            res.put("ok", false);
                            res.put("error", msg);
                        } catch (Exception ignored) {
                        }
                    }
                    sendResult(callbackId, res);
                }
            });
        }

        @JavascriptInterface
        public void openAttachment(final String storedName, final String mime, final String displayName) {
            if (storedName == null || storedName.isEmpty() || storedName.contains("/") || storedName.contains("\\") || storedName.contains("..")) {
                runOnUiThread(new Runnable() {
                    @Override
                    public void run() {
                        Toast.makeText(MainActivity.this, "附件名称不合法", Toast.LENGTH_SHORT).show();
                    }
                });
                return;
            }
            final File file = new File(new File(getFilesDir(), "attachments"), storedName);
            runOnUiThread(new Runnable() {
                @Override
                public void run() {
                    if (!file.isFile()) {
                        Toast.makeText(MainActivity.this, "附件文件不存在", Toast.LENGTH_SHORT).show();
                        return;
                    }
                    try {
                        Uri uri = AttachmentFileProvider.uriForFile(MainActivity.this, file);
                        String type = mime == null || mime.trim().isEmpty() ? LocalApi.mimeForName(file.getName()) : mime;
                        Intent intent = new Intent(Intent.ACTION_VIEW);
                        intent.setDataAndType(uri, type);
                        intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
                        try {
                            startActivity(intent);
                        } catch (ActivityNotFoundException e) {
                            startActivity(Intent.createChooser(intent, "打开附件"));
                        }
                    } catch (Exception e) {
                        String msg = e.getMessage();
                        Toast.makeText(MainActivity.this, "无法打开附件" + (msg == null || msg.isEmpty() ? "" : "：" + msg), Toast.LENGTH_SHORT).show();
                    }
                }
            });
        }

        @JavascriptInterface
        public String getSyncInfo() {
            return SyncClient.info(MainActivity.this).toString();
        }

        @JavascriptInterface
        public String getSyncConflicts() {
            return LocalApi.syncConflicts(MainActivity.this).toString();
        }

        @JavascriptInterface
        public void resolveSyncConflict(final String entityType, final String entityUuid, final String choice, final String callbackId) {
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject r = SyncClient.resolveConflict(MainActivity.this, entityType, entityUuid, choice);
                    sendResult(callbackId, r);
                }
            });
        }

        @JavascriptInterface
        public void connectPc(final String host, final String port, final String code, final String deviceName, final String callbackId) {
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject r = SyncClient.connect(MainActivity.this, host, port, code, deviceName);
                    sendResult(callbackId, r);
                }
            });
        }

        @JavascriptInterface
        public void syncNow(final String callbackId) {
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject r = SyncClient.pushPending(MainActivity.this);
                    sendResult(callbackId, r);
                }
            });
        }

        @JavascriptInterface
        public void initFromPc(final String callbackId) {
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    JSONObject r = SyncClient.initFromPc(MainActivity.this);
                    sendResult(callbackId, r);
                }
            });
        }

        @JavascriptInterface
        public void disconnectPc(final String callbackId) {
            executor.execute(new Runnable() {
                @Override
                public void run() {
                    SyncClient.clearPairing(MainActivity.this);
                    JSONObject r = new JSONObject();
                    try {
                        r.put("ok", true);
                        r.put("message", "已断开与 PC 端的连接");
                    } catch (Exception ignored) {
                    }
                    sendResult(callbackId, r);
                }
            });
        }
    }
}