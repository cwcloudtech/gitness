import { useState } from "react";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { loadSession, useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import type { MailProvider, MailSettings, MailTest } from "../types";
import { Alert, Badge, Card, Loaded, PageHead, Time } from "../ui/bits";
import { Action, Button, Modal } from "../ui/controls";
import { Form } from "../ui/form";
import type { FormField } from "../ui/form";
import { toast } from "../ui/toast";

const kept = (p: MailProvider) => p.secret_set && t("Leave blank to keep it.");

interface ProviderForm extends Partial<Pick<MailProvider, "host" | "username" | "security" | "insecure" | "url">> {
  api_key?: string;
  password?: string;
  port?: number | string;
}

const providerFields = (p: MailProvider): FormField<ProviderForm>[] =>
  p.id === "smtp"
    ? [
        { name: "host", label: t("Server"), required: true, placeholder: "smtp.example.com", autoCapitalize: "none" },
        { name: "security", label: t("Protection"), type: "select", options: [["starttls", "STARTTLS"], ["tls", "TLS"], ["none", t("None (local relay only)")]] },
        { name: "port", label: t("Port"), type: "number", min: 1, max: 65535, placeholder: "587", hint: t("Leave blank for the usual one.") },
        { name: "username", label: t("Username"), autoComplete: "off", autoCapitalize: "none", hint: t("Leave blank for a server without a password.") },
        { name: "password", label: t("Password"), type: "password", autoComplete: "new-password", hint: kept(p) },
        { name: "insecure", label: t("Accept a certificate which can't be checked"), type: "checkbox" },
      ]
    : [
        { name: "api_key", label: t("API key"), type: "password", required: !p.secret_set, autoComplete: "new-password", hint: kept(p) },
        { name: "url", label: t("API address"), type: "url", placeholder: p.default_url, hint: t("Leave blank for the usual one.") },
      ];

export function Mail() {
  const title = t("E-mails");
  usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });
  const me = useUser()!;
  const settings = useApi<MailSettings>("/v1/mail");
  const [editing, setEditing] = useState<MailProvider | null>(null);
  const refresh = () => {
    settings.reload();
    loadSession(); // the sign-in page and the notifications depend on it
  };
  const save = async (p: MailProvider, form: ProviderForm) => {
    const { api_key, password, port, ...rest } = form;
    await api.put(`/v1/mail/providers/${p.id}`, { ...rest, ...(p.id === "smtp" && { port: Number(port) || 0 }), ...(api_key && { api_key }), ...(password && { password }) });
    setEditing(null);
    toast.ok(t("Changes successfully saved"));
    refresh();
  };
  return (
    <>
      <PageHead title={title} sub={t("Notifications, confirmation of the addresses and forgotten passwords.")} />
      <Loaded from={settings}>
        {(x) => (
          <>
            {!x.active && <Alert kind="warning">{t("No e-mail is sent: set a provider.")}</Alert>}
            {x.failed > 0 && (
              <Alert kind="danger">
                <p><strong>{tn(x.failed, "{n} e-mail wasn't sent.", "{n} e-mails weren't sent.")}</strong></p>
                <ul>{x.failures.map((f) => <li key={f.failed_at + f.error}>{f.error} (<Time at={f.failed_at} />)</li>)}</ul>
                <div className="actions"><Action small run={async () => { await api.post("/v1/mail/retry"); refresh(); }}>{t("Send them again")}</Action></div>
              </Alert>
            )}
            <Card title={t("Providers")} sub={t("The first one of the list which is set sends the e-mails.")} flush>
              <ul className="rows">
                {x.providers.map((p) => (
                  <li className="row" key={p.id}>
                    <div className="grow">
                      <div className="row-title"><strong>{p.name}</strong>{p.active ? <Badge kind="success">{t("Sends the e-mails")}</Badge> : p.configured && <Badge>{t("Set, not used")}</Badge>}</div>
                      {p.configured && <p className="muted">{p.id === "smtp" ? `${p.host}:${p.port}` : p.url || p.default_url}</p>}
                    </div>
                    <Button small onClick={() => setEditing(p)}>{p.configured ? t("Edit") : t("Set up")}</Button>
                    {p.configured && <Action small confirm={t("{name} and its key are forgotten.", { name: p.name })} done={t("Provider successfully removed")} run={async () => { await api.del(`/v1/mail/providers/${p.id}`); refresh(); }}>{t("Remove")}</Action>}
                  </li>
                ))}
              </ul>
            </Card>
            <Card title={t("Sender")}>
              <Form values={{ from_email: x.from_email, from_name: x.from_name, reply_to: x.reply_to }} onSubmit={async (form) => { await api.put("/v1/mail", form); toast.ok(t("Changes successfully saved")); refresh(); }}
                fields={[
                  { name: "from_email", label: t("Address"), type: "email", placeholder: x.default_from, hint: t("Your provider has to accept this address or its domain.") },
                  { name: "from_name", label: t("Name"), placeholder: "gitness", hint: t("The notifications show the name of who did it instead.") },
                  { name: "reply_to", label: t("Address for the answers"), type: "email" },
                ]} />
            </Card>
            {x.active && (
              <Card title={t("Test")}>
                <Form submit={t("Send a test e-mail")} values={{ to: me.email }} onSubmit={async (form) => { const res = await api.post<MailTest>("/v1/mail/test", form); toast.ok(t("Sent to {address}", { address: res.to })); }}
                  fields={[{ name: "to", label: t("Address"), type: "email", required: true }]} />
              </Card>
            )}
            <Card title={t("Confirmation of the addresses")}>
              {x.signup_role === "external_reporter" ? <p>{t("Each address is confirmed by e-mail before the first sign-in, but for the accounts added by an administrator.")} <Link to="/admin/application_settings/general">{t("Sign-up")}</Link></p> : <Form values={{ mode: x.email_confirmation_setting }} onSubmit={async ({ mode }) => { await api.put("/application/settings", { email_confirmation_setting: mode }); toast.ok(t("Changes successfully saved")); refresh(); }}
                fields={[{ name: "mode", type: "radio", label: t("When someone registers"), options: [
                  ["off", t("No confirmation")],
                  ["soft", t("Within three days"), t("The account works at once, then stops until the address is confirmed.")],
                  ["hard", t("Before the first sign-in")],
                ] }]} />}
            </Card>
          </>
        )}
      </Loaded>
      {editing && (
        <Modal title={editing.name} onClose={() => setEditing(null)}>
          <Form<ProviderForm> fields={providerFields(editing)} onCancel={() => setEditing(null)} onSubmit={(form) => save(editing, form)}
            values={editing.id === "smtp" ? { host: editing.host, port: editing.port || "", username: editing.username, security: editing.security, insecure: editing.insecure } : { url: editing.url }} />
        </Modal>
      )}
    </>
  );
}
