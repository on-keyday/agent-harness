// The kernel's running parts and their start order (architecture spec §4.1):
//   1. hooks.js is already evaluated (app.js imports it first), so the 17
//      window.harness_* exist before the wasm can call one;
//   2. the shell is drawn (app.js), before the wasm;
//   3. the wasm boots;
//   4. the units register (onBridgeReady);
//   5. the connection starts and the poll is armed.
import { harness } from "./harness.js";
import { bootWasm } from "./boot.js";
import { createConnection } from "./connection.js";
import { createSnapshotPoll } from "./snapshot.js";
import { createKeepAwake } from "./keepawake.js";
import { onHook } from "./hooks.js";
import { prefFor, storageFor } from "./prefs.js";
import { getState, kernelWrite, defineSlice } from "./store.js";
import { provide } from "./intents.js";
import { parseRoute, buildHash } from "./router.js";
import { recordTaskEvent } from "./task_events.js";
import { createLogin } from "./login_model.js";
import { loginSlot, pendingLoginSlot } from "./prefs.js";

const prefs = prefFor("kernel");

export const route = defineSlice("kernel", "route", parseRoute(globalThis.location ? location.hash : ""));
export const mobileMode = defineSlice("kernel", "mobileMode", prefs.get("mobileMode", "off") === "on");
export const lowBandwidthOn = defineSlice("kernel", "lowBandwidth", false);
export const keepAwakeState = defineSlice("kernel", "keepAwake", { want: false, engaged: false });

export const connection = createConnection({ bridge: harness, storage: storageFor("kernel") });
lowBandwidthOn.set(connection.lowBandwidth.isOn());

export const loginState = defineSlice("kernel", "login", { invited: false, stored: false, linked: false, expires: 0, problem: "" });
// The providers the server offers, null until asked (login.js asks when needed).
export const loginProviders = defineSlice("kernel", "loginProviders", null);
// login: this browser's login through an identity provider. Its first part runs
// here, before the wasm connects: it takes what the page was opened with.
export const login = createLogin({
  bridge: harness, loc: globalThis.location, hist: globalThis.history,
  stored: loginSlot, pending: pendingLoginSlot,
  fetch: (...a) => globalThis.fetch(...a), onState: (s) => loginState.set(s),
});

export const poll = createSnapshotPoll({
  bridge: harness,
  connection,
  onTaskEvent: (fn) => onHook("harness_onTaskEvent", fn),
});

export const keepAwake = createKeepAwake({
  prefs, nav: globalThis.navigator, doc: globalThis.document,
  onState: (s) => keepAwakeState.set(s),
});

export function navigate(view, param = "") {
  const next = buildHash(location.hash, view, param);
  if (next !== location.hash) location.hash = next; // hashchange updates route
}

export function toggleMobile() {
  const on = !mobileMode.get();
  mobileMode.set(on);
  prefs.set("mobileMode", on ? "on" : "off");
  poll.setMobile(on, document);
}

export function toggleLowBandwidth() {
  lowBandwidthOn.set(connection.lowBandwidth.toggle());
}

provide("kernel", "refreshSnapshot", () => poll.refresh());
provide("kernel", "navigate", (view, param) => navigate(view, param));
provide("kernel", "loggedOut", () => login.forget());
provide("kernel", "overviewView", () => navigate("tasks"));

export async function startKernel({ onBridgeReady }) {
  window.addEventListener("hashchange", () => route.set(parseRoute(location.hash)));
  keepAwake.start();
  login.open();
  try {
    await bootWasm();
  } catch (e) {
    kernelWrite("conn", { ...getState().conn, bridge: "failed", error: e.message });
    return;
  }
  await login.finish();
  try { onBridgeReady(); } catch (e) { console.error("register", e); }
  connection.start({ win: window, doc: document, loc: location });
  poll.setMobile(mobileMode.get(), document);
  poll.start({ doc: document });
  onHook("harness_onTaskEvent", recordTaskEvent);
}
