// node --test webui/static/next/manage/caps_requests_test.mjs
// The caps-request card's models (caps_request_models.js, read through
// kernel/classic.js): the grouping per task, what a row offers, the
// decision's argument line, and the refresh a watch line triggers.
import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { capsRequestGroups, capsRequestActions, capsRequestDecideTokens, capsRequestButtonLabel,
  capsRequestEventLine, capsRequestRefresher, capsRequestForgetTokens, capsRequestCountsLabel } from "../kernel/classic.js";

const ID = "0123456789abcdef".repeat(2);
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));

test("groups keep the server's order and list each task's pending bits", () => {
  const rows = [
    { task: ID, bit: "file_read", state: "pending" },
    { task: ID, bit: "notify", state: "rejected" },
    { task: "f".repeat(32), bit: "exec_view", state: "approved" },
  ];
  assert.deepEqual(plain(capsRequestGroups(rows).map((g) => [g.short, g.pending, g.rows.length])),
    [[ID.slice(0, 8), ["file_read"], 2], ["ffffffff", [], 1]]);
  assert.deepEqual(plain(capsRequestGroups(undefined)), []);
});

test("a pending bit is approved or rejected; a rejected one may still be approved; an approved one offers nothing", () => {
  assert.deepEqual(plain(capsRequestActions({ state: "pending" })), ["approve", "reject"]);
  assert.deepEqual(plain(capsRequestActions({ state: "rejected" })), ["approve"]);
  assert.deepEqual(plain(capsRequestActions({ state: "approved" })), []);
});

test("the decision's argument line, and the count with zero printed", () => {
  assert.deepEqual(plain(capsRequestDecideTokens(ID, "")), [ID]);
  assert.deepEqual(plain(capsRequestDecideTokens(ID, "notify")), [ID, "--caps", "notify"]);
  assert.equal(capsRequestButtonLabel(0), "🛡 Caps requests (0)");
  assert.equal(capsRequestButtonLabel(undefined), "🛡 Caps requests (?)");
});

test("a caps-request watch line reloads, coalesced; another line does nothing", async () => {
  assert.equal(capsRequestEventLine("caps-request 01234567 kind=CapsRequestChanged pending=1 ts=1"), true);
  assert.equal(capsRequestEventLine("issue 01234567 kind=IssueChanged"), false);
  let loads = 0, release;
  const gate = new Promise((r) => { release = r; });
  const on = capsRequestRefresher(async () => { loads++; if (loads === 1) await gate; });
  on("issue 01234567 kind=IssueChanged");
  on("caps-request 01234567 kind=CapsRequestChanged pending=1 ts=1");
  on("caps-request 01234567 kind=CapsRequestChanged pending=2 ts=2");
  on("caps-request 01234567 kind=CapsRequestChanged pending=3 ts=3");
  release();
  await new Promise((r) => setTimeout(r, 10));
  assert.equal(loads, 2, "one load and one follow-up for the burst");
});

test("forget's argument line, and the counts with zero printed and the hidden state said", () => {
  assert.deepEqual(plain(capsRequestForgetTokens(ID, "")), ["--forget", ID]);
  assert.deepEqual(plain(capsRequestForgetTokens(ID, "notify")), ["--forget", ID, "--need", "notify"]);
  const res = { pending: 0, approved: 2, rejected: 1, dropped: 0 };
  assert.equal(capsRequestCountsLabel(res, false), "0 pending · 2 approved · 1 rejected (決定済みは非表示) · 0 dropped by a full list");
  assert.equal(capsRequestCountsLabel(res, true), "0 pending · 2 approved · 1 rejected · 0 dropped by a full list");
});
