import { useRef, useState } from "react";
import { FiEdit2, FiExternalLink, FiShare2, FiStar, FiTrash2 } from "react-icons/fi";
import { t } from "../i18n";
import { api } from "../lib/api";
import type { Problem } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { AIConnection, AIProvider, AIShare, Group, With } from "../types";
import { errorText, reproduceText, testText } from "../ui/ai";
import type { TestResult } from "../ui/ai";
import { Alert, Avatar, Badge, Card, Empty, Loaded, PageHead } from "../ui/bits";
import { Console } from "../ui/Console";
import { Action, Button, Dropdown, MenuItem, Modal } from "../ui/controls";
import { Form } from "../ui/form";
import type { FormField } from "../ui/form";
import { Picker, UserPicker } from "../ui/pickers";
import { attempt, toast } from "../ui/toast";

type Named = { id: number; name: string };
/** A subscription. One shared by someone else only has its name, its provider, its model and its owner. */
type Connection = Pick<AIConnection, "id" | "name" | "provider" | "model" | "shared" | "code_harness"> & Partial<With<AIConnection, {
  owner: (Named & { username: string }) | null;
  oidc: { standard: string; token_url?: string; client_id?: string; key_id?: string; scopes?: string; credentials_kind?: string } | null;
  litellm: { standard: string } | null;
  headers: { name: string; has_value: boolean }[];
}>>;
type Share = With<AIShare, { user: (Named & { username: string }) | null; group: (Named & { full_path: string }) | null }>;

interface ConnectionForm {
  provider: string;
  name: string;
  token: string;
  model: string;
  base_url: string;
  credentials: string;
  p12_password: string;
  max_tokens: number | string;
  standard: string;
  token_url: string;
  client_id: string;
  key_id: string;
  scopes: string;
  headers: string;
  code_harness: boolean;
}

const OIDC = "litellm-oidc-pkjwt";
const GATEWAY = "litellm";

export const CwcloudLink = () => <Button icon={FiExternalLink} href="https://console.cwcloud.tech/signup" target="_blank" rel="noopener noreferrer">{t("Create a CWCloud account")}</Button>;

const decode = (value: string) => {
  const compact = value.replace(/\s+/g, "");
  if (!/^[A-Za-z0-9+/]+=*$/.test(compact)) return null;
  const bare = compact.replace(/=+$/, "");
  try {
    return atob(bare + "=".repeat((4 - (bare.length % 4)) % 4));
  } catch {
    return null;
  }
};
const isJson = (v: string) => {
  try {
    return v.startsWith("{") && typeof JSON.parse(v) === "object";
  } catch {
    return false;
  }
};

/** What the pasted credentials are: a JSON, a PEM key or a P12 (maybe twice in Base64). The API checks for real. */
const kindOf = (raw?: string) => {
  const value = (raw || "").trim();
  if (!value) return "";
  const text = decode(value);
  if (isJson(value) || isJson(text?.trim() || "")) return "json";
  if (`${value}${text}`.includes("-----BEGIN ")) return "pem";
  return text?.charCodeAt(0) === 0x30 || (text && decode(text)?.charCodeAt(0) === 0x30) ? "p12" : "invalid";
};
const kindText = (kind: string) => ({ json: t("credentials JSON"), p12: t("P12 certificate (base64)"), pem: t("PEM private key") } as Record<string, string>)[kind];

/** "X-Tenant: acme", one per line. A stored value isn't shown: a name alone keeps it. */
const readHeaders = (text: string) =>
  text.split("\n").map((l) => l.trim()).filter(Boolean).map((l) => {
    const at = l.indexOf(":");
    return at < 0 ? { name: l } : { name: l.slice(0, at).trim(), value: l.slice(at + 1).trim() };
  });

const randomSuffix = () => Array.from(crypto.getRandomValues(new Uint8Array(4)), (b) => b.toString(16).padStart(2, "0")).join("");

