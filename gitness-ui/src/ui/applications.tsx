import { useState } from "react";
import { t } from "../i18n";
import { api } from "../lib/api";
import { day } from "../lib/format";
import { usePaged } from "../lib/useApi";
import type { Application } from "../types";
import { Alert, Badge, Card, Empty, Loaded, Pager } from "./bits";
import { Action, Button, CopyField } from "./controls";
import type { Option } from "./controls";
import { Form } from "./form";
import { scopes } from "./tokens";

/** What each scope lets an application do, for the ones who make it and the ones who accept it. */
export const appScopes = (): Option[] => [
  ["openid", "openid", t("Signs you in with your gitness account (OpenID Connect).")],
  ["profile", "profile", t("Reads your name, your username and your picture.")],
  ["email", "email", t("Reads your e-mail address.")],
  ...scopes(true, false),
];

interface ApplicationsProps {
  path: string;
  instance?: boolean;
  title?: string;
}
interface ApplicationForm {
  name: string;
  redirect_uri: string;
  confidential: boolean;
  trusted: boolean;
  scopes: string[];
}

/** The applications which sign their users in with gitness: mine, a group's, or the instance's (`instance`). */
export function Applications({ path, instance, title = t("Applications") }: ApplicationsProps) {
  const list = usePaged<Application[]>(path);
  const [editing, setEditing] = useState<Partial<Application> | null>(null); // {} for a new one
  const [made, setMade] = useState<Application | null>(null);
  const open = (x: Partial<Application>) => {
    setEditing(x);
    setMade(null);
  };
  const save = async (form: ApplicationForm) => {
    if (!form.scopes.length) throw new Error(t("Select at least one scope."));
    const body = { ...form, scopes: form.scopes.join(" ") };
    if (editing!.id) await api.put(`${path}/${editing!.id}`, body);
    else setMade(await api.post<Application>(path, body));
    setEditing(null);
    list.reload();
  };
  return (
    <>
      {made && (
        <Alert kind="success">
          <p>{t("Copy the secret now: it isn't shown again.")}</p>
          <CopyField label={t("Application ID")} value={made.application_id} />
          <CopyField label={t("Secret")} value={made.secret!} />
        </Alert>
      )}
      {editing && (
        <Card title={editing.id ? editing.application_name : t("Add an application")}>
          <Form key={editing.id} submit={editing.id ? t("Save changes") : t("Add application")} onSubmit={save} onCancel={() => setEditing(null)}
            values={{ name: editing.application_name, redirect_uri: editing.callback_url, confidential: editing.confidential ?? true, trusted: editing.trusted ?? false, scopes: editing.scopes || ["openid", "profile", "email"] }}
            fields={[
              { name: "name", label: t("Name"), required: true, autoFocus: true, maxLength: 255 },
              { name: "redirect_uri", label: t("Return addresses"), type: "textarea", required: true, rows: 3, placeholder: "https://wiki.example.com/oauth/callback", hint: t("One per line. The application's documentation gives them, as redirect URI or callback URL.") },
              { name: "confidential", label: t("The application can keep a secret"), type: "checkbox", hint: t("Uncheck it for an application which runs in the browser, on a phone or on a computer.") },
              instance && { name: "trusted", label: t("Trusted"), type: "checkbox", hint: t("The users aren't asked to accept it.") },
              { name: "scopes", label: t("Scopes"), type: "check-list", options: appScopes() },
            ]} />
        </Card>
      )}
      <Card title={title} flush actions={!editing && <Button kind="confirm" small onClick={() => open({})}>{t("Add an application")}</Button>}>
        <Loaded from={list} empty={<Empty title={t("No application here")}>{t("An application registered here can sign its users in with their gitness account, over OAuth2 or OpenID Connect.")}</Empty>}>
          {(rows) => (
            <ul className="rows">
              {rows.map((x) => (
                <li className="row" key={x.id}>
                  <div className="grow">
                    <div className="row-title"><strong>{x.application_name}</strong>{x.trusted && <Badge kind="success">{t("Trusted")}</Badge>}{!x.confidential && <Badge>{t("Without secret")}</Badge>}{instance && x.owner_type && <Badge>{x.owner_type === "group" ? t("Group") : t("User")}</Badge>}<span className="muted small">{day(x.created_at)}</span></div>
                    <p className="muted mono">{x.callback_url.split("\n").map((u) => <span key={u}>{u}<br /></span>)}{x.scopes.join(" ")}</p>
                    <CopyField label={t("Application ID")} value={x.application_id} />
                  </div>
                  <div className="actions">
                    <Button small onClick={() => open(x)}>{t("Edit")}</Button>
                    <Action small confirm={t("The application gets a new secret: the old one stops working at once.")} run={async () => { setEditing(null); setMade(await api.post<Application>(`${path}/${x.id}/renew-secret`)); }}>{t("Renew the secret")}</Action>
                    <Action small confirm={t("Nobody can sign in to {name} with gitness any more, and its tokens stop working.", { name: x.application_name })} run={async () => { await api.del(`${path}/${x.id}`); list.reload(); }}>{t("Remove")}</Action>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Loaded>
        <Pager page={list.page} />
      </Card>
    </>
  );
}
