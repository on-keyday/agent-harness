import "../kernel/testing/classic_env.mjs";
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  PREVIEW_SANDBOX_BASE, PREVIEW_SANDBOX_INTERRUPTING,
  sandboxAttr, classifyPreview, parsePinTarget,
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
