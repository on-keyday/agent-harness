// The issue list on the WebUI, under `node --test` with the real wasm bridge
// (harness_env.mjs). `make js-test` runs this.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage, recordingCtx, named } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const plain = (v) => JSON.parse(JSON.stringify(v ?? null));
const eq = (a, b, m) => assert.deepEqual(plain(a), plain(b), m);
const page = await loadPage(dir);
const ID = "0123456789abcdef".repeat(2);

const run = async (line, overrides) => {
  const ctx = recordingCtx(page, overrides);
  let out, err;
  try {
    out = await page.runVerbCommand(page.tokenize(line), ctx);
  } catch (e) {
    err = e.message;
  }
  return { out, err, calls: ctx.calls };
};

test("the bridge exports the nine issue calls, each named by a dispatch entry", () => {
  const fns = { new: "issueNew", edit: "issueEdit", propose: "issuePropose", decide: "issueDecide",
    close: "issueClose", reopen: "issueReopen", rm: "issueRm", ls: "issueList", show: "issueShow" };
  for (const [sub, fn] of Object.entries(fns)) {
    assert.equal(typeof page.bridge[fn], "function", fn);
    const how = page.bridge.dispatch()[`issue ${sub}`];
    assert.ok(how && how.fn === fn, `issue ${sub}: dispatch names ${how && how.fn}, want ${fn}`);
  }
});

test("issueActions: which buttons a state shows", () => {
  eq(page.issueActions({ stateKind: "open" }), ["propose", "decide", "drop", "edit"]);
  eq(page.issueActions({ stateKind: "running" }), []);
  eq(page.issueActions({ stateKind: "closed" }), ["reopen", "archive", "rm"]);
  eq(page.issueActions(undefined), []);
});

test("issueStateLabel is the Go cell: a closed issue carries its reason", () => {
  assert.equal(page.issueStateLabel({ state: "closed:task_succeeded" }), "closed:task_succeeded");
  assert.equal(page.issueStateLabel({}), "");
});

const parse = (line) => page.bridge.parseCommand(line);
const authority = { caps: "file_read", scope: "subtree", scopeFor: [], grantConditions: [], delegateCaps: "none", delegateScope: "subtree", spawnDepth: "unbounded", maxDescendants: "unbounded" };

test("issueDecideRequest: a proposal alone, text alone, and both parse with the verb's own grammar", () => {
  const p = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "1h", authority }, parse);
  assert.equal(p.id, ID);
  assert.ok(p.tokens.join(" ").includes("--proposal 0"), "proposal 0 is a choice, not an absent one");
  assert.ok(!p.tokens.includes("--text"));
  const t = page.issueDecideRequest({ id: ID, proposal: null, text: "do it by hand", deadline: "", authority }, parse);
  assert.ok(t.tokens.includes("--text") && !t.tokens.includes("--proposal") && !t.tokens.includes("--deadline"));
  const both = page.issueDecideRequest({ id: ID, proposal: 1, text: "and add a test", deadline: "30m", authority }, parse);
  assert.ok(both.tokens.includes("--proposal") && both.tokens.includes("--text"));
  assert.ok(both.tokens.includes("--caps") && both.tokens.includes("file_read"), "the authority is sent, whole");
});

test("issueDecideRequest: neither a proposal nor text is refused with the verb's own words", () => {
  const want = parse(["issue", "decide", ID]);
  assert.ok(want.error, "the grammar refuses a bare decide");
  assert.throws(() => page.issueDecideRequest({ id: ID, proposal: null, text: "   ", deadline: "1h", authority }, parse),
    (e) => e.message === want.error);
});

