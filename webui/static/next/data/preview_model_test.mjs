import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  PREVIEW_SANDBOX_BASE, PREVIEW_SANDBOX_INTERRUPTING,
  sandboxAttr, classifyPreview, parsePinTarget, pullPreview, missingNote, classifyResponse, responseNotes, pagePath, previewMaxBytesFor,
} from "./preview_model.js";

test("sandboxAttr matches architecture spec §8 item 6 exact tokens without allow-same-origin", () => {
  assert.equal(PREVIEW_SANDBOX_BASE, "allow-scripts allow-forms allow-pointer-lock");
  assert.equal(PREVIEW_SANDBOX_INTERRUPTING, "allow-modals allow-popups allow-downloads");
  assert.equal(sandboxAttr(false), "allow-scripts allow-forms allow-pointer-lock");
  assert.equal(
    sandboxAttr(true),
    "allow-scripts allow-forms allow-pointer-lock allow-modals allow-popups allow-downloads",
  );
  assert.ok(!sandboxAttr(false).includes("allow-same-origin"));
  assert.ok(!sandboxAttr(true).includes("allow-same-origin"));
});

test("classifyPreview distinguishes image, html, binary, and text", () => {
  assert.equal(classifyPreview("pic.png", new Uint8Array([1, 2])).kind, "image");
  assert.equal(classifyPreview("page.html", new TextEncoder().encode("<h1>hi</h1>")).kind, "html");
  assert.equal(classifyPreview("note.txt", new TextEncoder().encode("hello")).kind, "text");
  const bin = classifyPreview("data.bin", new Uint8Array([0, 1, 2, 0, 255]));
  assert.equal(bin.kind, "binary");
  assert.ok(bin.hex.length > 0);
});

test("parsePinTarget parses port and host:port", () => {
  assert.deepEqual(parsePinTarget("8080"), { host: "127.0.0.1", port: 8080, origin: "http://127.0.0.1:8080" });
  assert.deepEqual(parsePinTarget("localhost:3000"), { host: "localhost", port: 3000, origin: "http://localhost:3000" });
  assert.equal(parsePinTarget("bad"), null);
  assert.equal(parsePinTarget("99999"), null);
});

const MIB = 1024 * 1024;
// A file of n bytes, read as the bridge reads it: a range past the end is clamped.
const fileOf = (bytes) => {
  const reads = [];
  return { reads, range: async (offset, length) => { reads.push([offset, length]); return { bytes: bytes.subarray(offset, offset + length), total: bytes.length }; } };
};

test("a preview reads a picture or a page to 8 MiB and text to 4, and says what is missing", async () => {
  assert.deepEqual([previewMaxBytesFor("a.png"), previewMaxBytesFor("a.html"), previewMaxBytesFor("a.txt")], [8 * MIB, 8 * MIB, 4 * MIB]);
  const big = fileOf(new Uint8Array(5 * MIB).fill(65));
  const r = await pullPreview("a.txt", big.range);
  assert.equal(r.bytes.length, 4 * MIB);
  assert.equal(r.total, 5 * MIB);
  assert.match(missingNote(r.bytes.length, r.total, (n) => `${n / MIB}M`), /先頭 4M .*残り 1M/);
  assert.equal(missingNote(3, 3, String), "");
  const pic = fileOf(new Uint8Array(3 * MIB));
  assert.equal((await pullPreview("a.png", pic.range)).bytes.length, 3 * MIB);
  assert.deepEqual(pic.reads, [[0, 8 * MIB]]);
});

test("a binary file is read only as far as its hex dump goes; a text file joins without a seam", async () => {
  const bin = fileOf(new Uint8Array(3 * MIB));
  assert.equal((await pullPreview("a.dat", bin.range)).bytes.length, 4096);
  assert.equal(bin.reads.length, 1);
  const text = new TextEncoder().encode("0123456789".repeat(1000));
  assert.deepEqual((await pullPreview("a.txt", fileOf(text).range)).bytes, text);
});

test("a fetched page is what the server says it is, not what its path ends in", () => {
  const html = new TextEncoder().encode("<h1>x</h1>");
  const page = classifyResponse("/app", [["content-type", "text/html; charset=utf-8"]], html);
  assert.equal(page.kind, "html");
  assert.deepEqual(responseNotes({ status: 200 }, page), []);
  assert.match(responseNotes({ status: 404, statusText: "Not Found" }, page)[0], /HTTP 404 Not Found/);
  const json = classifyResponse("/x.html", [["Content-Type", "application/json"]], new TextEncoder().encode("{}"));
  assert.equal(json.kind, "text");
  assert.match(responseNotes({ status: 200, truncated: true }, json).join(), /application\/json.*8 MiB/);
  assert.equal(classifyResponse("/p", [["Content-Type", "image/png"]], html).kind, "image");
  assert.deepEqual([pagePath(""), pagePath("a/b"), pagePath("/c")], ["/", "/a/b", "/c"]);
});
