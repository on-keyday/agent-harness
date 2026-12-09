// The facade over the wasm bridge (architecture spec §4.4).
//
// bridgeFor(unit, names) answers an object with exactly the declared names.
// Each entry calls window.harness[name] at call time and returns whatever it
// returns — a sync function stays sync, a Promise stays a Promise. Calling one
// before the wasm has installed window.harness throws "bridge not ready".
//
// This file and boot.js are the only ones in next/ that read window.harness
// (kernel/ratchet_test.mjs).

export function bridgeFor(unit, names) {
  const out = {};
  for (const name of names) {
    out[name] = (...args) => {
      const h = globalThis.harness;
      if (!h || typeof h[name] !== "function") {
        throw new Error(h ? `bridge: harness.${name} is not exported (declared by ${unit})` : `bridge not ready: ${name}`);
      }
      return h[name](...args);
    };
  }
  return Object.freeze(out);
}
