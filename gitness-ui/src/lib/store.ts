import { useSyncExternalStore } from "react";

export interface Store<T> {
  get: () => T;
  set: (next: T | ((value: T) => T)) => void;
  subscribe: (f: () => void) => () => void;
  use: () => T;
}

/** A value shared by the whole page. */
export const store = <T>(value: T): Store<T> => {
  const listeners = new Set<() => void>();
  const s: Store<T> = {
    get: () => value,
    set: (next) => {
      value = typeof next === "function" ? (next as (value: T) => T)(value) : next;
      listeners.forEach((f) => f());
    },
    subscribe: (f) => {
      listeners.add(f);
      return () => void listeners.delete(f);
    },
    use: () => useSyncExternalStore(s.subscribe, s.get),
  };
  return s;
};

/** A value kept in the browser. */
export const stored = <T>(key: string, initial: T) => {
  let first = initial;
  try {
    first = JSON.parse(localStorage.getItem(`gitness.${key}`) ?? "null") ?? initial;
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
