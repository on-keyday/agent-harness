import "./testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { repoLabelIn } from "./classic.js";

const WIN = "C:/workspace";
const POSIX = "/home/user/workspace";

test("a name that no other repo shares stays its last segment", () => {
  assert.equal(repoLabelIn(POSIX, [POSIX, "/srv/other"]), "workspace");
  assert.equal(repoLabelIn(POSIX, []), "workspace");
  assert.equal(repoLabelIn("", [POSIX]), "-");
});

test("C:/workspace and /home/user/workspace are told apart", () => {
  const all = [WIN, POSIX, WIN];
  assert.equal(repoLabelIn(WIN, all), "C:/workspace");
  assert.equal(repoLabelIn(POSIX, all), "user/workspace");
});

test("a backslash path is read the same, and the label grows only as far as it must", () => {
  assert.equal(repoLabelIn("C:\\work\\app", ["C:\\work\\app", "/srv/a/app", "/srv/b/app"]), "work/app");
  assert.equal(repoLabelIn("/srv/a/app", ["C:\\work\\app", "/srv/a/app", "/srv/b/app"]), "a/app");
  assert.equal(repoLabelIn("/srv/b/app", ["C:\\work\\app", "/srv/a/app", "/srv/b/app"]), "b/app");
});