interface EditorProps {
  /** Empty for a new one. */
  connection: Partial<Connection>;
  providers: AIProvider[];
  onClose: () => void;
  done: () => void;
}

function Editor({ connection: c, providers, onClose, done }: EditorProps) {
  const suffix = useState(randomSuffix)[0];
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const [reproduce, setReproduce] = useState("");
  const provider = (form: Pick<ConnectionForm, "provider">) => providers.find((p) => p.name === form.provider);
  const body = ({ standard, token_url, client_id, key_id, scopes, headers, max_tokens, ...form }: ConnectionForm) => {
    const model = form.model || provider(form)?.default_model;
    return {
      ...form, name: form.name || (model ? `${model}-${suffix}` : ""), max_tokens: Number(max_tokens) || 0, headers: readHeaders(headers),
      ...(form.provider === OIDC && { token: undefined, oidc: { standard, token_url, client_id, key_id, scopes } }),
      ...(form.provider === GATEWAY && { litellm: { standard } }),
    };
  };
  const clear = () => {
    setFailure("");
    setReproduce("");
  };
  const save = async (form: ConnectionForm) => {
    clear();
    try {
      await (c.id ? api.put(`/v1/ai/connections/${c.id}`, body(form)) : api.post("/v1/ai/connections", body(form)));
    } catch (e) {
      setFailure(errorText(e as Problem, "save"));
      throw e;
    }
    done();
  };
  const test = async (form: ConnectionForm) => {
    clear();
    setBusy(true);
    try {
      const res = await api.post<TestResult>("/v1/ai/connections/test", { ...body(form), ...(c.id && { connection_id: c.id }) });
      setReproduce(reproduceText(res));
      if (res.ok) toast.ok(t("Connection OK (HTTP {code}, {duration} ms)", { code: res.http_code ?? "-", duration: res.duration_ms ?? 0 }));
      else {
        setFailure(testText(res));
        toast.error(t("The connection test failed: see the troubleshooting console."));
      }
    } catch (e) {
      setFailure(errorText(e as Problem, "validation"));
      toast.error(e);
    }
    setBusy(false);
  };
  const fields = (form: ConnectionForm): (FormField<ConnectionForm> | false)[] => {
    const p = provider(form);
    const oidc = form.provider === OIDC;
    const gateway = oidc || form.provider === GATEWAY;
    const kind = kindOf(form.credentials);
    const model = form.model || p?.default_model;
    const optional = t("Optional if the credentials JSON has it");
    return [
      { name: "provider", label: t("Provider"), type: "select", required: true, options: [["", t("Pick a provider")], ...providers.map((x): [string, string] => [x.name, x.label])] },
      { name: "name", label: t("Name"), placeholder: model ? `${model}-${suffix}` : t("e.g. My OpenAI key"), maxLength: 100 },
      !oidc && { name: "token", label: form.provider === GATEWAY ? t("API key (optional)") : t("API key"), type: "password", autoComplete: "off", required: !gateway && !c.has_token, placeholder: c.has_token ? t("Leave blank to keep the stored key") : p?.key_hint, hint: form.provider === GATEWAY && t('Sent as "Authorization: Bearer". Leave empty when the gateway needs none.') },
      { name: "model", label: t("Model"), required: gateway, placeholder: p?.default_model || t("The name of the model on the gateway"), children: (props) => <div className="joined"><input {...props} />{!!p?.models?.length && <Dropdown align="right" title={t("Model")} panelClass="panel-select">{p.models.map((m) => <MenuItem key={m} active={props.value === m} onClick={() => props.onChange({ target: { value: m } })}>{m}</MenuItem>)}</Dropdown>}</div> },
      { name: "base_url", label: t("Base URL"), type: "url", required: gateway, placeholder: p?.default_url || "https://" },
      oidc && { name: "credentials", label: t("Credentials"), type: "textarea", required: !c.has_credentials, className: "mono", autoComplete: "off", spellCheck: false, placeholder: c.has_credentials ? t("Leave blank to keep the stored credentials") : t("Paste a credentials JSON or a P12 certificate in base64"),
        hint: kind === "invalid" ? t("Not recognized: expected a credentials JSON or a P12 certificate in base64") : kind ? t("Detected: {kind}", { kind: kindText(kind) }) : c.oidc?.credentials_kind ? t("Stored: {kind}", { kind: kindText(c.oidc.credentials_kind) || c.oidc.credentials_kind }) : t("The format is detected automatically.") },
      gateway && { name: "standard", label: t("API standard"), type: "select", options: [["openai", "OpenAI"], ["anthropic", "Anthropic"]] },
      oidc && { name: "token_url", label: t("Token URL (optional)"), type: "url", hint: t("Leave empty to send the signed JWT directly as Bearer.") },
      oidc && { name: "client_id", label: "Client ID", placeholder: optional },
      oidc && { name: "key_id", label: "Key ID", placeholder: optional },
      oidc && { name: "p12_password", label: t("P12 password"), type: "password", autoComplete: "new-password", placeholder: c.has_p12_password ? t("Leave blank to keep the stored key") : optional },
      oidc && { name: "scopes", label: t("Scopes"), placeholder: t("Optional, separated by spaces or commas") },
      { name: "code_harness", label: t("Code harness"), type: "switch", hint: t("A coding agent answers behind this subscription, such as Claude Code behind an external adapter of CWCloud. In the pages of a project, the assistant hands it your questions, the skills of the project and a temporary token with your rights, which the agent revokes when its work is done.") },
      { name: "max_tokens", label: t("Max tokens"), type: "number", min: 1, placeholder: "4096" },
      { name: "headers", label: t("Extra headers"), type: "textarea", rows: 2, className: "mono", placeholder: "X-Tenant: acme", hint: t("One per line, sent with every request to the model. The values are never shown again: a name alone keeps the stored one.") },
    ];
  };
  const draft = useRef({} as ConnectionForm);
  return (
    <Modal wide title={c.id ? t("Edit subscription") : t("Add subscription")} onClose={onClose}>
      <Form submit={c.id ? t("Save changes") : t("Add subscription")} onCancel={onClose} onSubmit={save}
        values={{
          provider: c.provider || "", name: c.name || "", token: "", model: c.model || "", base_url: c.base_url || "", credentials: "", p12_password: "", max_tokens: c.max_tokens || "", code_harness: !!c.code_harness, standard: c.oidc?.standard || c.litellm?.standard || "openai",
          token_url: c.oidc?.token_url || "", client_id: c.oidc?.client_id || "", key_id: c.oidc?.key_id || "", scopes: c.oidc?.scopes || "", headers: (c.headers || []).map((h) => h.name).join("\n"),
        }}
        fields={(form) => {
          draft.current = form;
          return fields(form);
        }}>
        <Button busy={busy} onClick={() => test(draft.current)}>{busy ? t("Testing…") : t("Test the connection")}</Button>
        <Console title={t("Troubleshooting console")} text={failure} />
        <Console title={t("Request to reproduce")} text={reproduce} />
      </Form>
    </Modal>
  );
}

