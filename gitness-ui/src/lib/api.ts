import { t } from "../i18n";

/** An answer other than a success. `status` is 0 when the server can't be reached. `cid` finds the request in the logs. */
export class ApiError extends Error {
  status: number;
  data?: ErrorData | null;
  cid?: string;
  constructor(message: string, status: number, data?: ErrorData | null, cid?: string) {
    super(message);
    this.status = status;
    this.data = data;
    this.cid = cid;
  }
}
type ErrorData = Record<string, unknown>;

/** Why something can't be shown: an ApiError, any other error, or only a status. */
export interface Problem {
  message?: string;
  status?: number;
  data?: ErrorData | null;
  cid?: string;
}

/** The parameters of a request. The empty ones aren't sent. */
export type Params = Record<string, unknown>;
export interface Options {
  headers?: Record<string, string>;
  signal?: AbortSignal;
  /** The other statuses which aren't an error. */
  accept?: number[];
  /** Sent even when the page closes. */
  keepalive?: boolean;
}
/** Where a list is, among its pages. The totals are absent on the huge lists. */
export interface PageInfo {
  page: number;
  total: number | null;
  pages: number | null;
  next: number | null;
  prev: number | null;
}

// GitLab's errors: a text, a list, or {field: [texts]}.
const flatten = (v: unknown): string => {
  if (v == null) return "";
  if (Array.isArray(v)) return v.map(flatten).join(", ");
  if (typeof v === "object") return Object.entries(v).map(([k, x]) => `${k === "base" ? "" : k} ${flatten(x)}`.trim()).join("; ");
  return String(v).replace(/^\d{3} (Bad request - )?/i, "").replace(/\{:(\w+)=>\["(.*?)"\]\}/g, "- $1 $2");
};

/** The address of a route of GitLab's API, or of gitness's own when it starts with /v1/. */
export const apiUrl = (path: string, params?: Params | null) => {
  const query = new URLSearchParams();
  const add = (key: string, value: unknown) => {
    if (value === undefined || value === null || value === "") return;
    if (Array.isArray(value)) value.forEach((x) => query.append(`${key}[]`, x));
    else if (typeof value === "object") Object.entries(value).forEach(([k, x]) => add(`${key}[${k}]`, x));
    else query.append(key, String(value));
  };
  Object.entries(params || {}).forEach(([k, v]) => add(k, v));
  const text = query.toString();
  return (path.startsWith("/v1/") ? path : `/api/v4${path}`) + (text ? `?${text}` : "");
};

let onSignedOut = () => {};
export const whenSignedOut = (f: () => void) => (onSignedOut = f);

const fail = async (res: Response, session: boolean) => {
  const text = await res.text().catch(() => "");
  let data: ErrorData | null = null;
  try {
    data = JSON.parse(text);
  } catch {
    // Not from the API (a proxy's error page).
  }
  let message = flatten(data?.message ?? data?.error) || res.statusText || t("Something went wrong");
  if (res.status >= 500) message = t("Something went wrong on the server");
  // Not for a sign-in which is refused: there is nothing to look for in the logs.
  const signIn = /\/v1\/session(\/mfa)?$/.test(res.url) && res.status < 500;
  const cid = signIn ? "" : res.headers.get("X-Cid") || (data?.cid as string | undefined);
  if (res.status === 401 && session && !res.url.includes("/v1/session")) onSignedOut();
  throw new ApiError(message, res.status, data, cid);
};

let written = 0;
/** How many requests have changed something. */
export const writes = () => written;

export async function send(method: string, url: string, body?: unknown, options: Options = {}) {
  const headers: Record<string, string> = { ...options.headers };
  if (method !== "GET") headers["X-Gitness-Csrf"] = "1";
  if (body !== undefined && !(body instanceof FormData)) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(body);
  }
  let res: Response;
  try {
    res = await fetch(url, { method, headers, body: body as BodyInit | undefined, signal: options.signal, keepalive: options.keepalive, credentials: "same-origin" });
  } catch (e) {
    if (e instanceof Error && e.name === "AbortError") throw e;
    throw new ApiError(t("The server can't be reached"), 0);
  }
  if (!res.ok && !options.accept?.includes(res.status)) await fail(res, !headers["Private-Token"]);
  if (method !== "GET") written++;
  return res;
}

