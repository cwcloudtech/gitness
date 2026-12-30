import { useState } from "react";
import { t } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { CWCloud } from "../types";
import { Badge, Card, Loaded, PageHead } from "../ui/bits";
import { Action, Button, Modal } from "../ui/controls";
import { Form } from "../ui/form";

const path = "/v1/admin/cwcloud";

interface CWCloudForm {
  reuse_mail: boolean;
  url: string;
  api_key?: string;
}

/** CWCloud, which creates the buckets of the scion repositories. */
export function Infrastructure() {
  const title = t("Infrastructure");
  usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });
  const cloud = useApi<CWCloud>(path);
  const [editing, setEditing] = useState(false);
  const save = async ({ reuse_mail, url, api_key }: CWCloudForm) => {
    await api.put(path, reuse_mail ? { reuse_mail } : { reuse_mail, url, ...(api_key && { api_key }) });
    setEditing(false);
    cloud.reload();
  };
  return (
    <>
      <PageHead title={title} sub={t("With an infrastructure provider, the owners of the scion projects and of the groups can have their bucket created.")} />
      <Loaded from={cloud}>
        {(x) => {
          const known = x.configured || x.reuse_mail; // the e-mail provider which it follows may be gone
          return (
            <>
              <Card title={t("Providers")} flush>
                <ul className="rows">
                  <li className="row">
                    <div className="grow">
                      <div className="row-title"><strong>CWCloud</strong>{x.configured ? <Badge kind="success">{t("Enabled")}</Badge> : known && <Badge kind="warning">{t("Not set")}</Badge>}</div>
                      {known && <p className="muted">{x.reuse_mail ? t("Connection of the e-mail provider") : x.url || x.default_url}{x.reuse_mail && x.mail_url && ` · ${x.mail_url}`}</p>}
                    </div>
                    <Button small kind={known ? undefined : "confirm"} onClick={() => setEditing(true)}>{known ? t("Edit") : t("Set up")}</Button>
                    {known && <Action small confirm={t("{name} and its key are forgotten.", { name: "CWCloud" })} done={t("Provider successfully removed")} run={async () => { await api.del(path); cloud.reload(); }}>{t("Remove")}</Action>}
                  </li>
                </ul>
              </Card>
              {editing && (
                <Modal title="CWCloud" onClose={() => setEditing(false)}>
                  <Form<CWCloudForm> onCancel={() => setEditing(false)} onSubmit={save} values={{ reuse_mail: x.mail_configured && (x.reuse_mail || !x.configured), url: x.url }}
                    fields={(form) => [
                      x.mail_configured && { name: "reuse_mail", label: t("Reuse the CWCloud connection as the infrastructure provider"), type: "switch", hint: t("The address and the key of the e-mail provider, as they are now and as they will be.") },
                      !form.reuse_mail && { name: "api_key", label: t("API key"), type: "password", required: !x.key_set || form.url !== x.url, autoComplete: "new-password", hint: x.key_set && form.url === x.url ? t("Leave blank to keep it.") : t("The one of an administrator of CWCloud.") },
                      !form.reuse_mail && { name: "url", label: t("API address"), type: "url", placeholder: x.default_url, hint: t("Leave blank for the usual one.") },
                    ]} />
                </Modal>
              )}
            </>
          );
        }}
      </Loaded>
    </>
  );
}
