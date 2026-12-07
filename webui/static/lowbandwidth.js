// Low-bandwidth mode: while it is on, every attach this page makes (Reattach,
// preview, grid panes, the chat) asks the server for the current screen
// without the ring's history. The bridge holds the flag (harness
// .setLowBandwidth) and applies it at each attach, so toggling changes the
// NEXT attach and leaves what is already streaming alone.
// Plain declarations (no DOM reach at load) so lowbandwidth_test.mjs can drive it.

const LOW_BANDWIDTH_KEY = "harness.lowBandwidth";

// lowBandwidthSetting is the toggle's state over a storage (localStorage, or a
// fake). Storage may be absent or throw (private window, blocked site data):
// the toggle then works for this page and is simply not remembered.
function lowBandwidthSetting(storage) {
  let on = false;
  try { on = storage.getItem(LOW_BANDWIDTH_KEY) === "on"; } catch (_) { /* not remembered */ }
  let bridge = null;
  const tell = () => { if (bridge) bridge.setLowBandwidth(on); };
  return {
    isOn: () => on,
    // attach hands the state to the bridge once it exists, and on every
    // change after that. A toggle before then is kept and told here.
    attach(harness) { bridge = harness; tell(); },
    toggle() {
      on = !on;
      try { storage.setItem(LOW_BANDWIDTH_KEY, on ? "on" : "off"); } catch (_) { /* not remembered */ }
      tell();
      return on;
    },
  };
}
