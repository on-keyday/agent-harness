package com.on_keyday.harness;

import android.content.Context;
import android.util.Log;
import java.io.File;
import java.io.FileWriter;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.text.SimpleDateFormat;
import java.util.Date;
import java.util.Locale;

/**
 * A timestamped log of lifecycle and WebSocket events, kept in a file so it
 * survives the process being killed. The settings screen shows it, so that
 * when the connection seems to have dropped the lines around it can be read.
 */
final class EventLog {
    private static final String NAME = "events.log";
    private static final int MAX_BYTES = 64 * 1024;

    static synchronized void add(Context c, String msg) {
        String line = new SimpleDateFormat("MM-dd HH:mm:ss", Locale.ROOT).format(new Date()) + " " + msg;
        Log.i("harness", line);
        File f = new File(c.getFilesDir(), NAME);
        if (f.length() > MAX_BYTES) {
            keepNewerHalf(f);
        }
        try (FileWriter w = new FileWriter(f, true)) {
            w.write(line + "\n");
        } catch (IOException e) {
            Log.w("harness", "event log: " + e);
        }
    }

    // Drops the older half at a line boundary rather than the whole file, so
    // the lines just before the moment someone opens the log survive.
    private static void keepNewerHalf(File f) {
        try {
            byte[] all = Files.readAllBytes(f.toPath());
            int from = all.length - MAX_BYTES / 2;
            while (from < all.length && all[from - 1] != '\n') {
                from++;
            }
            Files.write(f.toPath(), java.util.Arrays.copyOfRange(all, from, all.length));
        } catch (IOException e) {
            f.delete();
        }
    }

    static synchronized String read(Context c) {
        File f = new File(c.getFilesDir(), NAME);
        try {
            return new String(Files.readAllBytes(f.toPath()), StandardCharsets.UTF_8);
        } catch (IOException e) {
            return "";
        }
    }

    static synchronized void clear(Context c) {
        new File(c.getFilesDir(), NAME).delete();
    }

    private EventLog() {}
}
