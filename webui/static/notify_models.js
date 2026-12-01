"use strict";

// notifySeenTracker drops a notification the page already shows. The server
// replays its ring (the last 64 events) to every subscriber, including the
// re-subscribe after a reconnect, and stamps each event with server_epoch
// (one server process; a decimal string, since a nanosecond u64 is past what
// JSON.parse keeps exact) and seq (1, 2, 3 ... within the epoch). An event at
// or below the highest seq shown for its epoch is a repeat; an event of
// another epoch (the server restarted) is new and its epoch becomes current.
// Identity, not content: two identical notifications are both shown (notify
// long-text spec, L11). notify_test.mjs runs this under `node --test`.
function notifySeenTracker() {
  let epoch = "";
  let maxSeq = 0;
  return {
    admit(e) {
      const ep = String(e.server_epoch ?? "");
      const seq = Number(e.seq ?? 0);
      if (ep !== "" && ep === epoch && seq <= maxSeq) return false;
      epoch = ep;
      maxSeq = seq;
      return true;
    },
  };
}

// notifyIdLabel is the server's identity for a feed entry: "#seq", with the
// epoch in a tooltip. Two equal entries with two seqs were two notifications
// the server recorded, not one shown twice. null when the event carries none.
function notifyIdLabel(e) {
  const seq = Number(e.seq ?? 0);
  if (!seq) return null;
  return { text: `#${seq}`, title: `epoch ${String(e.server_epoch ?? "")}, seq ${seq}` };
}
