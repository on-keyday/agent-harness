// The Workspaces dialog's synchronous bridge calls (the form's rules), against
// the real wasm: the page asks Go whether a form may be saved, it never decides.
// `make js-test` runs this.
import { test } from "node:test";
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { loadPage } from "./harness_env.mjs";

const dir = path.dirname(fileURLToPath(import.meta.url));
const page = await loadPage(dir);
const bridge = page.ctx ? page.ctx.bridge : page.bridge;
const TASK = "0123456789abcdef".repeat(2);
const form = (over = {}) => ({
  name: "dev", serverCid: "", wsPath: "", repo: "", grid: "", gridSet: false, sshGateway: "", sshGatewaySet: false,
  tasks: [{ id: TASK, resume: "continue", runner: "assigned", resumePrompt: "", forwards: ["-L 3000:127.0.0.1:3000"] }],
  ...over,
});
const check = (f) => bridge.workspaceFormCheck(JSON.stringify(f));

test("a valid form passes the check", () => {
  assert.equal(check(form()), "");
});

test("each broken rule is refused with Go's own message", () => {
  assert.match(check(form({ name: "has space" })), /whitespace/);
  assert.match(check(form({ tasks: [{ ...form().tasks[0], forwards: ["-L nonsense"] }] })), /forward/);
  assert.match(check(form({ tasks: [{ ...form().tasks[0], resume: "always" }] })), /resume/);
  assert.match(check(form({ sshGateway: "localhost", sshGatewaySet: true })), /host:port/);
});

test("workspaceBlank checks the name and returns an empty form", () => {
  const ok = JSON.parse(JSON.stringify(bridge.workspaceBlank("dev")));
  assert.equal(ok.error, undefined);
  assert.deepEqual(ok.form.tasks, []);
  assert.match(bridge.workspaceBlank("two words").error, /whitespace/);
});
