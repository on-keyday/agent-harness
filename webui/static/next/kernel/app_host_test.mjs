// The app's settings entry shows only inside the Android app.
import { test } from "node:test";
import assert from "node:assert/strict";
import { appHost } from "./app_host.js";

test("a browser (no HarnessApp) has no app host", () => {
  assert.equal(appHost({}), null);
});

test("a HarnessApp without openSettings is not an app host", () => {
  assert.equal(appHost({ HarnessApp: {} }), null);
  assert.equal(appHost({ HarnessApp: { openSettings: "x" } }), null);
});

test("inside the app, the host's openSettings is what the menu calls", () => {
  let opened = 0;
  const host = appHost({ HarnessApp: { openSettings: () => { opened += 1; } } });
  assert.ok(host);
  host.openSettings();
  assert.equal(opened, 1);
});
