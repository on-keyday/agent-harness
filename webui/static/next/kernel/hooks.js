// The Go→JS hooks (architecture spec §4.5). Go calls window.harness_<name>
// only if the page defined it and is silent otherwise, so a hook nobody
// defines makes terminal output, notifications or streams stop with no error.
// All 17 are defined here, at module evaluation — app.js imports this before
// the wasm runs — and a call nobody listens to is logged by name.
//
// Kinds:
//   broadcast: any number of listeners (task and notify events).
//   exclusive: one listener; a second claim throws. harness_xtermWrite is one,
//              which pins the shared terminal's single writer on the JS side.
//   keyed:     one listener per key (the first argument: a pane key, a raw
//              connection key, a pin key).

export const HOOKS = {
  harness_onTaskEvent: "broadcast",
  harness_onNotifyEvent: "broadcast",
  harness_xtermWrite: "exclusive",
  harness_onInteractiveClosed: "exclusive",
  harness_streamOpen: "exclusive",
  harness_streamLine: "exclusive",
  harness_streamClosed: "exclusive",
  harness_previewOpen: "keyed",
  harness_previewWrite: "keyed",
  harness_previewResize: "keyed",
  harness_previewClosed: "keyed",
  harness_streamPaneOpen: "keyed",
  harness_streamPaneLine: "keyed",
  harness_streamPaneClosed: "keyed",
  harness_rawData: "keyed",
  harness_rawClosed: "keyed",
  harness_previewPinClosed: "keyed",
};

const broadcast = new Map();   // name -> Set<fn>
const exclusive = new Map();   // name -> fn
const keyed = new Map();       // name -> Map<key, fn>

function kindOf(name) {
  const k = HOOKS[name];
  if (!k) throw new Error(`hooks: ${name} is not a Go→JS hook`);
  return k;
}

function unheard(name) {
  console.warn(`hooks: ${name} called with no listener`);
}

for (const [name, kind] of Object.entries(HOOKS)) {
  if (kind === "broadcast") {
    globalThis[name] = (...args) => {
      const fns = broadcast.get(name);
      if (!fns || fns.size === 0) return unheard(name);
      for (const fn of [...fns]) {
        try { fn(...args); } catch (e) { console.error(name, e); }
      }
    };
  } else if (kind === "exclusive") {
    globalThis[name] = (...args) => {
      const fn = exclusive.get(name);
      if (!fn) return unheard(name);
      return fn(...args);
    };
  } else {
    globalThis[name] = (key, ...args) => {
      const fn = keyed.get(name)?.get(key);
      if (!fn) return unheard(`${name}(${key})`);
      return fn(key, ...args);
    };
  }
}

// onHook adds a listener to a broadcast hook; the answer removes it.
export function onHook(name, fn) {
  if (kindOf(name) !== "broadcast") throw new Error(`hooks: ${name} is ${HOOKS[name]}, use claimHook`);
  if (!broadcast.has(name)) broadcast.set(name, new Set());
  broadcast.get(name).add(fn);
  return () => broadcast.get(name).delete(fn);
}

// claimHook takes an exclusive hook; the answer releases it.
export function claimHook(name, fn) {
  if (kindOf(name) !== "exclusive") throw new Error(`hooks: ${name} is ${HOOKS[name]}, not exclusive`);
  if (exclusive.has(name)) throw new Error(`hooks: ${name} already has its one listener`);
  exclusive.set(name, fn);
  return () => { if (exclusive.get(name) === fn) exclusive.delete(name); };
}

// claimKeyed takes one key of a keyed hook; the answer releases it.
export function claimKeyed(name, key, fn) {
  if (kindOf(name) !== "keyed") throw new Error(`hooks: ${name} is ${HOOKS[name]}, not keyed`);
  if (!keyed.has(name)) keyed.set(name, new Map());
  const m = keyed.get(name);
  if (m.has(key)) throw new Error(`hooks: ${name}(${key}) already has its one listener`);
  m.set(key, fn);
  return () => { if (m.get(key) === fn) m.delete(key); };
}
