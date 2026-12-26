import { locale, t } from "../i18n";
import type { Problem } from "../lib/api";
import type { AIRequest, AITest, With } from "../types";

/** What was sent to a provider. */
export type SentRequest = With<AIRequest, { headers?: Record<string, string> | null; bearer_expires_at?: string }>;
/** The answer of the test of a subscription. */
export type TestResult = With<AITest, { request?: SentRequest | null; token_request?: SentRequest | null }>;
/** The answer of the API when the provider failed. Only the owner of the subscription has the requests. */
export type Refusal = {
  code?: string;
  cid?: string;
  upstream?: { http_code: number | null; body: string };
  request?: SentRequest | null;
  token_request?: SentRequest | null;
};

// The texts of the AI consoles, ported from cwclock: what failed, and the request to reproduce.

const pretty = (body: unknown) => {
  if (body === undefined || body === null || body === "") return "";
  if (typeof body !== "string") return JSON.stringify(body, null, 2);
  try {
    return JSON.stringify(JSON.parse(body), null, 2);
  } catch {
    return body;
  }
};

const lines = (rows: [name: string, value: unknown][], body: string) => [...rows.filter(([, v]) => v !== undefined && v !== null && v !== "").map(([k, v]) => `${k}: ${v}`), "", body].join("\n").trim();
const step = (name: string) => ({ token: t("OIDC token request"), model: t("model request"), save: t("save"), validation: t("validation") } as Record<string, string>)[name] || name;
const none = () => t("none (network error or timeout)");

export const testText = (r: TestResult) =>
  lines([[t("HTTP code"), r.http_code ?? none()], [t("Endpoint"), r.endpoint], [t("Step"), r.step && step(r.step)], ["Cid", r.cid], [t("Duration"), r.duration_ms !== undefined ? `${r.duration_ms} ms` : ""]], pretty(r.body));

export const errorText = (e: Problem, name: string) => lines([[t("HTTP code"), e.status || none()], [t("Step"), step(name)], ["Cid", e.cid], [t("Message"), e.message]], pretty(e.data));

const quote = (v: string) => `'${String(v).replace(/'/g, `'\\''`)}'`;
const headers = (r: SentRequest) => Object.entries(r.headers || {}).sort(([a], [b]) => a.localeCompare(b));
const curl = (r: SentRequest) => [`curl -X ${r.method} ${quote(r.url)}`, ...headers(r).map(([k, v]) => `-H ${quote(`${k}: ${v}`)}`), ...(r.body ? [`--data-raw ${quote(r.body)}`] : [])].join(" \\\n  ");
const raw = (r: SentRequest) => [`${r.method} ${r.url}`, ...headers(r).map(([k, v]) => `${k}: ${v}`), "", pretty(r.body)].join("\n");

export const reproduceText = (r: { step?: string } & Pick<Refusal, "request" | "token_request">, masked?: boolean) => {
  const request = r.step === "token" || !r.request ? r.token_request : r.request;
  if (!request) return "";
  const out: string[] = [];
  if (request === r.token_request) out.push(`# ${t("The OIDC token request failed: here it is.")}`);
  if (request.bearer_expires_at) out.push(`# ${t("The Bearer is in clear and expires on {date}.", { date: new Date(request.bearer_expires_at).toLocaleString(locale) })}`);
  if (masked) out.push(`# ${t("Every key and secret is replaced by *******: put your own values back before running it.")}`);
  else if (Object.values(request.headers || {}).some((v) => /<API key>|<value of /.test(v))) out.push(`# ${t("Replace <API key> and <value of ...> with your own values: they are never shown.")}`);
  return [...out, "", "# curl", curl(request), "", "# Postman", raw(request)].join("\n").trim();
};

/** The console of a question which the provider refused. Nothing for someone else's subscription. */
export const chatText = (e: Problem) => {
  const data = e.data as Refusal | null | undefined;
  const request = data?.token_request || data?.request;
  if (!data || !request) return "";
  const { http_code, body } = data.upstream || {};
  return lines([[t("HTTP code"), http_code ?? none()], [t("Endpoint"), request.url], [t("Step"), step(data.token_request ? "token" : "model")], ["Cid", data.cid]], pretty(body) || none());
};
