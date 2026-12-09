// SessionLayers: this unit's layer (kernel/layers.js, architecture spec A24) —
// the overlays and dialogs it opens over whatever screen is showing: the
// preview and the grid (overlays), the watch menu and the runner picker
// (dialogs). Other units open them through intents, from their own screens;
// the shell mounts this layer always, whatever the route. Each is a kit
// Dialog, so they stack in the order opened and Esc / back close the newest.
import { html } from "../kit/html.js";
import { PreviewOverlay, GridOverlay } from "./pane.js";
import { WatchDialog } from "./watch.js";
import { RunnerPicker } from "./picker.js";

export function SessionLayers() {
  return html`<${PreviewOverlay} /><${GridOverlay} /><${WatchDialog} /><${RunnerPicker} />`;
}
