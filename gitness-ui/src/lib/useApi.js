import { useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { apiUrl, getPage } from "./api";

// The last answers, shown while the fresh ones load when coming back to a page.
const cache = new Map();
const remember = (key, value) => {
  cache.delete(key);
  cache.set(key, value);
  if (cache.size > 100) cache.delete(cache.keys().next().value);
};
export const clearCache = () => cache.clear();

/**
 * Reads a route: {data, page, error, loading, reload, setData}. Nothing is read while the path is null.
 * `poll` reads it again every so many milliseconds, as long as the tab is visible.
 * `secret`: the answer is forgotten once the page is left.
 */
export function useApi(path, params, { poll, secret } = {}) {
  const key = path ? apiUrl(path, params) : null;
  const [state, setState] = useState({});
  const [version, setVersion] = useState(0);
  const request = useRef({});
  request.current = { path, params };
  const pending = useRef(null);
  const current = state.key === key ? state : { key, ...(key && cache.get(key)) };

  useEffect(() => {
    if (!key) return undefined;
    const abort = new AbortController();
    pending.current = abort;
    getPage(request.current.path, request.current.params, { signal: abort.signal })
      .then((res) => {
        if (!secret) remember(key, res);
        setState({ key, ...res });
      })
      .catch((error) => {
        if (abort.signal.aborted) return;
        setState((s) => (error.status === 0 && s.key === key && s.data ? s : { key, error }));
      })
      .finally(() => pending.current === abort && (pending.current = null));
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
    (change) =>
      setState((s) => {
        const base = s.key === key ? s : { key, ...cache.get(key) };
        const next = { ...base, data: typeof change === "function" ? change(base.data) : change };
        if (!secret) remember(key, { data: next.data, page: next.page });
        return next;
      }),
    [key, secret],
  );
  return { data: current.data, page: current.page, error: current.error, loading: !!key && current.data === undefined && !current.error, reload, setData };
}

/** Like useApi, for a list whose page is in the address (?page=2). */
export function usePaged(path, params, options) {
  const [query] = useSearchParams();
  return useApi(path, { per_page: 20, ...params, page: query.get("page") || 1 }, options);
}

/** The filters of a list, kept in the address. Changing one goes back to the first page. */
export function useQuery() {
  const [query, setQuery] = useSearchParams();
  const set = useCallback(
    (changes, options) =>
      setQuery(
        (old) => {
          const next = new URLSearchParams(old);
          next.delete("page");
          Object.entries(changes).forEach(([k, v]) => {
            next.delete(k);
            if (Array.isArray(v)) v.forEach((x) => next.append(k, x));
            else if (v !== undefined && v !== null && v !== "") next.set(k, v);
          });
          return next;
        },
        { replace: true, ...options },
      ),
    [setQuery],
  );
  return [query, set];
}
