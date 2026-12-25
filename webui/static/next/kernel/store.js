// The store (architecture spec §4.3): what more than one unit reads.
//
// Input being typed, open/closed and selection stay in component state, which
// Preact keeps across polls for a component with the same key — the old page
// lost them because it rebuilt the list with innerHTML on every poll.
//
// No Preact import here, so node --test can drive it; the Preact hook that
// reads it is use_store.js.

let state = {
  conn: { bridge: "loading", phase: "connecting", attempt: 0, nextRetryMs: 0, error: "", principal: { kind: "operator", taskId: "" } },
  snap: null,
  allFinished: false,
  // The pending caps requests, re-read with each snapshot
  // (kernel/caps_requests.js); null until the first read answers.
  capsReq: null,
  slices: {},
};
const subs = new Set();

export function getState() { return state; }

export function subscribe(fn) {
  subs.add(fn);
  return () => subs.delete(fn);
}

function publish(next) {
  state = next;
  for (const fn of [...subs]) {
    try { fn(state); } catch (e) { console.error("store subscriber", e); }
  }
}

// kernelWrite sets one of the kernel-owned keys. Only kernel/ calls it — the
// structure test fails on a use anywhere else.
const KERNEL_KEYS = new Set(["conn", "snap", "allFinished", "capsReq"]);
export function kernelWrite(key, value) {
  if (!KERNEL_KEYS.has(key)) throw new Error(`kernelWrite: ${key} is not a kernel key`);
  publish({ ...state, [key]: value });
}

// defineSlice gives a unit one shared value under "<unit>.<name>". The
// defining module keeps set to itself and exports get (and useSlice from
// use_store.js for components); a second definition of the same name throws,
// so two units cannot both own one.
const defined = new Set();
export function defineSlice(unit, name, initial) {
  const id = `${unit}.${name}`;
  if (defined.has(id)) throw new Error(`defineSlice: ${id} is already defined`);
  defined.add(id);
  publish({ ...state, slices: { ...state.slices, [id]: initial } });
  return {
    id,
    get: () => state.slices[id],
    set(v) { publish({ ...state, slices: { ...state.slices, [id]: v } }); },
  };
}
