// The snapshot poll (architecture spec §4.2): the only caller of
// harness.snapshot(). Features read store.snap and never poll.
//
// Kept from the old page:
//   - every 5s, every 60s in mobile mode (main.js:7, 12);
//   - stopped while the tab is hidden, one run on return (main.js:3318-3334);
//   - never two at once: singleFlight (reconnect.js:46);
//   - a run on every task event except TaskActivity (taskEventRefreshes,
//     task_models.js:570) and on every 'connected' (main.js:3313), where the
//     watch() subscription is also renewed (main.js:4276-4279);
//   - ONE allFinished bound for every snapshot: orderTasks reads the wasm's
//     lastListing, so a list and an order taken with different bounds lose
//     tasks between them (main.js:2530-2535).
// New here: each snapshot is followed by a read of `caps requests`, written
// to capsReq (kernel/caps_requests.js), so a pending request is counted on
// the task list and the navs without the 権限 screen open. A caps-request
// event is a watch line like any other and so refreshes too. The list read
// is best effort: its failure leaves the snapshot written and capsReq
// unread.
import { getState, kernelWrite } from "./store.js";
import { singleFlight, taskEventRefreshes } from "./classic.js";
import { setRefused } from "../kit/refused.js";
import { capsRequestSummary, capsRequestUnread } from "./caps_requests.js";

export const POLL_MS = 5000;
export const POLL_MOBILE_MS = 60000;

// createSnapshotPoll: bridge has snapshot / watch; connection is
// createConnection's; onTaskEvent subscribes to the broadcast hook.
export function createSnapshotPoll({ bridge, connection, onTaskEvent, write = kernelWrite, read = getState }) {
  let seq = 0;
  let timer = null;
  let mobile = false;

  const refresh = singleFlight(async () => {
    const s = await bridge.snapshot({ allFinished: read().allFinished });
    seq += 1;
    write("snap", { ...s, seq, at: Date.now() });
    setRefused(s.refused);
    try {
      write("capsReq", capsRequestSummary(await bridge.capsRequestList({})));
    } catch (e) {
      write("capsReq", capsRequestUnread((e && e.message) || e));
    }
  });

  // run: a refresh whose failure is logged, not thrown (a poll tick has no
  // caller to report to).
  const run = () => refresh().catch((e) => console.warn("snapshot:", e.message || e));

  function arm(doc) {
    if (timer) clearInterval(timer);
    timer = null;
    if (doc && doc.hidden) return;
    timer = setInterval(run, mobile ? POLL_MOBILE_MS : POLL_MS);
  }

  function start({ doc }) {
    onTaskEvent((json) => {
      let line = "";
      try { line = JSON.parse(json).line; } catch (_) { /* malformed: refresh anyway */ }
      if (taskEventRefreshes(line)) run();
    });
    connection.registerOnConnected(() => {
      bridge.watch().catch((e) => console.error("watch:", e));
      run();
    });
    doc.addEventListener("visibilitychange", () => {
      arm(doc);
      if (!doc.hidden) run();
    });
    arm(doc);
  }

  return {
    start,
    refresh,
    setMobile(on, doc) { mobile = !!on; arm(doc); },
    intervalMs: () => (mobile ? POLL_MOBILE_MS : POLL_MS),
    setAllFinished(on) { write("allFinished", !!on); return refresh(); },
  };
}
