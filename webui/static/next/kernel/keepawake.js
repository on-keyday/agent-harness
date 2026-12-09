// Keep the phone's screen on (ported from the old page's main.js:46-168;
// architecture spec §8 item 4).
//
// Two tiers. The Screen Wake Lock API needs a secure context, which the
// plain-http deployment is not, so the fallback is a looping <video> with a
// SILENT AUDIO TRACK played UNMUTED (keepawake.webm / .mp4). Blink's
// VideoWakeLock (core/html/media/video_wake_lock.cc) takes the screen lock for
// a hidden video only through its has_audio branch — HasAudio() &&
// EffectiveMediaVolume() > 0. A muted video falls to the size/visibility
// branch (>20% of the viewport AND >=75% on screen), which a 1px element never
// meets: muting it leaves the toggle lit while the phone still sleeps.
//
// The <video> is drawn by the shell (KeepAwakeVideo in shell.js), not created
// here: next/ makes no DOM by hand. attachVideo hands it over and sets the
// properties that matter (volume 1, not muted), which keepawake_test.mjs checks.

export const VIDEO_STYLE = "position:fixed;left:0;bottom:0;width:1px;height:1px;opacity:0;pointer-events:none;";
export const VIDEO_SOURCES = [
  { src: "/static/keepawake.webm", type: "video/webm" },
  { src: "/static/keepawake.mp4", type: "video/mp4" },
];

// createKeepAwake: prefs is prefFor("kernel"); nav / doc are navigator /
// document; onState(state) gets {want, engaged} after every change.
export function createKeepAwake({ prefs, nav, doc, onState = () => {} }) {
  let want = prefs.get("keepAwake", "off") === "on";
  let lock = null;
  let video = null;
  let engaged = false;
  const hasWakeLock = () => !!(nav.wakeLock && typeof nav.wakeLock.request === "function");
  const reflect = () => onState({ want, engaged });

  function attachVideo(el) {
    video = el;
    if (!el) return;
    el.muted = false;   // NOT muted: see the comment at the top
    el.volume = 1;
  }

  async function engage() {
    if (engaged) return true;
    if (hasWakeLock()) {
      try {
        lock = await nav.wakeLock.request("screen");
        lock.addEventListener("release", () => { lock = null; engaged = false; reflect(); });
        engaged = true;
        reflect();
        return true;
      } catch (_) { /* fall through to the video */ }
    }
    if (!video) return false;
    try {
      await video.play();
      engaged = true;
      reflect();
      return true;
    } catch (_) {
      return false; // autoplay refused: needs a fresh gesture
    }
  }

  function disengage() {
    engaged = false;
    if (lock) { lock.release().catch(() => {}); lock = null; }
    if (video) video.pause();
    reflect();
  }

  // turnOn answers false when it could not engage (autoplay needs a gesture);
  // want stays on so the next tap retries.
  async function turnOn() {
    want = true;
    prefs.set("keepAwake", "on");
    reflect();
    return engage();
  }

  function turnOff() {
    want = false;
    prefs.set("keepAwake", "off");
    disengage();
  }

  // start: re-engage on return to visible; honour a remembered "on" — the
  // video path needs a gesture, so failing that, engage on the first tap.
  function start() {
    doc.addEventListener("visibilitychange", () => {
      if (doc.visibilityState !== "visible" || !want) return;
      if (!engaged) engage();
      else if (video) video.play().catch(() => {});
    });
    reflect();
    if (want) {
      engage().then((ok) => {
        if (ok) return;
        doc.addEventListener("pointerdown", () => { if (want && !engaged) engage(); }, { once: true });
      });
    }
  }

  return {
    attachVideo, start, turnOn, turnOff,
    toggle: () => (want ? (turnOff(), Promise.resolve(true)) : turnOn()),
    state: () => ({ want, engaged }),
  };
}
