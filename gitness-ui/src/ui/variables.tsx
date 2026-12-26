import { useState } from "react";
import { FiEye, FiEyeOff } from "react-icons/fi";
import { t } from "../i18n";
import { api, enc } from "../lib/api";
import { useApi, usePaged } from "../lib/useApi";
import type { Variable, VaultAccess } from "../types";
import { Badge, Card, Loaded, Pager } from "./bits";
import { Action, Button, CopyButton, Modal } from "./controls";
import type { Option } from "./controls";
import { Form } from "./form";

interface VariableForm {
  key: string;
  source: "value" | "vault";
  value?: string;
  /** Of the secret in Vault. */
  path: string;
  variable_type: Variable["variable_type"];
  environment_scope: string;
  protected: boolean;
  raw: boolean;
  description: string;
  visibility: "visible" | "masked" | "hidden";
  vault?: boolean;
}

/** CI/CD variables of a project, a group or the whole instance. `environments`: they may be scoped. */
export function Variables({ path, environments }: { path: string; environments?: boolean }) {
  const list = usePaged<Variable[]>(path, { per_page: 100 });
  const vault = useApi<VaultAccess>("/v1/vault").data;
  const [editing, setEditing] = useState<Partial<Variable> | null>(null);
  const [shown, setShown] = useState(false);
  // Two variables may have the same key in different environments.
  const url = (v: Partial<Variable>) => `${path}/${enc(v.key!)}${environments ? `?filter[environment_scope]=${enc(v.environment_scope || "*")}` : ""}`;
  const hidden = editing?.hidden && !editing.vault; // its value can't be read here
  const save = async ({ visibility, source, path: secret, ...form }: VariableForm) => {
    if (source === "vault") Object.assign(form, { vault: true, value: secret, protected: true, raw: true });
    else if (editing!.vault) form.vault = false;
    const body = { ...form, ...(editing!.key && { new_key: form.key }), masked: source === "vault" || visibility !== "visible", ...(source !== "vault" && visibility === "hidden" && !hidden && { masked_and_hidden: true }) };
    // The value of a hidden one isn't known here: left empty, it stays as it is.
    if (hidden && !body.value) delete body.value;
    await (editing!.key ? api.put(url(editing!), body) : api.post(path, body));
    setEditing(null);
    list.reload();
  };
  return (
    <Card title={t("Variables")} sub={t("They are given to the jobs: passwords, addresses, settings.")} count={list.page?.total} flush
      actions={<><Button small icon={shown ? FiEyeOff : FiEye} onClick={() => setShown(!shown)}>{shown ? t("Hide values") : t("Reveal values")}</Button><Button small kind="confirm" onClick={() => setEditing({ environment_scope: "*", variable_type: "env_var" })}>{t("Add variable")}</Button></>}>
      <Loaded from={list} lines={3} empty={<p className="muted pad">{t("There are no variables yet.")}</p>}>
        {(rows) => (
          <div className="table-scroll"><table className="table">
            <thead><tr><th>{t("Key")}</th><th>{t("Value")}</th>{environments && <th>{t("Environments")}</th>}<th /></tr></thead>
            <tbody>
              {rows.map((v) => (
                <tr key={`${v.key}${v.environment_scope}`}>
                  <td><span className="mono">{v.key}</span> <CopyButton text={v.key} title={t("Copy key")} /><div className="badges">{v.vault && <Badge kind="info">Vault</Badge>}{v.variable_type === "file" && <Badge>{t("File")}</Badge>}{v.protected && <Badge>{t("Protected")}</Badge>}{v.hidden ? <Badge>{t("Hidden")}</Badge> : v.masked && <Badge>{t("Masked")}</Badge>}{!v.raw && !v.vault && <Badge>{t("Expanded")}</Badge>}</div>{v.description && <p className="muted">{v.description}</p>}</td>
                  <td className="mono value">{(v.vault || (shown && !v.hidden)) && v.value != null ? v.value : "•••••"}{v.value != null && (v.vault || !v.hidden) && <CopyButton text={v.value} title={t("Copy value")} />}</td>
                  {environments && <td>{v.environment_scope === "*" ? t("All (default)") : v.environment_scope}</td>}
                  <td className="nowrap"><div className="actions"><Button small onClick={() => setEditing(v)}>{t("Edit")}</Button><Action small confirm={t("The variable {name} is deleted.", { name: v.key })} done={t("Variable successfully deleted")} run={async () => { await api.del(url(v)); list.reload(); }}>{t("Delete")}</Action></div></td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </Loaded>
      <Pager page={list.page} />
      {editing && (
        <Modal title={editing.key ? t("Edit variable") : t("Add variable")} onClose={() => setEditing(null)}>
          <Form<VariableForm> submit={editing.key ? t("Save changes") : t("Add variable")} onCancel={() => setEditing(null)} onSubmit={save}
            values={{ key: editing.key || "", source: editing.vault ? "vault" : "value", value: editing.vault ? "" : editing.value || "", path: editing.vault ? editing.value || "" : "", variable_type: editing.variable_type, environment_scope: editing.environment_scope || "*", protected: editing.protected ?? false, raw: editing.raw ?? false, description: editing.description || "", visibility: editing.hidden ? "hidden" : editing.masked ? "masked" : "visible" }}
            fields={(form) => [
              { name: "key", label: t("Key"), required: true, autoFocus: !editing.key, pattern: "[a-zA-Z0-9_]+", className: "mono", autoComplete: "off" },
              (vault?.allowed || editing.vault) && { name: "source", label: t("Source"), type: "radio", options: [["value", t("Value")], ["vault", t("Path in Vault"), t("The secret is read when a job starts. Only for the protected branches and tags.")]] },
              form.source === "vault" ? { name: "path", label: t("Path in Vault"), required: true, className: "mono", placeholder: "/secrets/team/shop:access_key", autoComplete: "off", autoCapitalize: "none", pattern: "(/[^\\/:]+)+:[^:]+", title: "/secrets/team/shop:access_key", hint: t("The path of the secret, a colon, then the entry.") }
              : { name: "value", label: t("Value"), type: "textarea", className: "mono", hint: hidden && t("The stored value can't be shown: write a new one to replace it.") },
              { name: "description", label: t("Description") },
              { name: "variable_type", label: t("Type"), type: "select", options: [["env_var", t("Variable (default)")], ["file", t("File")]] },
              environments && { name: "environment_scope", label: t("Environments"), hint: t("* is all of them, review/* the ones which start with review/.") },
              form.source !== "vault" && { name: "visibility", label: t("Visibility"), type: "radio", options: ([["visible", t("Visible"), t("Can be seen in job logs.")], ["masked", t("Masked"), t("Masked in job logs, but shown here.")], (!editing.key || editing.hidden) && ["hidden", t("Masked and hidden"), t("Masked in job logs, and never shown here again.")]] satisfies (Option | false | undefined)[]).filter((x) => !!x) },
              form.source !== "vault" && { name: "protected", label: t("Protect variable"), type: "checkbox", hint: t("Only given to the jobs of the protected branches and tags.") },
              form.source !== "vault" && { name: "raw", label: t("Raw value"), type: "checkbox", hint: t("Without expanding $OTHER in it.") },
            ]} />
        </Modal>
      )}
    </Card>
  );
}
