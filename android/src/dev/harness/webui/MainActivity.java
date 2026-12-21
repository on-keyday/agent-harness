package dev.harness.webui;

import android.Manifest;
import android.app.Activity;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.os.Build;
import android.os.Bundle;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;

/**
 * One full-screen WebView showing the harness WebUI. The two things that
 * matter here:
 *
 *  - onPause does NOT call webView.onPause()/pauseTimers(), so the page's JS
 *    (and the wasm's WebSocket) keeps running while another app is in front,
 *    for as long as the process itself is not frozen.
 *  - Back on the WebUI's first page moves the task to the background instead
 *    of finishing the activity: finishing would destroy the WebView and with
 *    it the connection.
 *
 * Whether the process is frozen is what KeepAliveService changes.
 */
public class MainActivity extends Activity {
    private WebView web;
    private String loadedUrl = "";
    private boolean askedNotify;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        WebView.setWebContentsDebuggingEnabled(true); // chrome://inspect over adb

        // "Always visible" switch: report the WebView as visible to Chromium, so a
        // backgrounded page is not "hidden" and its timers are not throttled.
        final boolean forceVisible = Prefs.get(this).getBoolean(Prefs.FORCE_VISIBLE, false);
        web = new WebView(this) {
            @Override
            protected void onWindowVisibilityChanged(int visibility) {
                super.onWindowVisibilityChanged(forceVisible ? android.view.View.VISIBLE : visibility);
            }
        };
        EventLog.add(this, "create forceVisible=" + forceVisible);
        android.widget.FrameLayout root = new android.widget.FrameLayout(this);
        root.setBackgroundColor(0xff1e1e1e); // the WebUI's own background
        root.addView(web);
        SystemInsets.pad(root);
        setContentView(root);

        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        // The keep-awake fallback video plays without a tap.
        s.setMediaPlaybackRequiresUserGesture(false);

        web.addJavascriptInterface(new LogBridge(), "HarnessAppLog");
        // The WebUI's ⋯ menu shows 「アプリの設定」 when this object exists
        // (webui/static/next/kernel/app_host.js).
        web.addJavascriptInterface(new AppBridge(), "HarnessApp");
        web.setWebChromeClient(new WebChromeClient());
        web.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageStarted(WebView view, String url, Bitmap favicon) {
                // Before the wasm boots (it dials late, after ~5 MB), so the
                // wrapper is in place when the connection is made.
                view.evaluateJavascript(WS_PROBE, null);
                EventLog.add(MainActivity.this, "page start");
            }
        });

    }

    @Override
    protected void onResume() {
        super.onResume();
        SharedPreferences p = Prefs.get(this);
        String url = p.getString(Prefs.URL, "");
        EventLog.add(this, "activity resume urlLen=" + url.length());
        if (url.isEmpty()) {
            startActivity(new Intent(this, SettingsActivity.class));
            return;
        }
        // Asked here, not in onCreate: with no URL yet the settings screen
        // opens at once and covers the permission dialog.
        if (!askedNotify && Build.VERSION.SDK_INT >= 33
                && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            askedNotify = true;
            requestPermissions(new String[] {Manifest.permission.POST_NOTIFICATIONS}, 1);
        }
        boolean keepAlive = p.getBoolean(Prefs.KEEP_ALIVE, true);
        applyKeepAlive(keepAlive);
        if (!url.equals(loadedUrl)) {
            loadedUrl = url;
            web.loadUrl(url);
        }
    }

    @Override
    protected void onPause() {
        // Deliberately no web.onPause() / web.pauseTimers(): see the class comment.
        EventLog.add(this, "activity pause");
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        EventLog.add(this, "activity destroy");
        web.destroy();
        super.onDestroy();
    }

    @Override
    public void onBackPressed() {
        if (web.canGoBack()) {
            web.goBack();
        } else {
            moveTaskToBack(true);
        }
    }

    private void applyKeepAlive(boolean on) {
        Intent svc = new Intent(this, KeepAliveService.class);
        if (on) {
            startForegroundService(svc);
        } else {
            stopService(svc);
        }
        // Without this the renderer process drops to background priority with
        // the activity, whatever the service does for the app process.
        web.setRendererPriorityPolicy(
                on ? WebView.RENDERER_PRIORITY_IMPORTANT : WebView.RENDERER_PRIORITY_WAIVED,
                !on);
    }

    /** Receives the WebSocket open/close events WS_PROBE reports. */
    private class LogBridge {
        @JavascriptInterface
        public void event(String msg) {
            EventLog.add(MainActivity.this, msg);
        }
    }

    /**
     * What the page may ask of the app. Only opening the settings screen: the
     * page gets no access to the stored URL or the switches.
     */
    private class AppBridge {
        @JavascriptInterface
        public void openSettings() {
            // JavascriptInterface calls arrive on a WebView thread, not the UI thread.
            runOnUiThread(() -> startActivity(new Intent(MainActivity.this, SettingsActivity.class)));
        }
    }

    /**
     * Wraps window.WebSocket so every open and close the page makes lands in
     * the event log, with the close code. Measurement only; the page sees an
     * ordinary WebSocket.
     */
    private static final String WS_PROBE =
            "(function(){"
            + "if(window.__harnessWsProbe)return;window.__harnessWsProbe=1;"
            + "var W=window.WebSocket,n=0;"
            + "function P(u,p){var ws=p===undefined?new W(u):new W(u,p),id=++n,t0=Date.now();"
            + "ws.addEventListener('open',function(){HarnessAppLog.event('ws#'+id+' open '+u)});"
            + "ws.addEventListener('close',function(e){HarnessAppLog.event('ws#'+id+' close code='+e.code"
            + "+' after '+Math.round((Date.now()-t0)/1000)+'s hidden='+document.hidden)});"
            + "return ws}"
            + "P.prototype=W.prototype;P.CONNECTING=0;P.OPEN=1;P.CLOSING=2;P.CLOSED=3;"
            + "window.WebSocket=P;"
            // A 10 s tick with the real gap since the last one: a gap far
            // above 10 s while hidden is the page's timers being throttled.
            + "var last=Date.now();setInterval(function(){var now=Date.now(),g=Math.round((now-last)/1000);last=now;"
            + "if(g>=12||document.hidden)HarnessAppLog.event('tick gap='+g+'s hidden='+document.hidden)},10000);"
            + "document.addEventListener('visibilitychange',function(){HarnessAppLog.event('visibility '+document.visibilityState)});"
            + "})()";
}
