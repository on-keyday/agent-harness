// SessionLayers: the overlays and dialogs this unit opens over whatever screen
// is showing — the preview and the grid (overlays), the watch menu and the
// runner picker (dialogs). They are opened through intents from other units'
// screens too, so they must be drawn while ANY screen is up.
//
// Until the kernel's layers API lands (requested; parent's answer 2026-12-09),
// this unit draws SessionLayers inside its own screens only (terminal, notify,
// records). Opening one while none of those is mounted says so in a notice
// instead of silently doing nothing.
import { useEffect } from "preact/hooks";
import { html } from "../kit/html.js";
import { pushNotice } from "../kit/notice.js";
import { PreviewOverlay, GridOverlay } from "./pane.js";
import { WatchDialog } from "./watch.js";
import { RunnerPicker } from "./picker.js";

let mounted = 0;

// layersShown answers whether a SessionLayers is on screen; when none is, it
// says so (what names the thing that could not open).
export function layersShown(what) {
  if (mounted > 0) return true;
  pushNotice({ level: "warn", text: `${what} は、この画面ではまだ開けません(kernel の layers 待ち)。通知・端末・記録の画面からは開けます。` });
  return false;
}

export function SessionLayers() {
  useEffect(() => { mounted += 1; return () => { mounted -= 1; }; }, []);
  return html`<${PreviewOverlay} /><${GridOverlay} /><${WatchDialog} /><${RunnerPicker} />`;
}