test("issueNewTokens and issueEditTokens", () => {
  assert.throws(() => page.issueNewTokens({ title: "  " }), /title is required/);
  const t = page.issueNewTokens({ title: "flaky", body: "1 in 6", key: "k", repo: "/r", agent: "claude", proposals: ["retry", " ", "pin"] });
  eq(t, ["--title", "flaky", "--body", "1 in 6", "--key", "k", "--repo", "/r", "--agent", "claude", "--proposal", "retry", "--proposal", "pin"]);
  assert.ok(!parse(["issue", "new", ...t]).error, "the tokens parse");
  eq(page.issueEditTokens(ID, { title: "a", body: "x", repo: "/r", agent: "" }, { title: "a", body: "", repo: "/q", agent: "" }),
    [ID, "--repo", "/q", "--body", ""]);
});

// The issue's own agent args (issue new / edit --agent-arg).
test("issueNewTokens and issueEditTokens carry the issue's agent args", () => {
  const t = page.issueNewTokens({ title: "flaky", repo: "/r", agent: "claude", agentArgs: ["--model", "o 3"] });
  eq(t, ["--title", "flaky", "--repo", "/r", "--agent", "claude", "--agent-arg", "--model", "--agent-arg", "o 3"]);
  assert.ok(!parse(["issue", "new", ...t]).error, "the tokens parse");
  const was = { title: "a", agentArgs: ["-a"] };
  // Unchanged: not named (the stored list is kept); a caller passing none (the old page) is unchanged too.
  eq(page.issueEditTokens(ID, was, { title: "a", agentArgs: ["-a"] }), [ID]);
  eq(page.issueEditTokens(ID, { title: "a" }, { title: "a" }), [ID]);
  // Changed: the whole list; emptied: the lone "" that clears it.
  const repl = page.issueEditTokens(ID, was, { title: "a", agentArgs: ["-b", "-c"] });
  eq(repl, [ID, "--agent-arg", "-b", "--agent-arg", "-c"]);
  assert.ok(!parse(["issue", "edit", ...repl]).error, "the replacing line parses");
  const clear = page.issueEditTokens(ID, was, { title: "a", agentArgs: [] });
  eq(clear, [ID, "--agent-arg", ""]);
  assert.ok(!parse(["issue", "edit", ...clear]).error, "the clearing line parses");
});

// A proposal rewritten in place (issue edit --proposal N --text T, Amendment 11).
test("issueEditTokens rewrites one proposal by its number", async () => {
  const was = { title: "a", proposals: ["retry", "pin the seed"] };
  eq(page.issueEditTokens(ID, was, { title: "a", proposals: ["retry", "pin the seed"] }), [ID]);
  const one = page.issueEditTokens(ID, was, { title: "a", proposals: ["retry", "pin the seed to 42 "] });
  eq(one, [ID, "--proposal", "1", "--text", "pin the seed to 42"]);
  assert.ok(!parse(["issue", "edit", ...one]).error, "the rewriting line parses");
  // Number 0 is a number, not absence.
  eq(page.issueEditTokens(ID, was, { title: "a", proposals: ["retry twice", "pin the seed"] }),
    [ID, "--proposal", "0", "--text", "retry twice"]);
  assert.throws(() => page.issueEditTokens(ID, was, { title: "a", proposals: ["x", "y"] }), /one proposal/);
  assert.throws(() => page.issueEditTokens(ID, was, { title: "a", proposals: ["  ", "pin the seed"] }), /cannot be emptied/);
  // The grammar: the number and the text come together.
  assert.ok(parse(["issue", "edit", ID, "--proposal", "1"]).error, "--proposal without --text is refused");
  assert.ok(parse(["issue", "edit", ID, "--text", "x"]).error, "--text without --proposal is refused");
  // The command line reaches it too.
  const ok = await run(`issue edit ${ID} --proposal 1 --text "pin it"`);
  assert.equal(ok.err, undefined, `edit --proposal through the command line: ${ok.err}`);
  eq(named(ok.calls, "issueEdit")[0][1], [ID, "--proposal", "1", "--text", "pin it"]);
});

