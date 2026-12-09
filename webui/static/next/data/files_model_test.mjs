import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  isFileTaskEligible, eligibleFileTasks, taskSelectLabel,
  joinPath, parentDir, sortEntries, formatFileSize,
} from "./files_model.js";

test("isFileTaskEligible: only Running and Detached are eligible (IA §5.2 & U9)", () => {
  assert.equal(isFileTaskEligible({ status: "Running" }), true);
  assert.equal(isFileTaskEligible({ status: "Detached" }), true);
  assert.equal(isFileTaskEligible({ status: "Succeeded" }), false);
  assert.equal(isFileTaskEligible({ status: "Failed" }), false);
  assert.equal(isFileTaskEligible({ status: "Cancelled" }), false);
  assert.equal(isFileTaskEligible({ status: "Held" }), false);
  assert.equal(isFileTaskEligible({ status: "Queued" }), false);
  assert.equal(isFileTaskEligible(null), false);
});

test("eligibleFileTasks filters out finished and queued tasks", () => {
  const tasks = [
    { id: "1", status: "Detached" },
    { id: "2", status: "Failed" },
    { id: "3", status: "Running" },
    { id: "4", status: "Succeeded" },
  ];
  assert.deepEqual(eligibleFileTasks(tasks).map((t) => t.id), ["1", "3"]);
});

test("path and entry helpers work cleanly", () => {
  assert.equal(joinPath("", "a.txt"), "a.txt");
  assert.equal(joinPath("src/", "/main.go"), "src/main.go");
  assert.equal(parentDir("a/b/c"), "a/b");
  assert.equal(parentDir("a"), "");
  assert.deepEqual(
    sortEntries([
      { name: "z.txt", isDir: false },
      { name: "b", isDir: true },
      { name: "a.txt", isDir: false },
      { name: "a", isDir: true },
    ]).map((e) => e.name),
    ["a", "b", "a.txt", "z.txt"],
  );
  assert.equal(formatFileSize(512), "512 B");
  assert.equal(formatFileSize(2048), "2.0 KiB");
  assert.ok(taskSelectLabel({ id: "abcdef123456", status: "Detached", repoPath: "/x/repo" }).includes("abcdef12"));
});
