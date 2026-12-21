package com.on_keyday.harness;

import android.os.Build;
import android.view.View;
import android.view.WindowInsets;

/**
 * Pads a root view by the system bars and the keyboard. targetSdk 35 on
 * Android 15+ draws every window edge to edge, so without this the first
 * views sit under the status/title bar and adjustResize no longer shrinks
 * the window for the keyboard.
 */
final class SystemInsets {
    static void pad(View v) {
        final int l = v.getPaddingLeft(), t = v.getPaddingTop(), r = v.getPaddingRight(), b = v.getPaddingBottom();
        v.setOnApplyWindowInsetsListener((view, in) -> {
            int il, it, ir, ib;
            if (Build.VERSION.SDK_INT >= 30) {
                android.graphics.Insets i = in.getInsets(
                        WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                il = i.left; it = i.top; ir = i.right; ib = i.bottom;
            } else {
                il = in.getSystemWindowInsetLeft(); it = in.getSystemWindowInsetTop();
                ir = in.getSystemWindowInsetRight(); ib = in.getSystemWindowInsetBottom();
            }
            view.setPadding(l + il, t + it, r + ir, b + ib);
            return WindowInsets.CONSUMED;
        });
    }

    private SystemInsets() {}
}
