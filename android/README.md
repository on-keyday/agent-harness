# android/ — the WebUI as an Android app

A WebView wrapper around the harness WebUI (`static/next`) with a foreground
service, for using the WebUI from a phone without a browser tab that drops its
connection whenever another app comes to the front. Personal use; it is built
with a debug key and is not meant for a store.

- `MainActivity` — a full-screen WebView. It does not pause the WebView's JS
  when the activity is paused, and Back on the first page moves the app to the
  background instead of finishing it. It hands the page two objects:
  `HarnessApp.openSettings()`, which the WebUI's ⋯ menu shows as
  「アプリの設定」 (`webui/static/next/kernel/app_host.js`), and
  `HarnessAppLog.event(text)` for the event log.
- `KeepAliveService` — does nothing but stay in the foreground (ongoing
  notification), so Android does not freeze the process.
- `SettingsActivity` — opened from the WebUI's ⋯ menu, the launcher icon's
  long-press menu (設定) or the notification's action: the URL (with
  `#psk=`, shown masked), the keep-alive switch, the "treat the WebView as
  always visible" switch, and the event log (activity pause/resume/destroy,
  the service starting and stopping, every WebSocket open/close with its close
  code and lifetime). The log keeps its newer half when it passes 64 KB.

Build: `ANDROID_HOME=... ./build.sh` (JDK 17+, build-tools 35.0.0,
platforms android-35). Install: `adb install -r harness-webui.apk`, or copy
the APK to the phone and open it.

Not here: UDP. The wasm cannot use it (`connauth/dial_endpoint_js.go`).

## What keeps the connection alive (measured, 2026-12-21)

On one phone (Android 17, WebView Chrome 159), against a server whose
inactivity GC drops a connection after 1 minute without a received message:

- With the keep-alive service alone, the page still stops about a minute
  after the app goes to the background: Chromium freezes a hidden page. The
  "always visible" switch (`onWindowVisibilityChanged` reports VISIBLE) is
  what keeps it running; with both on, a connection lasted 7 hours through
  Doze.
- The page's timers, Go wasm's included (`wasm_exec.js` turns them into
  `setTimeout`), count `CLOCK_MONOTONIC`: time the CPU is awake, not wall
  time. In Doze the CPU was awake 12–18% of the time, so the 15 s keepalive
  ping went out every 85–183 s of wall time — past the server's 1 minute.
- The connection survived anyway because the page answers every message the
  server pushes (task events), and the server counts those answers. A server
  with nothing to push for over a minute would drop the connection.
- Because the page counts as visible, the WebUI's 5 s list poll (about 140 KB
  a time on a busy server) keeps running in the background. The WebUI's
  mobile mode (60 s) reduces it.