function Shares({ connection, onClose }: { connection: Connection; onClose: () => void }) {
  const path = `/v1/ai/connections/${connection.id}/shares`;
  const list = useApi<Share[]>(path);
  const add = (body: { username: string } | { group_id: string }) => attempt(async () => list.setData(await api.post<Share[]>(path, body)));
  return (
    <Modal title={t("Share subscription")} onClose={onClose}>
      <p>{t("The people and the groups you share this with can ask the assistant through your key, but can't see or edit it.")}</p>
      <div className="actions"><UserPicker label={t("Add a user")} onPick={(u) => add({ username: u.username })} /><Picker label={t("Add a group")} path="/groups" params={{ min_access_level: 10 }} render={(g: Group) => g.full_path} onPick={(g) => add({ group_id: String(g.id) })} /></div>
      <Loaded from={list} lines={2} empty={<p className="muted">{t("Not shared with anyone yet.")}</p>}>
        {(shares) => <ul className="rows tight">{shares.map((s) => <li className="row" key={s.id}><Avatar of={s.user || s.group} square={!!s.group} /><div className="grow">{(s.user || s.group)!.name} <span className="muted">{s.user ? `@${s.user.username}` : s.group!.full_path}</span></div><Action small run={async () => { await api.del(`${path}/${s.id}`); list.reload(); }}>{t("Remove access")}</Action></li>)}</ul>}
      </Loaded>
    </Modal>
  );
}

