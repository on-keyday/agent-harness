// Keep-awake (architecture spec §8 item 4): the fallback video must play
// UNMUTED at volume 1 — a muted one leaves the toggle lit while the phone
// still sleeps (Blink's VideoWakeLock has_audio branch).
import { test } from "node:test";
import assert from "node:assert/strict";
import { createKeepAwake, VIDEO_STYLE, VIDEO_SOURCES } from "./keepawake.js";

function prefsStub(initial = {}) {
  const m = new Map(Object.entries(initial));
  return { get: (k, d) => (m.has(k) ? m.get(k) : d), set: (k, v) => m.set(k, v), m };
}
const doc = { visibilityState: "visible", addEventListener: () => {} };

test("attachVideo makes the video unmuted at volume 1", () => {
  const ka = createKeepAwake({ prefs: prefsStub(), nav: {}, doc });
  const video = { muted: true, volume: 0 };
  ka.attachVideo(video);
  assert.equal(video.muted, false);
  assert.equal(video.volume, 1);
});

test("the video is drawn on screen (not display:none) with audio-bearing sources", () => {
  assert.ok(!/display\s*:\s*none/.test(VIDEO_STYLE));
  assert.deepEqual(VIDEO_SOURCES.map((s) => s.src), ["/static/keepawake.webm", "/static/keepawake.mp4"]);
});

test("without the Wake Lock API, turning on plays the video and remembers the choice", async () => {
  const prefs = prefsStub();
  const states = [];
  const ka = createKeepAwake({ prefs, nav: {}, doc, onState: (s) => states.push(s) });
  let played = 0;
  ka.attachVideo({ muted: false, volume: 1, play: async () => { played++; }, pause() {} });
  assert.equal(await ka.turnOn(), true);
  assert.equal(played, 1);
  assert.equal(prefs.m.get("keepAwake"), "on");
  assert.deepEqual(states.at(-1), { want: true, engaged: true });
  ka.turnOff();
  assert.equal(prefs.m.get("keepAwake"), "off");
  assert.deepEqual(ka.state(), { want: false, engaged: false });
});

test("a refused autoplay leaves the wish on and reports not engaged", async () => {
  const ka = createKeepAwake({ prefs: prefsStub(), nav: {}, doc });
  ka.attachVideo({ play: async () => { throw new Error("NotAllowedError"); }, pause() {} });
  assert.equal(await ka.turnOn(), false);
  assert.deepEqual(ka.state(), { want: true, engaged: false });
});
