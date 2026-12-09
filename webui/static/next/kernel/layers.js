// Unit layers (architecture spec §17, A24): where a unit draws what must
// appear over another unit's screen — its dialogs (re-grant, parent, rename,
// action run, Resume…, the runner picker) and its overlays (preview, grid,
// watch). A view is drawn only while it is the route (shell.js ViewHost), and
// next/ makes no DOM by hand, so without this a unit has nowhere to put them.
//
// registerLayer(unit, Component): one layer per unit, called from the unit's
// register() like registerView / provide / contribute. The shell mounts every
// layer, always — whatever the route — in LAYER_UNITS order, next to the
// kit's DialogHost. The Component draws nothing until one of the unit's own
// intents opens something; it keeps that state itself.
//
// Stacking: everything a layer draws over the page is a kit Dialog (a native
// <dialog> opened with showModal), which puts it in the browser's top layer
// in the order it was opened — the newest on top, whatever the DOM order. Esc
// and the browser's back close the newest first (kit/dialog_stack.js).
//
// No Preact import, so node --test can drive it; shell.js draws the layers.

export const LAYER_UNITS = ["tasks", "session", "manage", "data"];

const layers = new Map();
const subs = new Set();

export function registerLayer(unit, Component) {
  if (!LAYER_UNITS.includes(unit)) throw new Error(`layers: ${unit} is not a unit that draws a layer (${LAYER_UNITS.join(", ")})`);
  if (layers.has(unit)) throw new Error(`layers: ${unit} already has its layer — compose its dialogs inside one component`);
  if (typeof Component !== "function") throw new Error(`layers: ${unit}'s layer is not a component`);
  layers.set(unit, Component);
  for (const fn of [...subs]) fn();
}

// getLayers: the registered layers in LAYER_UNITS order.
export function getLayers() {
  return LAYER_UNITS.filter((u) => layers.has(u)).map((u) => ({ unit: u, Component: layers.get(u) }));
}

export function subscribeLayers(fn) {
  subs.add(fn);
  return () => subs.delete(fn);
}
