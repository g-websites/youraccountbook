package com.xiaoxiao.accountbook;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.graphics.Color;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.ViewGroup;
import android.webkit.JavascriptInterface;
import android.webkit.ValueCallback;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;

import org.json.JSONObject;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public class MainActivity extends Activity {

    private WebView webView;
    private final ExecutorService executor = Executors.newSingleThreadExecutor();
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
                        SyncClient.heartbeat(MainActivity.this);
                    }
                });
            }
            heartbeatHandler.postDelayed(this, 3000);
        }
    };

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

        webView = new WebView(this);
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
        if (webView != null) {
            webView.removeJavascriptInterface("Android");
            webView.destroy();
            webView = null;
        }
        super.onDestroy();
    }

    class Bridge {
        @JavascriptInterface
        public String call(String method, String path, String body) {
            return LocalApi.handle(MainActivity.this, method, path, body);
        }

        @JavascriptInterface
        public String getSyncInfo() {
            return SyncClient.info(MainActivity.this).toString();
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