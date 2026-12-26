import { useState } from "react";
import { t } from "../i18n";
import { MAINTAINER, OWNER, roleName, roleOptions } from "../lib/access";
import { api } from "../lib/api";
import type { Params } from "../lib/api";
import { dateTime, day } from "../lib/format";
import { usePaged } from "../lib/useApi";
import type { AccessToken, With } from "../types";
import { Alert, Badge, Card, Empty, Loaded, Pager, Time } from "./bits";
import { Action, Button, CopyField, Tabs } from "./controls";
import type { Option } from "./controls";
import { Form } from "./form";

/** Only the tokens of a project or of a group have a role. */
export type Token = With<AccessToken, { access_level?: number }>;

export const scopes = (own: boolean, admin?: boolean): Option[] => ([
  ["api", "api", t("Everything through the API, reading and writing, and git over HTTP.")],
  own && ["read_user", "read_user", t("Reads your profile.")],
  ["read_api", "read_api", t("Reads everything through the API.")],
  ["read_repository", "read_repository", t("Clones and pulls over HTTP.")],
  ["write_repository", "write_repository", t("Clones, pulls and pushes over HTTP.")],
  ["read_registry", "read_registry", t("Pulls the container images.")],
  ["write_registry", "write_registry", t("Pushes the container images.")],
  ["create_runner", "create_runner", t("Creates runners.")],
  own && admin && ["admin_backup", "admin_backup", t("Backs up the instance, and nothing else.")],
] satisfies (Option | false | undefined)[]).filter((x) => !!x);

// The tokens gitness makes: the assistant's for one answer, and the one of the AI prompt.
const ofAgent = (x: Token) => x.name.startsWith("ai-agent-");
const reserved = (x: Token) => ofAgent(x) || x.name === "gitness-mcp-prompt";

interface TokensProps {
  path: string;
  createPath?: string;
  revokePath?: string;
  params?: Params;
  level?: number;
  admin?: boolean;
}
interface TokenForm {
  name: string;
  description?: string;
  expires_at?: string;
  access_level?: number | string;
  scopes?: string[];
}

/** Access tokens: mine, the ones of a project or of a group. `level`: my role, for the role of the token. */
export function Tokens({ path, createPath = path, revokePath = path, params, level, admin }: TokensProps) {
  const [state, setState] = useState("active");
  const list = usePaged<Token[]>(path, { ...params, state });
  const [creating, setCreating] = useState(false);
  const [made, setMade] = useState<Token | null>(null);
  const create = async (form: TokenForm) => {
    if (!form.scopes?.length) throw new Error(t("Select at least one scope."));
    setMade(await api.post<Token>(createPath, { ...form, access_level: form.access_level && Number(form.access_level) }));
    setCreating(false);
    list.reload();
  };
  const revoke = async (x: Token) => {
    await api.del(`${revokePath}/${x.id}`);
    list.reload();
  };
  const rotate = async (x: Token) => {
    setMade(await api.post<Token>(`${revokePath}/${x.id}/rotate`, x.expires_at ? { expires_at: x.expires_at } : {}));
    list.reload();
  };
  return (
    <>
      {made && <Alert kind="success"><p>{t("Copy the token now: it isn't shown again.")}</p><CopyField label={made.name} value={made.token} /></Alert>}
      {creating && (
        <Card title={t("Add a new token")}>
          <Form submit={t("Create token")} onSubmit={create} onCancel={() => setCreating(false)} values={{ scopes: [], access_level: level && Math.min(level, MAINTAINER) }}
            fields={[
              { name: "name", label: t("Token name"), required: true, autoFocus: true },
              { name: "description", label: t("Description") },
              { name: "expires_at", label: t("Expiration date"), type: "date", min: new Date(Date.now() + 864e5).toISOString().slice(0, 10), hint: t("Without a date, the token never expires.") },
              !!level && { name: "access_level", label: t("Role"), type: "select", options: roleOptions(Math.min(level, OWNER)) },
              { name: "scopes", label: t("Scopes"), type: "check-list", options: scopes(!level, admin) },
            ]} />
        </Card>
      )}
      <Card title={t("Access tokens")} flush actions={!creating && <Button kind="confirm" small onClick={() => { setCreating(true); setMade(null); }}>{t("Add new token")}</Button>}>
        <Tabs label={t("State")} items={[["active", t("Active")], ["inactive", t("Inactive")]].map(([k, label]) => ({ label, active: state === k, onClick: () => setState(k) }))} />
        <Loaded from={list} empty={<Empty title={t("No token here")} />}>
          {(rows) => (
            <div className="table-scroll"><table className="table">
              <thead><tr><th>{t("Name")}</th><th>{t("Scopes")}</th><th>{t("Created")}</th><th>{t("Last used")}</th><th>{t("Expires")}</th>{level && <th>{t("Role")}</th>}<th /></tr></thead>
              <tbody>
                {rows.map((x) => (
                  <tr key={x.id}>
                    <td><strong>{x.name}</strong>{ofAgent(x) && <> <Badge kind="warning" title={t("Made by the assistant for one answer, and revoked at its end. Revoke it to stop the assistant now.")}>{t("AI agent temporary token")}</Badge></>}{x.description && <p className="muted">{x.description}</p>}</td>
                    <td className="badges">{x.scopes.map((s) => <Badge key={s}>{s}</Badge>)}</td>
                    <td>{day(x.created_at)}</td><td>{x.last_used_at ? <Time at={x.last_used_at} /> : t("Never")}</td><td>{x.ends_at ? dateTime(x.ends_at) : x.expires_at ? day(x.expires_at) : t("Never")}</td>
                    {level && <td>{roleName(x.access_level!)}</td>}
                    <td className="nowrap">{state === "active" && <div className="actions">{!reserved(x) && <Action small confirm={t("The token gets a new value: the old one stops working at once.")} run={() => rotate(x)}>{t("Rotate")}</Action>}<Action small confirm={t("What uses {name} stops working.", { name: x.name })} run={() => revoke(x)}>{t("Revoke")}</Action></div>}</td>
                  </tr>
                ))}
              </tbody>
            </table></div>
          )}
        </Loaded>
        <Pager page={list.page} />
      </Card>
    </>
  );
}
