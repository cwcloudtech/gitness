import { useSyncExternalStore } from "react";

/** A value shared by the whole page. */
export const store = (value) => {
  const listeners = new Set();
  const s = {
    get: () => value,
    set: (next) => {
      value = typeof next === "function" ? next(value) : next;
      listeners.forEach((f) => f());
    },
    subscribe: (f) => {
      listeners.add(f);
      return () => listeners.delete(f);
    },
    use: () => useSyncExternalStore(s.subscribe, s.get),
  };
  return s;
};

/** A value kept in the browser. */
export const stored = (key, initial) => {
  let first = initial;
  try {
    first = JSON.parse(localStorage.getItem(`gitness.${key}`)) ?? initial;
  } catch {
    // Private mode, or a value of another version.
  }
  const s = store(first);
  s.subscribe(() => {
    try {
      localStorage.setItem(`gitness.${key}`, JSON.stringify(s.get()));
    } catch {
      // Private mode.
    }
  });
  return s;
};
