package com.xiaoxiao.accountbook;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;

import java.io.File;
import java.io.FileNotFoundException;
import java.util.ArrayList;
import java.util.List;

/**
 * 轻量文件 ContentProvider（不依赖 AndroidX）：
 * 用于把应用私有目录下的附件/拍照临时文件以 content:// URI 临时授权给相机或外部查看器。
 */
public class AttachmentFileProvider extends ContentProvider {

    public static String authority(Context ctx) {
        return ctx.getPackageName() + ".files";
    }

    public static Uri uriForFile(Context ctx, File file) {
        try {
            String filesRoot = ctx.getFilesDir().getCanonicalPath() + File.separator;
            String cacheRoot = ctx.getCacheDir().getCanonicalPath() + File.separator;
            String filePath = file.getCanonicalPath();
            String relative;
            if (filePath.startsWith(filesRoot)) {
                relative = "files/" + filePath.substring(filesRoot.length());
            } else if (filePath.startsWith(cacheRoot)) {
                relative = "cache/" + filePath.substring(cacheRoot.length());
            } else {
                throw new IllegalArgumentException("文件不在可共享目录内");
            }
            relative = relative.replace(File.separatorChar, '/');
            Uri.Builder builder = new Uri.Builder().scheme("content").authority(authority(ctx));
            for (String segment : relative.split("/")) {
                if (!segment.isEmpty()) builder.appendPath(segment);
            }
            return builder.build();
        } catch (Exception e) {
            throw new IllegalArgumentException("无法生成文件 URI：" + e.getMessage());
        }
    }

    private File resolve(Uri uri) {
        if (uri == null) return null;
        List<String> segments = uri.getPathSegments();
        if (segments == null || segments.size() < 2) return null;
        String root = segments.get(0);
        File base;
        if ("files".equals(root)) base = getContext().getFilesDir();
        else if ("cache".equals(root)) base = getContext().getCacheDir();
        else return null;
        File target = base;
        for (int i = 1; i < segments.size(); i++) {
            String seg = segments.get(i);
            if (seg.isEmpty() || ".".equals(seg) || "..".equals(seg) || seg.indexOf('/') >= 0 || seg.indexOf('\\') >= 0) {
                return null;
            }
            target = new File(target, seg);
        }
        try {
            String basePath = base.getCanonicalPath() + File.separator;
            String targetPath = target.getCanonicalPath();
            if (!targetPath.startsWith(basePath)) return null;
            return target;
        } catch (Exception e) {
            return null;
        }
    }

    @Override
    public boolean onCreate() {
        return true;
    }

    @Override
    public Cursor query(Uri uri, String[] projection, String selection, String[] selectionArgs, String sortOrder) {
        File file = resolve(uri);
        if (file == null || !file.isFile()) return null;
        List<String> cols = new ArrayList<>();
        if (projection == null) {
            cols.add(OpenableColumns.DISPLAY_NAME);
            cols.add(OpenableColumns.SIZE);
        } else {
            for (String col : projection) {
                if (OpenableColumns.DISPLAY_NAME.equals(col) || OpenableColumns.SIZE.equals(col)) {
                    if (!cols.contains(col)) cols.add(col);
                }
            }
        }
        if (cols.isEmpty()) return null;
        MatrixCursor cursor = new MatrixCursor(cols.toArray(new String[0]));
        Object[] row = new Object[cols.size()];
        for (int i = 0; i < cols.size(); i++) {
            if (OpenableColumns.DISPLAY_NAME.equals(cols.get(i))) row[i] = file.getName();
            else row[i] = file.length();
        }
        cursor.addRow(row);
        return cursor;
    }

    @Override
    public String getType(Uri uri) {
        File file = resolve(uri);
        if (file == null) return null;
        return LocalApi.mimeForName(file.getName());
    }

    @Override
    public Uri insert(Uri uri, ContentValues values) {
        return null;
    }

    @Override
    public int delete(Uri uri, String selection, String[] selectionArgs) {
        return 0;
    }

    @Override
    public int update(Uri uri, ContentValues values, String selection, String[] selectionArgs) {
        return 0;
    }

    @Override
    public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        File file = resolve(uri);
        if (file == null) throw new FileNotFoundException("文件不存在");
        int pfdMode = ParcelFileDescriptor.parseMode(mode);
        boolean wantsWrite = (pfdMode & (ParcelFileDescriptor.MODE_WRITE_ONLY | ParcelFileDescriptor.MODE_READ_WRITE)) != 0;
        if (!wantsWrite && !file.isFile()) throw new FileNotFoundException("文件不存在");
        if (wantsWrite && file.getParentFile() != null && !file.getParentFile().exists()) {
            // 仅允许在已存在的应用缓存/附件子目录内创建文件
            if (!file.getParentFile().mkdirs()) throw new FileNotFoundException("目录不存在");
        }
        return ParcelFileDescriptor.open(file, pfdMode);
    }
}