test("the three issue capability bits survive the BigInt path", () => {
  const issueEdit = 34359738368, issueDecide = 68719476736; // 2^35, 2^36: past 32 bits
  const issueView = 274877906944; // 2^38, the 39th bit
  assert.equal(page.capHas(issueEdit, issueEdit), true);
  assert.equal(page.capHas(issueEdit, issueDecide), false);
  assert.equal(page.capHas(page.capOr(issueEdit, issueDecide), issueDecide), true);
  const three = page.capOr(page.capOr(issueEdit, issueDecide), issueView);
  assert.equal(page.capHas(three, issueView), true);
  assert.equal(page.capHas(page.capXor(three, issueView), issueView), false);
  assert.equal(page.capHas(page.capXor(three, issueView), issueEdit), true, "dropping bit 38 keeps the others");
  const caps = page.bridge.capList();
  for (const [name, bit] of [["issue_edit", issueEdit], ["issue_decide", issueDecide], ["issue_view", issueView]]) {
    const c = caps.find((x) => x.name === name);
    assert.ok(c, `${name} is in the capability list`);
    assert.equal(c.bit, bit);
  }
});

test("a task started by an issue renders issue=<id8> where schedule= renders", () => {
  assert.equal(page.taskIssueModel({ issueId: "" }), null);
  assert.equal(page.taskIssueModel({}), null);
  const m = page.taskIssueModel({ issueId: ID });
  assert.equal(m.label, "issue=01234567");
  assert.equal(m.id, ID);
});

test("issueEventRefresher: only an open dialog, only an issue line, coalesced", async () => {
  let open = false, loads = 0, release;
  const load = () => { loads++; return new Promise((r) => { release = r; }); };
  const on = page.issueEventRefresher({ isOpen: () => open, load });
  on("issue 01234567 kind=IssueChanged state=open ts=1");
  assert.equal(loads, 0, "closed dialog");
  open = true;
  on("task aabbccddeeff kind=TaskEnded status=Succeeded ts=1 exit=0");
  assert.equal(loads, 0, "an unrelated line");
  on("issue 01234567 kind=IssueChanged state=open ts=1");
  on("task aabbccddeeff kind=TaskEnded status=Succeeded ts=1 exit=0 issue=01234567");
  on("issue 01234567 kind=IssueChanged state=running ts=2");
  assert.equal(loads, 1, "one load in flight");
  release();
  await new Promise((r) => setTimeout(r, 5));
  assert.equal(loads, 2, "the burst costs one follow-up");
  release();
});

test("the issue verbs dispatch through the bridge, and the page is told the list changed", async () => {
  let changed = 0;
  const { calls, err } = await run(`issue decide ${ID} --proposal 1 --text hurry`, { issuesChanged: () => changed++ });
  assert.equal(err, undefined);
  const [, tokens] = named(calls, "issueDecide")[0];
  eq(tokens, [ID, "--proposal", "1", "--text", "hurry"]);
  const ls = await run("issue ls --json", { issueList: { rows: [], text: "[]" } });
  assert.equal(ls.out, "[]");
  const st = await run("issue ls --state open,closed:dropped", { issueList: { rows: [], text: "" } });
  const plain = { json: false, repo: [], keyPrefix: "", group: "none", archived: false };
  eq(named(st.calls, "issueList")[0][1], { ...plain, state: "open,closed:dropped" });
  // Every flag the grammar takes reaches the bridge: one dropped here is
  // accepted and silently ignored.
  const all = await run("issue ls --repo /r/a --repo - --key-prefix ux: --group key-prefix --archived", { issueList: { rows: [], text: "" } });
  eq(named(all.calls, "issueList")[0][1], { ...plain, state: "all", repo: ["/r/a", "-"], keyPrefix: "ux:", group: "key-prefix", archived: true });
  const badState = await run("issue ls --state done", { issueList: { rows: [], text: "" } });
  assert.ok(badState.err && badState.err.includes("not an issue state"), `the grammar refuses a bad --state: ${badState.err}`);
  const close = await run(`issue close ${ID}`);
  eq(named(close.calls, "issueClose")[0].slice(1), [ID]);
  const bare = await run(`issue decide ${ID}`);
  assert.ok(bare.err && bare.err.includes("issue decide"), `a bare decide is refused by the grammar: ${bare.err}`);
});

