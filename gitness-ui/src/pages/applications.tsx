import { useState } from "react";
import { t } from "../i18n";
import { OWNER } from "../lib/access";
import { api } from "../lib/api";
import { day } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged } from "../lib/useApi";
import type { GroupPage } from "../routes";
import type { AuthorizedApplication, SAMLApplication, SAMLServer } from "../types";
import { Applications } from "../ui/applications";
import { Badge, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, CopyField, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import { Denied } from "./settings";

const about = () => t("Other applications can sign their users in with their gitness account, over OAuth2 or OpenID Connect.");

const Issuer = () => <Card title="OpenID Connect"><CopyField label={t("Address of gitness for the applications (issuer)")} value={window.location.origin} /></Card>;

/** The applications I registered, and the ones I accepted. */
export function Mine() {
  usePage([t("Applications"), t("User settings")], { crumbs: [[t("User settings"), "/-/user_settings/profile"], [t("Applications")]] });
  const accepted = useApi<AuthorizedApplication[]>("/v1/user/authorized_applications", { per_page: 100 });
  return (
    <>
      <PageHead title={t("Applications")} sub={about()} />
      <Applications path="/v1/user/applications" title={t("Your applications")} />
      <Card title={t("Applications you accepted")} flush>
        <Loaded from={accepted} lines={2} empty={<Empty title={t("You haven't accepted any application")} />}>
          {(rows) => (
            <ul className="rows">
              {rows.map((x) => (
                <li className="row" key={x.id}>
                  <div className="grow"><div className="row-title"><strong>{x.name}</strong>{x.scopes.map((s) => <Badge key={s}>{s}</Badge>)}</div><p className="muted"><Time at={x.authorized_at} /></p></div>
                  <Action small confirm={t("{name} can't use your account any more, until you accept it again.", { name: x.name })} run={async () => { await api.del(`/v1/user/authorized_applications/${x.id}`); accepted.reload(); }}>{t("Revoke")}</Action>
                </li>
              ))}
            </ul>
          )}
        </Loaded>
      </Card>
      <Issuer />
    </>
  );
}

export function OfGroup({ scope, name, level }: GroupPage) {
  usePage([t("Applications"), name], { crumbs: [[t("Settings")], [t("Applications")]] });
  if (level < OWNER) return <Denied />;
  return <><PageHead title={t("Applications")} sub={about()} /><Applications path={`/v1${scope}/applications`} /><Issuer /></>;
}

export function OfInstance() {
  usePage([t("Applications"), t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [t("Applications")]] });
  const [saml, setSaml] = useState(false);
  return (
    <>
      <PageHead title={t("Applications")} sub={t("Other applications can sign their users in with their gitness account, over OAuth2, OpenID Connect or SAML.")} />
      <Tabs label={t("Protocol")} items={([["OAuth2 / OpenID Connect", false], ["SAML", true]] as [string, boolean][]).map(([label, x]) => ({ label, active: saml === x, onClick: () => setSaml(x) }))} />
      {saml ? <Saml /> : <><Applications path="/applications" instance /><Issuer /></>}
    </>
  );
}

const path = "/v1/admin/saml/applications";

const identifiers = (): [SAMLApplication["name_id"], string, string][] => [
  ["persistent", t("Identifier"), t("The number of the account, which never changes.")],
  ["email", t("Email"), t("Changes with the address of the user.")],
  ["username", t("Username"), t("Changes when the user is renamed.")],
];

interface SamlForm extends Partial<SAMLApplication> {
  from: "" | "metadata";
  metadata?: string;
}

function Saml() {
  const server = useApi<SAMLServer>("/v1/admin/saml");
  const list = usePaged<SAMLApplication[]>(path);
  const [editing, setEditing] = useState<Partial<SAMLApplication> | null>(null);
  const save = async ({ from, metadata, ...form }: SamlForm) => {
    const body = !editing!.id && from === "metadata" ? { name: form.name, metadata } : form;
    await (editing!.id ? api.put(`${path}/${editing!.id}`, body) : api.post(path, body));
    setEditing(null);
    list.reload();
  };
  return (
    <>
      {editing && (
        <Card title={editing.id ? editing.name : t("Add an application")}>
          <Form<SamlForm> key={editing.id} submit={editing.id ? t("Save changes") : t("Add application")} onSubmit={save} onCancel={() => setEditing(null)}
            values={{ from: editing.id ? "" : "metadata", name_id: "persistent", ...editing, certificate: editing.certificate || "" }}
            fields={(form) => [
              { name: "name", label: t("Name"), required: true, autoFocus: true, maxLength: 255 },
              !editing.id && { name: "from", label: t("Description of the application"), type: "radio", options: [["metadata", t("Its metadata"), t("An XML file, which the application gives.")], ["", t("Its addresses")]] },
              ...(form.from === "metadata" ? [{ name: "metadata", label: t("Metadata"), type: "textarea", required: true, rows: 8, spellCheck: false, className: "mono", placeholder: "<EntityDescriptor …" }] : [
                { name: "entity_id", label: t("Entity ID"), required: true, placeholder: "https://wiki.example.com/saml/metadata" },
                { name: "acs_url", label: t("Address which gets the answers (ACS)"), type: "url", required: true, placeholder: "https://wiki.example.com/saml/acs" },
                { name: "name_id", label: t("What identifies a user (NameID)"), type: "radio", options: identifiers() },
                { name: "certificate", label: t("Encryption certificate"), type: "textarea", rows: 5, spellCheck: false, className: "mono", placeholder: "-----BEGIN CERTIFICATE-----", hint: t("Optional: the answers are then encrypted for the application.") },
              ]),
            ]} />
        </Card>
      )}
      <Card title={t("SAML applications")} flush actions={!editing && <Button kind="confirm" small onClick={() => setEditing({})}>{t("Add an application")}</Button>}>
        <Loaded from={list} lines={2} empty={<Empty title={t("No application here")} />}>
          {(rows) => (
            <ul className="rows">
              {rows.map((x) => (
                <li className="row" key={x.id}>
                  <div className="grow">
                    <div className="row-title"><strong>{x.name}</strong><Badge>{identifiers().find(([k]) => k === x.name_id)?.[1]}</Badge>{x.certificate && <Badge kind="success">{t("Encrypted")}</Badge>}</div>
                    <p className="muted mono">{x.entity_id}<br />{x.acs_url}</p>
                  </div>
                  <div className="actions">
                    <Button small onClick={() => setEditing(x)}>{t("Edit")}</Button>
                    <Action small confirm={t("Nobody can sign in to {name} with gitness any more.", { name: x.name })} run={async () => { await api.del(`${path}/${x.id}`); list.reload(); }}>{t("Remove")}</Action>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Loaded>
        <Pager page={list.page} />
      </Card>
      <Card title={t("What to give to the applications")}>
        <Loaded from={server} lines={3}>
          {(x) => (
            <>
              <CopyField label={t("Metadata, and entity ID of gitness")} value={x.metadata_url} />
              <CopyField label={t("Sign-in address (SSO)")} value={x.sso_url} />
              <CopyField label={t("Fingerprint of the certificate (SHA-256)")} value={x.fingerprint} />
              <div className="field"><label htmlFor="saml-certificate">{t("Certificate")}</label><textarea id="saml-certificate" className="mono" readOnly rows={5} value={x.certificate} onFocus={(e) => e.target.select()} /><small>{t("Expires")} {day(x.expires_at)}</small></div>
            </>
          )}
        </Loaded>
      </Card>
    </>
  );
}
