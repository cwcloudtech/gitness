import { useState } from "react";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { Vault as VaultSettings } from "../types";
import { Alert, Badge, Card, Loaded, PageHead } from "../ui/bits";
import { Action, Button, Modal } from "../ui/controls";
import { Form } from "../ui/form";
import { VaultSecrets } from "../ui/vault-secrets";

const path = "/v1/admin/vault";

interface VaultForm {
  url: string;
  token?: string;
  insecure: boolean;
  maintainers: boolean;
}

/** The HashiCorp Vault or the OpenBao whose secrets the CI/CD variables can read. */
export function Vault() {
  usePage(["Vault", t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], ["Vault"]] });
  const vault = useApi<VaultSettings>(path);
  const [editing, setEditing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const save = async ({ token, ...form }: VaultForm) => {
    await api.put(path, { ...form, ...(token && { token }) });
    setEditing(false);
    vault.reload();
  };
  const remove = async () => {
    await api.del(path);
    setRemoving(false);
    vault.reload();
  };
  return (
    <>
      <PageHead title="Vault" sub={t("The CI/CD variables can be paths in HashiCorp Vault or OpenBao: the secrets are read there when a job starts, and are never stored here.")} />
      <Loaded from={vault}>
        {(x) => {
          const count = x.project_variables + x.group_variables + x.instance_variables;
          return (
            <>
              <Card title="HashiCorp Vault / OpenBao" flush>
                <ul className="rows">
                  <li className="row">
                    <div className="grow">
                      <div className="row-title"><strong className="mono">{x.url || t("Not set")}</strong>{x.configured && <Badge kind="success">{t("Enabled")}</Badge>}{x.insecure && <Badge kind="warning">{t("Certificate not checked")}</Badge>}</div>
                      {x.configured && <p className="muted">{tn(count, "{n} variable reads it.", "{n} variables read it.")} {x.maintainers ? t("The maintainers can make their own variables read it.") : t("Only the administrators choose which variables read it. The maintainers can then change the path.")}</p>}
                    </div>
                    <div className="actions">
                      {x.configured && <Action small done={t("Vault accepts the token")} run={() => api.post(`${path}/test`)}>{t("Test")}</Action>}
                      <Button small kind={x.configured ? undefined : "confirm"} onClick={() => setEditing(true)}>{x.configured ? t("Edit") : t("Set up")}</Button>
                      {x.configured && <Button small onClick={() => setRemoving(true)}>{t("Remove")}</Button>}
                    </div>
                  </li>
                </ul>
              </Card>
              {x.configured && <VaultSecrets url={x.url} />}
              {editing && (
                <Modal title="HashiCorp Vault / OpenBao" onClose={() => setEditing(false)}>
                  <Form onCancel={() => setEditing(false)} onSubmit={save} values={{ url: x.url || "", insecure: x.insecure, maintainers: x.maintainers }}
                    fields={(form) => [
                      { name: "url", label: t("Address"), type: "url", required: true, placeholder: "https://vault.example.com" },
                      { name: "token", label: t("Root token"), type: "password", required: !x.configured || form.url !== x.url, autoComplete: "new-password", hint: x.configured && form.url === x.url && t("Leave blank to keep it.") },
                      { name: "insecure", label: t("Accept a certificate which can't be checked"), type: "checkbox" },
                      { name: "maintainers", label: t("Let the maintainers use it in their variables"), type: "checkbox", hint: t("They can then read every secret this token can, whatever the project. Otherwise, an administrator adds the variable, and the maintainers can only change its path.") },
                    ]} />
                </Modal>
              )}
              {removing && (
                <Modal title={t("Remove Vault?")} onClose={() => setRemoving(false)}>
                  <Alert kind="danger">
                    <p><strong>{t("This is dangerous, and can't be undone.")}</strong></p>
                    <p>{t("The address and the token are forgotten, and all the CI/CD variables which read Vault are deleted. The jobs, the bump rules and the mirror rules which need them will fail.")}</p>
                  </Alert>
                  <ul>
                    <li>{t("Variables of projects: {n}", { n: x.project_variables })}</li>
                    <li>{t("Variables of groups: {n}", { n: x.group_variables })}</li>
                    <li>{t("Variables of the instance: {n}", { n: x.instance_variables })}</li>
                  </ul>
                  <Form danger submit={tn(count, "Remove Vault and {n} variable", "Remove Vault and {n} variables")} done={t("Vault successfully removed")} onCancel={() => setRemoving(false)} onSubmit={remove} fields={[]} />
                </Modal>
              )}
            </>
          );
        }}
      </Loaded>
    </>
  );
}