test("issueDecideRequest sends the edited_at the dialog read, and the row model carries it", () => {
  const r = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "", seenEditedAt: "1765274400123456789", authority }, parse);
  const i = r.tokens.indexOf("--seen-edited-at");
  assert.ok(i >= 0 && r.tokens[i + 1] === "1765274400123456789", "the digits survive as text");
  const none = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "", authority }, parse);
  assert.ok(!none.tokens.includes("--seen-edited-at"));
  assert.equal(page.issueRowModel({ id: ID, editedAtNs: "42" }).editedAtNs, "42");
});

test("issueDecideRequest: a drop is the reason and the staleness check, and parses with the verb's own grammar", () => {
  const r = page.issueDecideRequest({ id: ID, drop: true, text: "fixed on main already", seenEditedAt: "1765274400123456789",
    proposal: 1, deadline: "30m", authority }, parse);
  eq(r.tokens, [ID, "--drop", "--text", "fixed on main already", "--seen-edited-at", "1765274400123456789"]);
  assert.ok(!parse(["issue", "decide", ...r.tokens]).error, "the tokens parse");
  // What belongs to a task is not sent with a drop, whatever the form held.
  for (const flag of ["--proposal", "--deadline", "--caps", "--scope", "--delegate-caps"]) {
    assert.ok(!r.tokens.includes(flag), `a drop carried ${flag}`);
  }
});

test("issueDecideRequest: a drop with no reason is refused with the verb's own words", () => {
  const want = parse(["issue", "decide", ID, "--drop"]);
  assert.ok(want.error && want.error.includes("--text"), `the grammar refuses a drop with no text, naming --text: ${want.error}`);
  assert.throws(() => page.issueDecideRequest({ id: ID, drop: true, text: "  ", authority }, parse), (e) => e.message === want.error);
});

test("issue decide --drop: the grammar refuses what a drop would ignore", async () => {
  for (const extra of [["--proposal", "0"], ["--deadline", "1h"], ["--caps", "file_read"], ["--scope", "global"]]) {
    const b = parse(["issue", "decide", ID, "--drop", "--text", "no", ...extra]);
    assert.ok(b.error, `--drop ${extra[0]} was accepted`);
  }
  const ok = await run(`issue decide ${ID} --drop --text nope`);
  assert.equal(ok.err, undefined, `a drop through the command line: ${ok.err}`);
  eq(named(ok.calls, "issueDecide")[0][1], [ID, "--drop", "--text", "nope"]); // the call carries one token list
});

// decide --task (issue-tracker spec Amendment 4): the dialogs' resume picker.
test("issueDecideRequest: a named ended task and its conversation become --task / --resume-conversation", async () => {
  const TASK = "fedcba9876543210".repeat(2);
  const r = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "1h", task: TASK, resumeConversation: true, authority }, parse);
  const i = r.tokens.indexOf("--task");
  assert.ok(i >= 0 && r.tokens[i + 1] === TASK, `no --task: ${r.tokens.join(" ")}`);
  assert.ok(r.tokens.includes("--resume-conversation"));
  const none = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "1h", task: "", resumeConversation: false, authority }, parse);
  assert.ok(!none.tokens.includes("--task") && !none.tokens.includes("--resume-conversation"), "no task named: a new one");
  // The grammar, not the page, refuses a conversation with no task, and a drop with one.
  assert.throws(() => page.issueDecideRequest({ id: ID, proposal: 0, text: "", resumeConversation: true, authority }, parse), /--task/);
  assert.ok(parse(["issue", "decide", ID, "--drop", "--text", "no", "--task", TASK]).error, "--drop --task was accepted");
  const ok = await run(`issue decide ${ID} --proposal 0 --task ${TASK}`);
  assert.equal(ok.err, undefined, `decide --task through the command line: ${ok.err}`);
  eq(named(ok.calls, "issueDecide")[0][1], [ID, "--proposal", "0", "--task", TASK]);
});

