// The Android app (android/) hosts this page in a WebView and hands it one
// object, HarnessApp, whose openSettings() opens the app's own settings screen
// (the URL and the keep-alive switches live there, not in the page). In a
// browser there is no such object and nothing here shows.

// appHost returns the host object when the page runs inside the app, else null.
export function appHost(g = globalThis) {
  const h = g.HarnessApp;
  return h && typeof h.openSettings === "function" ? h : null;
}
