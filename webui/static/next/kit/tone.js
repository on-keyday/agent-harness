// badgeTone maps a badge tone or a task status to the tone class kit.css has.
// No Preact import, so kit/tone_test.mjs can check it.
//
// Status colours come from the old page's taskStatusColor (main.js:8489-8498):
// Running green, Detached yellow, Failed red, Succeeded / Cancelled gray,
// anything else blue.

export const TONES = ["neutral", "ok", "warn", "danger", "info", "running", "detached", "failed", "muted", "other"];

const STATUS = {
  Running: "running",
  Detached: "detached",
  Failed: "failed",
  Succeeded: "muted",
  Cancelled: "muted",
};

export function badgeTone(tone) {
  if (TONES.includes(tone)) return tone;
  if (Object.hasOwn(STATUS, tone)) return STATUS[tone];
  return "other";
}