// decide --agent / --agent-arg (issue-tracker spec Amendment 7).
test("issueDecideRequest: the run's agent and its args become --agent / one --agent-arg each", async () => {
  const r = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "1h", agent: "codex", agentArgs: ["--model", "o3"], authority }, parse);
  const i = r.tokens.indexOf("--agent");
  assert.ok(i >= 0 && r.tokens[i + 1] === "codex", `no --agent: ${r.tokens.join(" ")}`);
  eq(r.tokens.filter((_, n) => r.tokens[n - 1] === "--agent-arg"), ["--model", "o3"]);
  const none = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "1h", agent: "", agentArgs: [], authority }, parse);
  assert.ok(!none.tokens.includes("--agent") && !none.tokens.includes("--agent-arg"), "nothing named: the issue's agent");
  // The grammar refuses an agent beside a drop.
  assert.ok(parse(["issue", "decide", ID, "--drop", "--text", "no", "--agent", "codex"]).error, "--drop --agent was accepted");
  const ok = await run(`issue decide ${ID} --proposal 0 --agent codex --agent-arg -x`);
  assert.equal(ok.err, undefined, `decide --agent through the command line: ${ok.err}`);
  eq(named(ok.calls, "issueDecide")[0][1], [ID, "--proposal", "0", "--agent", "codex", "--agent-arg", "-x"]);
});

test("issueResumableTasks: ended, not credential, newest ended first, narrowed by every search term", () => {
  const t = (id, status, endedAt, extra = {}) => ({ id: id.repeat(32), status, endedAt, repoPath: "/repo", prompt: "p", ...extra });
  const tasks = [
    t("a", "Succeeded", 1), t("b", "Running", 0), t("c", "Failed", 3, { repoPath: "/other" }),
    t("d", "Cancelled", 2), t("e", "Detached", 0), t("f", "Succeeded", 9, { kind: "Credential" }),
  ];
  eq(page.issueResumableTasks(tasks, "").map((x) => x.id[0]), ["c", "d", "a"]);
  eq(page.issueResumableTasks(tasks, "other").map((x) => x.id[0]), ["c"]);
  eq(page.issueResumableTasks(tasks, "repo cancel").map((x) => x.id[0]), ["d"]);
  eq(page.issueResumableTasks(tasks, "aaaa").map((x) => x.id[0]), ["a"]);
  assert.equal(page.issueResumeRowLabel(tasks[0]), "aaaaaaaa Succeeded /repo p");
  assert.equal(page.issueResumeRowLabel({ ...tasks[0], issueId: "1234567890".repeat(3) + "ab" }), "aaaaaaaa Succeeded /repo issue=12345678");
  assert.equal(page.issueResumeRowLabel({ ...tasks[0], name: "nightly" }), "aaaaaaaa Succeeded /repo nightly");
});

test("issueDeliverChoices: commit first (the default), and every choice parses as --deliver", () => {
  const choices = page.issueDeliverChoices();
  assert.equal(choices[0].value, "commit");
  eq(choices.map((c) => c.value).sort(), ["commit", "land", "none"]);
  for (const c of choices) {
    const r = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "", deliver: c.value, authority }, parse);
    const i = r.tokens.indexOf("--deliver");
    assert.ok(i >= 0 && r.tokens[i + 1] === c.value, `--deliver ${c.value} in ${r.tokens}`);
  }
  const none = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "", authority }, parse);
  assert.ok(!none.tokens.includes("--deliver"), "no deliver named, none sent");
  const drop = page.issueDecideRequest({ id: ID, drop: true, text: "no", deliver: "land", authority }, parse);
  assert.ok(!drop.tokens.includes("--deliver"), "a drop carries no deliver");
  assert.ok(parse(["issue", "decide", ID, "--text", "x", "--deliver", "ship"]).error, "an unknown word is refused");
});

