// The one place next/ touches localStorage (architecture spec §4.9).
//
// Keys live under harness.next.<unit>.<key>, apart from the old page's own
// keys (composeTab, taskOrder, harness.mobileMode, ...): both pages run on the
// same origin, and a value written by one changed what the other showed —
// composeTab=issue reopened the old page on the issue tab.
//
// Storage may be absent or throw (a private window, blocked site data). Then
// get answers the default and set is dropped: the setting works for this page
// and is simply not remembered, as lowbandwidth.js already does.

const PREFIX = "harness.next.";

function store() {
  try { return globalThis.localStorage || null; } catch (_) { return null; }
}

export function prefFor(unit) {
  const key = (k) => `${PREFIX}${unit}.${k}`;
  return {
    get(k, dflt) {
      try {
        const s = store();
        const v = s ? s.getItem(key(k)) : null;
        return v === null || v === undefined ? dflt : v;
      } catch (_) { return dflt; }
    },
    set(k, v) {
      try { const s = store(); if (s) s.setItem(key(k), String(v)); } catch (_) { /* not remembered */ }
    },
  };
}

// storageFor adapts a unit's prefs to the getItem / setItem shape the classic
// helpers take (lowBandwidthSetting(storage)), so their own key names land in
// the unit's namespace instead of the old page's.
export function storageFor(unit) {
  const p = prefFor(unit);
  return {
    getItem: (k) => p.get(k, null),
    setItem: (k, v) => p.set(k, v),
  };
}
