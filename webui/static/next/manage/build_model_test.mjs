// node --test webui/static/next/manage/build_model_test.mjs
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildBadge, buildGroupLines } from "./build_model.js";

// The server is taken as the newest build: a runner that differs is one still
// to update, and says so; one that cannot be compared is not called either.
test("a card's build badge: same, differs, unknown", () => {
  assert.deepEqual(buildBadge("3d35416e", "same"), { text: "3d35416e", tone: "ok", title: "the server's build" });
  assert.deepEqual(buildBadge("724502ad", "differs"), { text: "724502ad ≠ server", tone: "warn",
    title: "not the server's build: still to update (the server is taken as the newest)" });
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
    { rev: "3d35416e", tone: "ok", members: "server, host-b" },
    { rev: "724502ad", tone: "warn", members: "host-c, host-d" },
    { rev: "unreported", tone: "neutral", members: "old" },
  ]);
  // No server build to compare with (a server older than the field): no line
  // is called the newest, and none is marked.
  assert.deepEqual(buildGroupLines([{ rev: "unreported", server: true, uncomparable: true, members: ["server"] },
    { rev: "724502ad", server: false, uncomparable: false, members: ["host-c"] }]), [
    { rev: "unreported", tone: "neutral", members: "server" },
    { rev: "724502ad", tone: "neutral", members: "host-c" },
  ]);
  assert.deepEqual(buildGroupLines(undefined), []);
});
