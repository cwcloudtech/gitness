import { useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import type { NavigateOptions } from "react-router-dom";
import { apiUrl, getPage } from "./api";
import type { PageInfo, Params, Problem } from "./api";

interface Answer {
  data: unknown;
  page?: PageInfo;
}
interface State<T> {
  key?: string | null;
  data?: T;
  page?: PageInfo;
  error?: Problem;
}
/** What a route gives, now. */
export interface Loading<T> {
  data: T | undefined;
  page?: PageInfo;
  error?: Problem;
  loading: boolean;
  reload: () => void;
  setData: (change: T | ((data: T | undefined) => T | undefined)) => void;
}
/** A path, or nothing to read. */
export type Path = string | false | null | undefined | 0;
interface ReadOptions {
  poll?: number | false | null;
  secret?: boolean;
}

// The last answers, shown while the fresh ones load when coming back to a page.
const cache = new Map<string, Answer>();
const remember = (key: string, value: Answer) => {
  cache.delete(key);
  cache.set(key, value);
  if (cache.size > 100) cache.delete(cache.keys().next().value!);
};
export const clearCache = () => cache.clear();

/**
 * Reads a route: {data, page, error, loading, reload, setData}. Nothing is read while the path is null.
 * `poll` reads it again every so many milliseconds, as long as the tab is visible.
 * `secret`: the answer is forgotten once the page is left.
 */
export function useApi<T = unknown>(path: Path, params?: Params | null, { poll, secret }: ReadOptions = {}): Loading<T> {
  const key = path ? apiUrl(path, params) : null;
  const [state, setState] = useState<State<T>>({});
  const [version, setVersion] = useState(0);
  const request = useRef({ path, params });
  request.current = { path, params };
  const pending = useRef<AbortController>(null);
  const known = (key ? cache.get(key) : undefined) as State<T> | undefined;
  const current: State<T> = state.key === key ? state : { key, ...known };

  useEffect(() => {
    if (!key) return undefined;
    const abort = new AbortController();
    pending.current = abort;
    getPage<T>(request.current.path as string, request.current.params, { signal: abort.signal })
      .then((res) => {
        if (!secret) remember(key, res);
        setState({ key, ...res });
      })
      .catch((error: Problem) => {
        if (abort.signal.aborted) return;
        setState((s) => (error.status === 0 && s.key === key && s.data ? s : { key, error }));
      })
      .finally(() => {
        if (pending.current === abort) pending.current = null;
      });
    return () => abort.abort();
  }, [key, version, secret]);

  const reload = useCallback(() => setVersion((v) => v + 1), []);
  useEffect(() => {
    if (!key || !poll) return undefined;
    // An answer slower than the interval is waited for: asking again would cancel it for ever.
    const timer = setInterval(() => document.visibilityState === "visible" && !pending.current && reload(), poll);
    return () => clearInterval(timer);
  }, [key, poll, reload]);

  const setData = useCallback(
    (change: T | ((data: T | undefined) => T | undefined)) =>
      setState((s) => {
        const base: State<T> = s.key === key ? s : { key, ...(key ? (cache.get(key) as State<T>) : undefined) };
        const next = { ...base, data: typeof change === "function" ? (change as (data: T | undefined) => T | undefined)(base.data) : change };
        if (!secret && key) remember(key, { data: next.data, page: next.page });
        return next;
      }),
    [key, secret],
  );
  return { data: current.data, page: current.page, error: current.error, loading: !!key && current.data === undefined && !current.error, reload, setData };
}

/** Like useApi, for a list whose page is in the address (?page=2). */
export function usePaged<T = unknown>(path: Path, params?: Params | null, options?: ReadOptions) {
  const [query] = useSearchParams();
  return useApi<T>(path, { per_page: 20, ...params, page: query.get("page") || 1 }, options);
}

type Filter = string | number | boolean | null | undefined;
export type SetQuery = (changes: Record<string, Filter | (string | number)[]>, options?: NavigateOptions) => void;

/** The filters of a list, kept in the address. Changing one goes back to the first page. */
export function useQuery(): [URLSearchParams, SetQuery] {
  const [query, setQuery] = useSearchParams();
  const set = useCallback<SetQuery>(
    (changes, options) =>
      setQuery(
        (old) => {
          const next = new URLSearchParams(old);
          next.delete("page");
          Object.entries(changes).forEach(([k, v]) => {
            next.delete(k);
            if (Array.isArray(v)) v.forEach((x) => next.append(k, String(x)));
            else if (v !== undefined && v !== null && v !== "") next.set(k, String(v));
          });
          return next;
        },
        { replace: true, ...options },
      ),
    [setQuery],
  );
  return [query, set];
}
