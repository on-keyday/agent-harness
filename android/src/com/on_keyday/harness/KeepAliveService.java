package com.on_keyday.harness;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.IBinder;

/**
 * Does no work. Its only effect is that, while it runs, the app is a
 * foreground-service process: Android does not freeze or cache-kill it when
 * the activity goes to the background, so the WebView keeps its connection.
 * The cost is the ongoing notification and the battery the open connection
 * spends.
 */
public class KeepAliveService extends Service {
    // The channel is IMPORTANCE_MIN, but for a foreground service's
    // notification the system shows it at LOW anyway (measured 2026-12-22:
    // `dumpsys notification` reads importance=2 on channel keepalive_min), so
    // the status-bar icon stays. The way to hide it is the user turning this
    // channel off in the app's notification settings. A channel's importance
    // cannot be changed by the app once created, which is why this one has its
    // own id and the LOW "keepalive" it replaced is deleted.
    private static final String CHANNEL = "keepalive_min";
    private static final String OLD_CHANNEL = "keepalive";

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        NotificationManager nm = getSystemService(NotificationManager.class);
        nm.deleteNotificationChannel(OLD_CHANNEL);
        nm.createNotificationChannel(new NotificationChannel(
                CHANNEL, "接続の維持", NotificationManager.IMPORTANCE_MIN));
        PendingIntent open = PendingIntent.getActivity(this, 0,
                new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        Notification n = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(android.R.drawable.stat_notify_sync)
                .setContentTitle("harness")
                .setContentText("バックグラウンドでも接続を維持しています")
                .setContentIntent(open)
                .addAction(new Notification.Action.Builder(null, "設定",
                        PendingIntent.getActivity(this, 1, new Intent(this, SettingsActivity.class),
                                PendingIntent.FLAG_IMMUTABLE)).build())
                .setOngoing(true)
                .setShowWhen(false)
                .build();
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(1, n);
        }
        EventLog.add(this, "service start");
        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        EventLog.add(this, "service stop");
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }
}
