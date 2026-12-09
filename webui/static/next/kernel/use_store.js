// Preact hooks over kernel/store.js.
import { useEffect, useRef, useState } from "preact/hooks";
import { getState, subscribe } from "./store.js";

// useStore re-renders its component only when selector's answer changes.
export function useStore(selector, equal = Object.is) {
  const [value, setValue] = useState(() => selector(getState()));
  const latest = useRef(null);
  latest.current = { selector, equal, value };
  useEffect(() => {
    const check = (s) => {
      const { selector: sel, equal: eq, value: v } = latest.current;
      const next = sel(s);
      if (!eq(next, v)) setValue(() => next);
    };
    const off = subscribe(check);
    check(getState()); // a write between render and this effect
    return off;
  }, []);
  return value;
}

// useSlice reads a slice made by defineSlice.
export function useSlice(slice) {
  return useStore((s) => s.slices[slice.id]);
}
