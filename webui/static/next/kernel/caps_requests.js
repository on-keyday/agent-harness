// The pending caps requests every screen can see (caps-request spec D13,
// amended 2026-12-10): the snapshot poll re-reads `caps requests` with each
// snapshot and writes the summary to the store's capsReq; the task list's
// "needs you" chip and the navs read it. No Preact, so node --test drives it.
//
// The rows are Go's (harness.capsRequestList, the pending entries in the
// order `caps requests` prints them); capsRequestGroups is the 権限 card's
// own grouping, so the card and these counts cannot disagree on a task.
import { capsRequestGroups } from "./classic.js";
import { CAPS_REQUEST_BADGE, HUB, NAV_NARROW } from "./views.js";

// capsRequestSummary is the store's capsReq from a list answer: the pending
// count (entries, as the TUI header counts them) and each task with pending
// bits, in the list's order.
export function capsRequestSummary(res) {
  const groups = capsRequestGroups((res && res.rows) || []).filter((g) => g.pending.length);
  return {
    known: true,
    pending: Number((res && res.pending) || 0),
    tasks: groups.map((g) => ({ task: g.task, short: g.short, bits: g.pending })),
    error: "",
  };
}

// capsRequestUnread is capsReq when the list could not be read: the count is
// unknown, not zero.
export function capsRequestUnread(error) {
  return { known: false, pending: 0, tasks: [], error: String(error || "") };
}

// navBadge is the badge on a nav item: the pending count on the view that
// lists the requests, and on the hub when that view is reached through it
// (the narrow nav has no slot for it); "?" when the list could not be read.
// "" otherwise -- a nav badge says "something waits here", so none is shown
// at zero; the count itself, zero included, is on the 権限 card's title.
export function navBadge(id, capsReq, narrow) {
  const v = CAPS_REQUEST_BADGE.view;
  const here = id === v || (narrow && id === "hub" && !NAV_NARROW.includes(v) && HUB.some((g) => g.items.includes(v)));
  if (!here || !capsReq) return "";
  if (!capsReq.known) return "?";
  return capsReq.pending > 0 ? String(capsReq.pending) : "";
}

// hubCountText is the hub row's count for the view that lists the requests.
export function hubCountText(capsReq) {
  if (!capsReq) return "";
  if (!capsReq.known) return "承認待ち ?";
  return `承認待ち ${capsReq.pending}`;
}
