// Small observable values for this unit's own state — what the overlays have
// open, the chat's transcript, the feed. What other units read goes through
// kernel/store.js slices instead (index.js); these stay inside session/.
import { useEffect, useState } from "preact/hooks";

export function observable(initial) {
  let value = initial;
  const subs = new Set();
  return {
    get: () => value,
    set(v) {
      value = v;
      for (const fn of [...subs]) {
        try { fn(value); } catch (e) { console.error("session state", e); }
      }
    },
    update(fn) { this.set(fn(value)); },
    subscribe(fn) { subs.add(fn); return () => subs.delete(fn); },
  };
}

// useObservable re-renders the component when o changes.
export function useObservable(o) {
  const [v, setV] = useState(o.get());
  useEffect(() => {
    setV(() => o.get());
    return o.subscribe((nv) => setV(() => nv));
  }, [o]);
  return v;
}
