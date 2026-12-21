package com.on_keyday.harness;

import android.app.Activity;
import android.os.Bundle;
import android.text.InputType;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.Switch;
import android.widget.TextView;

/** Server URL, the keep-alive switch, and the event log. */
public class SettingsActivity extends Activity {
    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        int pad = (int) (16 * getResources().getDisplayMetrics().density);

        LinearLayout col = new LinearLayout(this);
        col.setOrientation(LinearLayout.VERTICAL);
        col.setPadding(pad, pad, pad, pad);

        TextView title = new TextView(this);
        title.setText("harness 設定");
        title.setTextSize(22);
        col.addView(title);

        TextView urlLabel = new TextView(this);
        urlLabel.setText("WebUI の URL (ブラウザで開いているもの。#psk= を含む)");
        col.addView(urlLabel);

        EditText url = new EditText(this);
        // Masked: the URL carries the PSK.
        url.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        url.setHint("ここに URL を貼り付け (未入力)");
        url.setText(Prefs.get(this).getString(Prefs.URL, ""));
        col.addView(url);

        Switch keep = new Switch(this);
        keep.setText("バックグラウンドでも接続を維持 (常駐通知)");
        keep.setChecked(Prefs.get(this).getBoolean(Prefs.KEEP_ALIVE, true));
        col.addView(keep);

        Switch force = new Switch(this);
        force.setText("試験: WebView を常に表示中として扱う (アプリ再起動で反映)");
        force.setChecked(Prefs.get(this).getBoolean(Prefs.FORCE_VISIBLE, false));
        col.addView(force);

        Button save = new Button(this);
        save.setText("保存して開く");
        save.setOnClickListener(v -> {
            String u = url.getText().toString().trim();
            // Only the length is logged: the URL carries the PSK.
            EventLog.add(this, "save pressed urlLen=" + u.length());
            if (!u.startsWith("http://") && !u.startsWith("https://")) {
                android.widget.Toast.makeText(this,
                        "URL が空か、http:// / https:// で始まっていません", android.widget.Toast.LENGTH_LONG).show();
                return;
            }
            boolean ok = Prefs.get(this).edit()
                    .putString(Prefs.URL, u)
                    .putBoolean(Prefs.KEEP_ALIVE, keep.isChecked())
                    .putBoolean(Prefs.FORCE_VISIBLE, force.isChecked())
                    .commit();
            EventLog.add(this, "settings saved ok=" + ok + " keepAlive=" + keep.isChecked() + " forceVisible=" + force.isChecked());
            finish();
            startActivity(new android.content.Intent(this, MainActivity.class));
        });
        col.addView(save);

        TextView logLabel = new TextView(this);
        logLabel.setText("\nイベントログ");
        col.addView(logLabel);

        TextView log = new TextView(this);
        log.setTextIsSelectable(true);
        log.setTypeface(android.graphics.Typeface.MONOSPACE);
        log.setTextSize(11);
        log.setText(EventLog.read(this));
        col.addView(log);

        Button clear = new Button(this);
        clear.setText("ログを消す");
        clear.setOnClickListener(v -> {
            EventLog.clear(this);
            log.setText("");
        });
        col.addView(clear);

        ScrollView scroll = new ScrollView(this);
        scroll.addView(col, new ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        SystemInsets.pad(scroll);
        setContentView(scroll);
    }
}
