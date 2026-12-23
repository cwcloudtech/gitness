import { t } from "../i18n";

/** An answer other than a success. `status` is 0 when the server can't be reached. `cid` finds the request in the logs. */
export class ApiError extends Error {
  constructor(message, status, data, cid) {
    super(message);
    this.status = status;
    this.data = data;
    this.cid = cid;
  }
}

// GitLab's errors: a text, a list, or {field: [texts]}.
const flatten = (v) => {
  if (v == null) return "";
  if (Array.isArray(v)) return v.map(flatten).join(", ");
  if (typeof v === "object") return Object.entries(v).map(([k, x]) => `${k === "base" ? "" : k} ${flatten(x)}`.trim()).join("; ");
  return String(v).replace(/^\d{3} (Bad request - )?/i, "").replace(/\{:(\w+)=>\["(.*?)"\]\}/g, "- $1 $2");
};

/** The address of a route of GitLab's API, or of gitness's own when it starts with /v1/. */
export const apiUrl = (path, params) => {
  const query = new URLSearchParams();
  const add = (key, value) => {
    if (value === undefined || value === null || value === "") return;
    if (Array.isArray(value)) value.forEach((x) => query.append(`${key}[]`, x));
    else if (typeof value === "object") Object.entries(value).forEach(([k, x]) => add(`${key}[${k}]`, x));
    else query.append(key, value);
  };
  Object.entries(params || {}).forEach(([k, v]) => add(k, v));
  const text = query.toString();
  return (path.startsWith("/v1/") ? path : `/api/v4${path}`) + (text ? `?${text}` : "");
};

let onSignedOut = () => {};
export const whenSignedOut = (f) => (onSignedOut = f);

const fail = async (res) => {
  const text = await res.text().catch(() => "");
  let data = null;
  try {
    data = JSON.parse(text);
  } catch {
    // Not from the API (a proxy's error page).
  }
  let message = flatten(data?.message ?? data?.error) || res.statusText || t("Something went wrong");
  if (res.status >= 500) message = t("Something went wrong on the server");
  // Not for a sign-in which is refused: there is nothing to look for in the logs.
  const signIn = /\/v1\/session(\/mfa)?$/.test(res.url) && res.status < 500;
  const cid = signIn ? "" : res.headers.get("X-Cid") || data?.cid;
  if (res.status === 401 && !res.url.includes("/v1/session")) onSignedOut();
  throw new ApiError(message, res.status, data, cid);
};

let written = 0;
/** How many requests have changed something. */
export const writes = () => written;

export async function send(method, url, body, options = {}) {
  const headers = { ...options.headers };
  if (method !== "GET") headers["X-Gitness-Csrf"] = "1";
  if (body !== undefined && !(body instanceof FormData)) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(url, { method, headers, body, signal: options.signal, credentials: "same-origin" });
  } catch (e) {
    if (e.name === "AbortError") throw e;
    throw new ApiError(t("The server can't be reached"), 0);
  }
  if (!res.ok && !options.accept?.includes(res.status)) await fail(res);
  if (method !== "GET") written++;
  return res;
}

const json = async (res) => {
  if (res.status === 204) return null;
  const text = await res.text();
  try {
    return text ? JSON.parse(text) : null;
  } catch {
    throw new ApiError(t("The server gave an unexpected answer"), res.status);
  }
};

const number = (res, name) => {
  const v = res.headers.get(name);
  return v ? Number(v) : null;
};

/** A list with GitLab's pagination headers. The totals are absent on the huge lists. */
export const getPage = async (path, params, options) => {
  const res = await send("GET", apiUrl(path, params), undefined, options);
  const data = await json(res);
  return { data, page: { page: number(res, "X-Page") || 1, total: number(res, "X-Total"), pages: number(res, "X-Total-Pages"), next: number(res, "X-Next-Page"), prev: number(res, "X-Prev-Page") } };
};

export const api = {
  get: async (path, params, options) => json(await send("GET", apiUrl(path, params), undefined, options)),
  text: async (path, params, options) => (await send("GET", apiUrl(path, params), undefined, options)).text(),
  post: async (path, body) => json(await send("POST", apiUrl(path), body)),
  put: async (path, body) => json(await send("PUT", apiUrl(path), body)),
  patch: async (path, body) => json(await send("PATCH", apiUrl(path), body)),
  del: async (path, body) => json(await send("DELETE", apiUrl(path), body)),
};

/** Every page of a list, for the short lists which feed a menu (labels, members). */
export const getAll = async (path, params, max = 10) => {
  const out = [];
  for (let page = 1; page && page <= max; ) {
    const res = await getPage(path, { per_page: 100, ...params, page });
    out.push(...res.data);
    page = res.page.next;
  }
  return out;
};

export const enc = encodeURIComponent;
