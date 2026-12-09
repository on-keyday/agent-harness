// Starts the wasm bridge for the next/ page: main.js's steps 1–3 (load
// main.wasm, wait for window.harness, connect with persist) and nothing else.
// Not copied: low-bandwidth mode, the wake reconnect, the #psk live reload,
// toasts. The operator secret is read by the wasm itself from #psk=
// (cli/psk_js.go), so the URL shape is the same as the existing page's.

// The same derivation as main.js's SERVER_CID: the page's own origin.
export const SERVER_CID = location.protocol.startsWith("https")
  ? `wss:${location.hostname}:${location.port || 443}-*`
  : `ws:${location.hostname}:${location.port || 80}-*`;

// bootHarness resolves with window.harness once the wasm has installed it.
// onConnection gets every {phase, attempt, nextRetryMs, error} the bridge
// reports. The connect is not awaited, as in main.js: the persist loop keeps
// dialing and reports through onConnection.
export async function bootHarness(onConnection) {
  const go = new Go(); // wasm_exec.js, loaded as a classic script before this module
  const result = await WebAssembly.instantiateStreaming(fetch("/static/main.wasm"), go.importObject);
  go.run(result.instance);
  const start = Date.now();
  while (typeof window.harness === "undefined") {
    if (Date.now() - start > 5000) throw new Error("wasm timeout");
    await new Promise((r) => setTimeout(r, 50));
  }
  window.harness.onConnectionChange(onConnection);
  window.harness.connect(SERVER_CID, { persist: true }).catch(
    (e) => onConnection({ phase: "closed", error: e.message }),
  );
  return window.harness;
}
