import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  isFileTaskEligible, eligibleFileTasks,
  joinPath, parentDir, sortEntries, formatFileSize,
  fileDeletion, folderDeletion, tarRequest, transferLabel,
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
});

test("a folder is deleted from inside it, and the worktree itself never", () => {
  const inner = folderDeletion("outer/inner");
  assert.equal(inner.rel, "outer/inner");
  assert.equal(inner.isDir, true);
  assert.match(inner.message, /outer\/inner を中身ごと/);
  assert.equal(folderDeletion("outer/").rel, "outer");
  for (const top of ["", "/", null, undefined]) assert.equal(folderDeletion(top), null);
});

test("the delete button takes the selected file only", () => {
  const f = fileDeletion("outer", { name: "a.txt", isDir: false });
  assert.equal(f.rel, "outer/a.txt");
  assert.equal(f.isDir, false);
  assert.equal(fileDeletion("outer", null), null);
  assert.equal(fileDeletion("outer", { name: "inner", isDir: true }), null);
});

test("the top folder is asked for as \".\", which the bridge takes, and any tar is named for its folder", () => {
  assert.deepEqual(tarRequest(""), { rel: ".", name: "worktree.tar" });
  assert.deepEqual(tarRequest("a/b"), { rel: "a/b", name: "b.tar" });
});

test("a transfer's line has its share when the size is known", () => {
  assert.equal(transferLabel({ label: "Pull a", transferred: 512, total: 1024 }), "Pull a: 50% (512 B / 1.0 KiB)");
  assert.equal(transferLabel({ label: "Pull a.tar", transferred: 512, total: 0 }), "Pull a.tar: 512 B…");
});
