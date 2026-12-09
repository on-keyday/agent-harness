// Starts main.wasm (main.js:241-253 of the old page, copied: architecture
// spec D7 / §4.1). Resolves once the wasm has installed window.harness.
// window.harness_* must already be defined (kernel/hooks.js) — app.js imports
// hooks.js before calling this.

const WAIT_MS = 5000;

export async function bootWasm() {
  const go = new Go(); // wasm_exec.js, a classic script in next/index.html
  const result = await WebAssembly.instantiateStreaming(fetch("/static/main.wasm"), go.importObject);
  go.run(result.instance);
  const start = Date.now();
  while (typeof window.harness === "undefined") {
    if (Date.now() - start > WAIT_MS) throw new Error("wasm timeout: window.harness did not appear");
    await new Promise((r) => setTimeout(r, 50));
  }
}
