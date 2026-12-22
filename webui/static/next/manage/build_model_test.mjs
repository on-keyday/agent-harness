// node --test webui/static/next/manage/build_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildBadge, buildGroupLines } from "./build_model.js";

// A runner whose build differs from the server's with no known order says
// only that; one that cannot be compared is not called either.
test("a card's build badge: same, differs, unknown", () => {
  assert.deepEqual(buildBadge("3d35416e", "same"), { text: "3d35416e", tone: "ok", title: "the server's build" });
  assert.deepEqual(buildBadge("724502ad", "differs"), { text: "724502ad ≠ server", tone: "warn",
    title: "not the server's build; which is older is not known" });
  assert.deepEqual(buildBadge("unreported", "unknown"), { text: "unreported", tone: "neutral",
    title: "cannot be compared with the server's build" });
  assert.deepEqual(buildBadge("", undefined), { text: "-", tone: "neutral", title: "cannot be compared with the server's build" });
});

// The builds in use, one line each, the server's first; every other line is
// one to look at.
test("the build summary: one line per build, others marked", () => {
  const groups = [
    { rev: "3d35416e", server: true, uncomparable: false, members: ["server", "host-b"] },
    { rev: "724502ad", server: false, uncomparable: false, members: ["host-c", "host-d"] },
    { rev: "unreported", server: false, uncomparable: true, members: ["old"] },
  ];
  assert.deepEqual(buildGroupLines(groups), [
    { rev: "3d35416e", tone: "ok", note: "", members: "server, host-b" },
    { rev: "724502ad", tone: "warn", note: "", members: "host-c, host-d" },
    { rev: "unreported", tone: "neutral", note: "", members: "old" },
  ]);
  // No server build to compare with (a server older than the field): no line
  // is called the newest, and none is marked.
  assert.deepEqual(buildGroupLines([{ rev: "unreported", server: true, uncomparable: true, members: ["server"] },
    { rev: "724502ad", server: false, uncomparable: false, members: ["host-c"] }]), [
    { rev: "unreported", tone: "neutral", note: "", members: "server" },
    { rev: "724502ad", tone: "neutral", note: "", members: "host-c" },
  ]);
  assert.deepEqual(buildGroupLines(undefined), []);
});

// With both builds placed in the history the badge says which way and by how
// many commits, in the bridge's words; a build ahead of the server's is not
// one "still to update", so it is not amber.
test("a card's build badge: older, newer, diverged", () => {
  assert.deepEqual(buildBadge("724502ad", "older", "3 older", "3 commits older than the server's build"),
    { text: "724502ad · 3 older", tone: "warn", title: "3 commits older than the server's build" });
  assert.deepEqual(buildBadge("aaaa1111", "newer", "2 newer", "2 commits newer than the server's build"),
    { text: "aaaa1111 · 2 newer", tone: "info", title: "2 commits newer than the server's build" });
  assert.deepEqual(buildBadge("55555555", "diverged", "diverged", "diverged from the server's build (…)"),
    { text: "55555555 · diverged", tone: "warn", title: "diverged from the server's build (…)" });
  // A differing build with no known order keeps its mark, with the bridge's sentence.
  assert.deepEqual(buildBadge("99999999", "differs", "differs", "not the server's build; which is older is not known (…)"),
    { text: "99999999 ≠ server", tone: "warn", title: "not the server's build; which is older is not known (…)" });
  // An unknown relation is never given a direction, whatever else arrives.
  assert.deepEqual(buildBadge("unstamped", "unknown", "unknown", "cannot be compared with the server's build"),
    { text: "unstamped", tone: "neutral", title: "cannot be compared with the server's build" });
});

test("the build summary says how each other build stands to the server's", () => {
  const groups = [
    { rev: "3d35416e", server: true, uncomparable: false, members: ["server", "host-b"], vs: "same", vsLabel: "same" },
    { rev: "724502ad", server: false, uncomparable: false, members: ["host-c"], vs: "older", vsLabel: "3 older" },
    { rev: "aaaa1111", server: false, uncomparable: false, members: ["host-d"], vs: "newer", vsLabel: "2 newer" },
    { rev: "55555555", server: false, uncomparable: false, members: ["host-e"], vs: "diverged", vsLabel: "diverged" },
    { rev: "99999999", server: false, uncomparable: false, members: ["host-f"], vs: "differs", vsLabel: "differs" },
    { rev: "unreported", server: false, uncomparable: true, members: ["old"], vs: "unknown", vsLabel: "unknown" },
  ];
  assert.deepEqual(buildGroupLines(groups), [
    { rev: "3d35416e", tone: "ok", note: "", members: "server, host-b" },
    { rev: "724502ad", tone: "warn", note: "3 older", members: "host-c" },
    { rev: "aaaa1111", tone: "info", note: "2 newer", members: "host-d" },
    { rev: "55555555", tone: "warn", note: "diverged", members: "host-e" },
    { rev: "99999999", tone: "warn", note: "differs", members: "host-f" },
    { rev: "unreported", tone: "neutral", note: "", members: "old" },
  ]);
});