// The caller says what it reads: null is only for the answers without a body.
const json = async <T>(res: Response): Promise<T> => {
  if (res.status === 204) return null as T;
  const text = await res.text();
  try {
    return text ? JSON.parse(text) : (null as T);
  } catch {
    throw new ApiError(t("The server gave an unexpected answer"), res.status);
  }
};

const number = (res: Response, name: string) => {
  const v = res.headers.get(name);
  return v ? Number(v) : null;
};

/** Posts, and waits for the answer among server-sent events: it may take long. */
export const postLong = async <T>(path: string, body: Params, signal?: AbortSignal): Promise<T> => {
  const res = await send("POST", apiUrl(path), { ...body, stream: true }, { signal });
  const text = await res.text().catch((e) => {
    if (signal?.aborted) throw e;
    throw new ApiError(t("The server can't be reached"), 0);
  });
  const event = text.split("\n").findLast((line) => line.startsWith("data: "));
  if (!event) throw new ApiError(t("The server gave an unexpected answer"), res.status);
  const data = JSON.parse(event.slice(6)) as ErrorData;
  if (data.type !== "error") return data as T;
  const status = Number(data.status);
  throw new ApiError(status >= 500 ? t("Something went wrong on the server") : flatten(data.message ?? data.error), status, data, data.cid as string | undefined);
};

/** The requests, with the session, or with the access token which is given. */
export const clientOf = (token?: () => Promise<string>) => {
  const call = async (method: string, url: string, body?: unknown, options: Options = {}) =>
    send(method, url, body, token ? { ...options, headers: { ...options.headers, "Private-Token": await token() } } : options);
  const page = async <T>(path: string, params?: Params | null, options?: Options): Promise<{ data: T; page: PageInfo }> => {
    const res = await call("GET", apiUrl(path, params), undefined, options);
    const data = await json<T>(res);
    return { data, page: { page: number(res, "X-Page") || 1, total: number(res, "X-Total"), pages: number(res, "X-Total-Pages"), next: number(res, "X-Next-Page"), prev: number(res, "X-Prev-Page") } };
  };
  return {
    get: async <T = unknown>(path: string, params?: Params | null, options?: Options) => json<T>(await call("GET", apiUrl(path, params), undefined, options)),
    text: async (path: string, params?: Params | null, options?: Options) => (await call("GET", apiUrl(path, params), undefined, options)).text(),
    post: async <T = unknown>(path: string, body?: unknown) => json<T>(await call("POST", apiUrl(path), body)),
    put: async <T = unknown>(path: string, body?: unknown) => json<T>(await call("PUT", apiUrl(path), body)),
    patch: async <T = unknown>(path: string, body?: unknown) => json<T>(await call("PATCH", apiUrl(path), body)),
    del: async <T = unknown>(path: string, body?: unknown, options?: Options) => json<T>(await call("DELETE", apiUrl(path), body, options)),
    /** A list with GitLab's pagination headers. The totals are absent on the huge lists. */
    page,
    /** Every page of a list, for the short lists which feed a menu (labels, members). */
    all: async <T>(path: string, params?: Params | null, max = 10) => {
      const out: T[] = [];
      for (let next: number | null = 1; next && next <= max; ) {
        const res: { data: T[]; page: PageInfo } = await page<T[]>(path, { per_page: 100, ...params, page: next });
        out.push(...res.data);
        next = res.page.next;
      }
      return out;
    },
  };
};
export type Client = ReturnType<typeof clientOf>;

export const api = clientOf();
export const { page: getPage, all: getAll } = api;

export const enc = encodeURIComponent;