// The rest of session new's run options (issue-tracker spec Amendment 14).
test("issueDecideRequest carries session new's run options, only when named, and the grammar parses them", () => {
  const r = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "3h", authority,
    kind: "stream", turnEnd: "off", quiet: "", blocked: "20m", queueTimeout: "0",
    record: "off", pty: "default", worktree: "on", inject: "off" }, parse);
  const line = r.tokens.join(" ");
  for (const want of ["--stream", "--turn-end off", "--blocked 20m", "--queue-timeout 0", "--no-record", "--worktree", "--no-inject"]) {
    assert.ok(line.includes(want), `missing ${want} in ${line}`);
  }
  for (const not of ["--quiet", "--pty", "--no-pty", "--oneshot", "--record"]) {
    assert.ok(!r.tokens.includes(not), `unexpected ${not} in ${line}`);
  }
  const none = page.issueDecideRequest({ id: ID, proposal: 0, text: "", deadline: "", authority,
    kind: "", turnEnd: "", quiet: "", blocked: "", queueTimeout: "", record: "default", pty: "default", worktree: "default", inject: "default" }, parse);
  for (const flag of ["--stream", "--oneshot", "--turn-end", "--quiet", "--blocked", "--queue-timeout", "--record", "--no-record", "--pty", "--no-pty", "--worktree", "--no-worktree", "--inject", "--no-inject"]) {
    assert.ok(!none.tokens.includes(flag), `a default form sent ${flag}`);
  }
  const drop = page.issueDecideRequest({ id: ID, drop: true, text: "no", authority, kind: "stream", turnEnd: "off", record: "on" }, parse);
  eq(drop.tokens, [ID, "--drop", "--text", "no"]);
  assert.throws(() => page.issueDecideRequest({ id: ID, proposal: 0, text: "", authority, kind: "stream", pty: "on" }, parse),
    "a PTY on a stream session is refused by session new's own rule");
});

// The archive (docs/superpowers/specs/2026-12-16-issue-archive-design.md): two
// more calls, each named by a dispatch entry, and a detail model whose buttons
// follow the archived flag.
test("the bridge exports issueArchive and issueUnarchive, each named by a dispatch entry", () => {
  for (const [sub, fn] of Object.entries({ archive: "issueArchive", unarchive: "issueUnarchive" })) {
    assert.equal(typeof page.bridge[fn], "function", fn);
    const how = page.bridge.dispatch()[`issue ${sub}`];
    assert.ok(how && how.fn === fn, `issue ${sub}: dispatch names ${how && how.fn}, want ${fn}`);
  }
});

test("issueDetailModel: an archived issue offers unarchive and rm, never reopen or archive", () => {
  const row = { id: ID, stateKind: "closed", state: "closed:dropped" };
  const live = page.issueDetailModel({ id: ID, row, proposals: [], history: [], tasks: [] });
  eq(live.actions, ["reopen", "archive", "rm"]);
  assert.equal(live.archived, false);
  const archived = page.issueDetailModel({ id: ID, row, archived: true, proposals: [], history: [], tasks: [] });
  eq(archived.actions, ["unarchive", "rm"]);
  assert.equal(archived.archived, true);
  // the control: an archived flag does not change what an open issue offers
  const open = page.issueDetailModel({ id: ID, row: { id: ID, stateKind: "open", state: "open" }, proposals: [], history: [], tasks: [] });
  eq(open.actions, ["propose", "decide", "drop", "edit"]);
});
