// The kernel's own wasm bridge declaration (architecture spec §4.4): the
// functions boot, connection and the snapshot poll call. The command line's
// set is separate (command.js), because the classic cmdline.js reaches the
// bridge through ctx.harness by those names.
import { bridgeFor } from "./bridge.js";

export const harness = bridgeFor("kernel", [
  "connect", "onConnectionChange", "reconnectNow", "setPageVisible", "probeConnection",
  "setLowBandwidth", "snapshot", "watch", "capsRequestList", "principal", "loginKey", "loginSign", "logout",
]);
