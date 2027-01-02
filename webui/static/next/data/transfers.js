// The transfers running now, one row each: two at once do not share a bar, and
// one ending does not take the other's away (the old page's beginFileProgress,
// files.js). Kept outside the views, so a transfer survives leaving Files.
import { html } from "../kit/html.js";
import { useSlice } from "../kernel/use_store.js";
import { transferState } from "./slices.js";
import { transferLabel } from "./files_model.js";

let nextId = 1;

// beginTransfer(label) -> {onProgress, end}: what the bridge's file calls take
// as their progress callback, and the removal of the row (in a finally).
export function beginTransfer(label) {
  const id = nextId++;
  const put = (transferred, total) => transferState.set([
    ...transferState.get().filter((t) => t.id !== id), { id, label, transferred, total },
  ].sort((a, b) => a.id - b.id));
  put(0, 0);
  return {
    onProgress: (transferred, total) => put(transferred, total),
    end: () => transferState.set(transferState.get().filter((t) => t.id !== id)),
  };
}

export function TransferList() {
  const rows = useSlice(transferState);
  return rows.map((t) => html`<div key=${t.id} class="data-progress">
    <span>${transferLabel(t)}</span>
    <progress class="data-progress-bar" value=${t.total ? t.transferred : undefined} max=${t.total || undefined} />
  </div>`);
}
