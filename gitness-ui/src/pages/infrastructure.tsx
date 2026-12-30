import { useState } from "react";
import { t } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { InfrastructureProvider, Infrastructure as Settings } from "../types";
import { Badge, Card, Loaded, PageHead } from "../ui/bits";
import { Action, Button, Modal } from "../ui/controls";
import { Form } from "../ui/form";

const root = "/v1/admin/infrastructure";

interface ProviderForm {
  reuse_mail: boolean;
  url: string;
  api_key?: string;
}

/** What each provider needs of its key. */
const keyHint = (p: InfrastructureProvider) => (p.id === "cwcloud" ? t("The one of an administrator of CWCloud.") : undefined);

/** The infrastructure providers, which create the buckets and the container registries. */
export function Infrastructure() {
  const title = t("Infrastructure");
  usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });
  const settings = useApi<Settings>(root);
  const [editing, setEditing] = useState<InfrastructureProvider | null>(null);
  const save = async (p: InfrastructureProvider, { reuse_mail, url, api_key }: ProviderForm) => {
    settings.setData(await api.put<Settings>(`${root}/providers/${p.id}`, reuse_mail ? { reuse_mail } : { reuse_mail, url, ...(api_key && { api_key }) }));
    setEditing(null);
  };
  return (
    <>
      <PageHead title={title} sub={t("With an infrastructure provider, the owners of the projects and of the groups can have a bucket created for their scion repositories, and a container registry and a bucket for their packages.")} />
      <Loaded from={settings}>
        {(x) => (
          <Card title={t("Providers")} sub={x.providers.length > 1 && t("The first one of the list which is set creates the buckets and the registries.")} flush>
            <ul className="rows">
              {x.providers.map((p) => {
                const known = p.configured || p.reuse_mail; // the e-mail provider which it follows may be gone
                return (
                  <li className="row" key={p.id}>
                    <div className="grow">
                      <div className="row-title"><strong>{p.name}</strong>{p.active ? <Badge kind="success">{t("Enabled")}</Badge> : p.configured ? <Badge>{t("Set, not used")}</Badge> : known && <Badge kind="warning">{t("Not set")}</Badge>}</div>
                      {known && <p className="muted">{p.reuse_mail ? t("Connection of the e-mail provider") : p.url || p.default_url}{p.reuse_mail && p.mail_url && ` · ${p.mail_url}`}</p>}
                    </div>
                    <Button small kind={known ? undefined : "confirm"} onClick={() => setEditing(p)}>{known ? t("Edit") : t("Set up")}</Button>
                    {known && <Action small confirm={t("{name} and its key are forgotten.", { name: p.name })} done={t("Provider successfully removed")} run={async () => settings.setData(await api.del<Settings>(`${root}/providers/${p.id}`))}>{t("Remove")}</Action>}
                  </li>
                );
              })}
            </ul>
          </Card>
        )}
      </Loaded>
      {editing && (
        <Modal title={editing.name} onClose={() => setEditing(null)}>
          <Form<ProviderForm> onCancel={() => setEditing(null)} onSubmit={(form) => save(editing, form)} values={{ reuse_mail: editing.mail_configured && (editing.reuse_mail || !editing.configured), url: editing.url }}
            fields={(form) => [
              editing.mail_configured && { name: "reuse_mail", label: t("Reuse the {name} connection as the infrastructure provider", { name: editing.name }), type: "switch", hint: t("The address and the key of the e-mail provider, as they are now and as they will be.") },
              !form.reuse_mail && { name: "api_key", label: t("API key"), type: "password", required: !editing.key_set || form.url !== editing.url, autoComplete: "new-password", hint: editing.key_set && form.url === editing.url ? t("Leave blank to keep it.") : keyHint(editing) },
              !form.reuse_mail && { name: "url", label: t("API address"), type: "url", placeholder: editing.default_url, hint: t("Leave blank for the usual one.") },
            ]} />
        </Modal>
      )}
    </>
  );
}
