package com.on_keyday.harness;

import android.content.Context;
import android.content.SharedPreferences;

/** App-private settings. The URL carries the operator PSK in its #psk= fragment. */
final class Prefs {
    static final String URL = "url";
    static final String KEEP_ALIVE = "keep_alive";
    static final String FORCE_VISIBLE = "force_visible";

    static SharedPreferences get(Context c) {
        return c.getSharedPreferences("harness", Context.MODE_PRIVATE);
    }

    private Prefs() {}
}