export function AiSubscriptions() {
  usePage([t("AI subscriptions"), t("User settings")], { crumbs: [[t("User settings"), "/-/user_settings/profile"], [t("AI subscriptions")]] });
  const providers = useApi<AIProvider[]>("/v1/ai/providers").data || [];
  const list = useApi<Connection[]>("/v1/ai/connections");
  const [editing, setEditing] = useState<Partial<Connection> | null>(null);
  const [sharing, setSharing] = useState<Connection | null>(null);
  const own = (list.data || []).filter((c) => !c.shared);
  // The first one of each kind answers.
  const isFirst = (c: Connection) => list.data!.find((x) => x.code_harness === c.code_harness) === c;
  const first = async (c: Connection) => {
    await api.put("/v1/ai/connections/order", { ids: [c.id, ...own.filter((x) => x.id !== c.id).map((x) => x.id)] });
    list.reload();
  };
  const add = <Button kind="confirm" onClick={() => setEditing({})}>{t("Add subscription")}</Button>;
  return (
    <>
      <PageHead title={t("AI subscriptions")} sub={t("Connect your own AI provider key to use the assistant, and share it with other users or whole groups if you like.")}><CwcloudLink />{add}</PageHead>
      <Card flush>
        <Loaded from={list} lines={3} empty={<Empty title={t("No subscriptions yet")} action={add}>{t("Add one to use the assistant.")}</Empty>}>
          {(rows) => (
            <ul className="rows">
              {rows.map((c) => (
                <li className="row" key={c.id}>
                  <div className="grow"><div className="row-title"><strong>{c.name || c.provider}</strong>{isFirst(c) && !(c.code_harness && c.shared) && <Badge kind="info">{t("Default")}</Badge>}{c.code_harness && <Badge kind="success">{t("Code harness")}</Badge>}{c.shared && <Badge>{t("Shared by {name}", { name: c.owner?.name ?? "" })}</Badge>}</div><p className="muted">{c.provider}{c.model && ` · ${c.model}`}</p></div>
                  {!c.shared && <div className="actions">{!isFirst(c) && <Action small icon={FiStar} title={t("Set as default")} aria-label={t("Set as default")} run={() => first(c)} />}<Button small icon={FiShare2} title={t("Share")} aria-label={t("Share {name}", { name: c.name })} onClick={() => setSharing(c)} /><Button small icon={FiEdit2} title={t("Edit")} aria-label={t("Edit {name}", { name: c.name })} onClick={() => setEditing(c)} />
                    <Action small icon={FiTrash2} title={t("Delete subscription")} aria-label={t("Delete {name}", { name: c.name })} confirm={t("Anyone {name} was shared with loses the access.", { name: c.name })} confirmLabel={t("Delete subscription")} run={async () => { await api.del(`/v1/ai/connections/${c.id}`); list.reload(); }} /></div>}
                </li>
              ))}
            </ul>
          )}
        </Loaded>
      </Card>
      <Alert>{t("The keys are encrypted, and never shown again.")}</Alert>
      {editing && <Editor connection={editing} providers={providers} onClose={() => setEditing(null)} done={() => { setEditing(null); list.reload(); }} />}
      {sharing && <Shares connection={sharing} onClose={() => setSharing(null)} />}
    </>
  );
}
