import { locale, t } from "../i18n";

// The texts of the AI consoles, ported from cwclock: what failed, and the request to reproduce.

const pretty = (body) => {
  if (body === undefined || body === null || body === "") return "";
  if (typeof body !== "string") return JSON.stringify(body, null, 2);
  try {
    return JSON.stringify(JSON.parse(body), null, 2);
  } catch {
    return body;
  }
};

const lines = (rows, body) => [...rows.filter(([, v]) => v !== undefined && v !== null && v !== "").map(([k, v]) => `${k}: ${v}`), "", body].join("\n").trim();
const step = (name) => ({ token: t("OIDC token request"), model: t("model request"), save: t("save"), validation: t("validation") })[name] || name;
const none = () => t("none (network error or timeout)");

export const testText = (r) =>
  lines([[t("HTTP code"), r.http_code ?? none()], [t("Endpoint"), r.endpoint], [t("Step"), r.step && step(r.step)], ["Cid", r.cid], [t("Duration"), r.duration_ms !== undefined ? `${r.duration_ms} ms` : ""]], pretty(r.body));

export const errorText = (e, name) => lines([[t("HTTP code"), e.status || none()], [t("Step"), step(name)], ["Cid", e.data?.cid], [t("Message"), e.message]], pretty(e.data));

const quote = (v) => `'${String(v).replace(/'/g, `'\\''`)}'`;
const headers = (r) => Object.entries(r.headers || {}).sort(([a], [b]) => a.localeCompare(b));
const curl = (r) => [`curl -X ${r.method} ${quote(r.url)}`, ...headers(r).map(([k, v]) => `-H ${quote(`${k}: ${v}`)}`), ...(r.body ? [`--data-raw ${quote(r.body)}`] : [])].join(" \\\n  ");
const raw = (r) => [`${r.method} ${r.url}`, ...headers(r).map(([k, v]) => `${k}: ${v}`), "", pretty(r.body)].join("\n");

export const reproduceText = (r, masked) => {
  const request = r.step === "token" || !r.request ? r.token_request : r.request;
  if (!request) return "";
  const out = [];
  if (request === r.token_request) out.push(`# ${t("The OIDC token request failed: here it is.")}`);
  if (request.bearer_expires_at) out.push(`# ${t("The Bearer is in clear and expires on {date}.", { date: new Date(request.bearer_expires_at).toLocaleString(locale) })}`);
  if (masked) out.push(`# ${t("Every key and secret is replaced by *******: put your own values back before running it.")}`);
  else if (Object.values(request.headers || {}).some((v) => /<API key>|<value of /.test(v))) out.push(`# ${t("Replace <API key> and <value of ...> with your own values: they are never shown.")}`);
  return [...out, "", "# curl", curl(request), "", "# Postman", raw(request)].join("\n").trim();
};

/** The console of a question which the provider refused. Nothing for someone else's subscription. */
export const chatText = (e) => {
  const request = e.data?.token_request || e.data?.request;
  if (!request) return "";
  const { http_code, body } = e.data.upstream || {};
  return lines([[t("HTTP code"), http_code ?? none()], [t("Endpoint"), request.url], [t("Step"), step(e.data.token_request ? "token" : "model")], ["Cid", e.data.cid]], pretty(body) || none());
};
