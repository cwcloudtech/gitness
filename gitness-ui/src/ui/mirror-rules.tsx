import { useState } from "react";
import { FiGitBranch } from "react-icons/fi";
import { t } from "../i18n";
import { api } from "../lib/api";
import { useApi, usePaged } from "../lib/useApi";
import type { MirrorRule as ApiMirrorRule, Project, ProtectedBranch, Variable, With } from "../types";
import { Badge, Card, Loaded } from "./bits";
import { JsonFiles, rulesTold } from "./json-files";
import { Kind, Last, Names, PickBranch, Play, useBranches } from "./bump-rules";
import type { PlayTexts, RuleStatus } from "./bump-rules";
import { Action, Button, Modal } from "./controls";
import type { Option } from "./controls";
import { Field, Form } from "./form";
import { attempt } from "./toast";

export type MirrorRule = With<ApiMirrorRule, { last_status: RuleStatus | null }>;
/** What the form of a rule changes. */
type MirrorForm = Pick<MirrorRule, "branch" | "protocol" | "git" | "variable" | "target_branches" | "enabled">;

/** The branches to push to: the one which has the same name, until others are chosen. */
function Branches({ project, rule, onChange }: { project: Project; rule: MirrorForm; onChange: (names: string[]) => unknown }) {
  const [adding, setAdding] = useState(false);
  const main = !rule.branch || rule.branch.includes("*") ? t("The same name") : rule.branch;
  const found = useBranches(project, rule, adding);
  const left = (found.data?.branches || []).filter((b) => !rule.target_branches.includes(b));
  return (
    <>
      <Names names={rule.target_branches} onChange={onChange} addTitle={t("Add a branch")} none={<Badge icon={FiGitBranch}>{main}</Badge>}
        question={(name) => rule.target_branches.length > 1 ? t("The rule doesn't push to the branch {name} anymore. The other repository stays as it is.", { name }) : t("The rule doesn't push to the branch {name} anymore, but to {main}.", { name, main })}>
        {(add, close) => <PickBranch options={left} free onPick={(b) => add([b])} onClose={close} onShown={setAdding} />}
      </Names>
      {adding && <small className="muted">{found.loading ? `${t("Loading")}…` : found.error ? found.error.message : t("Pick a branch, or type its name: it's created when it isn't there.")}</small>}
    </>
  );
}

const playTexts = (): PlayTexts => ({
  title: t("Mirror now, from the last commit of the branch"), started: t("Mirror successfully started"),
  question: t("Mirror even so?"), confirm: t("Mirror even so"), risk: t("The other repository gets this commit even so."),
});

const fresh = (branches: string[] = [], main = ""): MirrorForm => ({ branch: branches.includes(main) ? main : branches[0] || "", protocol: "git", git: "", variable: "", target_branches: [], enabled: true });

/** The protected branches of the project, pushed to other repositories once their pipeline is all green, or at each push without any CI/CD. */
export function MirrorRules({ project, scope }: { project: Project; scope: string }) {
  const path = `/v1/projects/${project.id}/mirror-rules`;
  const [running, setRunning] = useState(false);
  const list = usePaged<MirrorRule[]>(path, { per_page: 100 }, { poll: running && 3000 });
  const variables = useApi<Variable[]>(`${scope}/variables`, { per_page: 100 });
  const guarded = useApi<ProtectedBranch[]>(`${scope}/protected_branches`, { per_page: 100 });
  const branches = (guarded.data || []).map((b) => b.name);
  const [editing, setEditing] = useState<(MirrorForm & { id?: number }) | null>(null);
  const [picked, setPicked] = useState<number[]>([]);
  const rules = list.data || [];
  const busy = rules.some((r) => r.last_status === "running");
  if (busy !== running) setRunning(busy);
  const chosen = picked.filter((id) => rules.some((r) => r.id === id));

  const replace = (rule: MirrorRule) => list.setData((rows) => rows?.map((x) => (x.id === rule.id ? rule : x)));
  const change = async (r: MirrorRule, target_branches: string[]) => {
    const saved = await attempt(() => api.put<MirrorRule>(`${path}/${r.id}`, { target_branches }), t("Branches successfully saved"));
    if (saved) replace(saved.value);
  };
  const save = async (form: MirrorForm) => {
    await (editing!.id ? api.put(`${path}/${editing!.id}`, form) : api.post(path, form));
    setEditing(null);
    list.reload();
  };

  return (
    <Card id="mirror-rules" title={t("Mirror rules")} sub={t("When a pipeline of the branch is all green, or at each push without any CI/CD, the commit is pushed to another repository, by force.")} flush
      actions={<>
        <JsonFiles small path={path} name="mirror_rules" some={rules.length > 0} chosen={chosen} title={t("Import mirror rules")} wrong={t("This isn't an export of mirror rules.")} told={rulesTold} onDone={() => list.reload()} />
        <Button small kind="confirm" onClick={() => setEditing(fresh(branches, project.default_branch))}>{t("Add mirror rule")}</Button>
      </>}>
      <Loaded from={list} lines={2} empty={<p className="muted pad">{t("No mirror rule.")}</p>}>
        {(rows) => (
          <div className="table-scroll"><table className="table">
            <thead><tr>
              <th><input type="checkbox" aria-label={t("Select all")} checked={chosen.length === rows.length} onChange={(e) => setPicked(e.target.checked ? rows.map((r) => r.id) : [])} /></th>
              <th>{t("Branch")}</th><th>{t("Target repository")}</th><th>{t("Target branches")}</th><th>{t("Last mirror")}</th><th />
            </tr></thead>
            <tbody>
              {rows.map((r) => {
                const name = `${r.branch} → ${r.git.replace("$$CREDS@", "")}`;
                return (
                  <tr key={r.id}>
                    <td><input type="checkbox" aria-label={t("Select {name}", { name })} checked={chosen.includes(r.id)} onChange={() => setPicked(chosen.includes(r.id) ? chosen.filter((id) => id !== r.id) : [...chosen, r.id])} /></td>
                    <td><div className="badges"><Kind /><span className="mono">{r.branch}</span>{!r.enabled && <Badge kind="warning">{t("Disabled")}</Badge>}</div></td>
                    <td className="value"><Badge kind="neutral">{r.protocol}</Badge> <span className="mono">{r.git}</span><div><small className="muted mono">$$CREDS = {r.variable}</small></div></td>
                    <td><Branches project={project} rule={r} onChange={(branches) => change(r, branches)} /></td>
                    <td><Last rule={r} project={project} done={t("Pushed")} /></td>
                    <td className="nowrap"><div className="actions"><Play rule={r} path={path} project={project} onStart={replace} texts={playTexts()} /><Button small onClick={() => setEditing(r)}>{t("Edit")}</Button><Action small confirm={t("The rule of {name} is deleted. The other repository stays as it is.", { name })} done={t("Mirror rule successfully deleted")} run={async () => { await api.del(`${path}/${r.id}`); list.reload(); }}>{t("Delete")}</Action></div></td>
                  </tr>
                );
              })}
            </tbody>
          </table></div>
        )}
      </Loaded>
      {editing && (
        <Modal wide title={editing.id ? t("Edit mirror rule") : t("Add mirror rule")} onClose={() => setEditing(null)}>
          <datalist id="mirror-variables">{(variables.data || []).map((v) => <option key={`${v.key}${v.environment_scope}`} value={v.key} />)}</datalist>
          <Form<MirrorForm> submit={editing.id ? t("Save changes") : t("Add mirror rule")} done={t("Mirror rule successfully saved")} onCancel={() => setEditing(null)} onSubmit={save}
            values={Object.fromEntries((Object.keys(fresh()) as (keyof MirrorForm)[]).map((k) => [k, editing[k]])) as Partial<MirrorForm>}
            fields={(form, set) => [
              { name: "branch", render: () => (
                <Field label={t("Protected branch")} type="select" search required value={form.branch} onChange={(v) => set("branch", v)}
                  options={[...new Set([form.branch, ...branches].filter(Boolean))].map((b): Option => [b, b, <Kind key="kind" />])}
                  hint={form.branch || branches.length ? undefined : t("Only a protected branch can be mirrored: protect one first.")} />
              ) },
              { name: "protocol", label: t("Protocol"), type: "select", options: [["git", "git"], ["scion", "scion"]], hint: form.protocol === "scion" ? t("The address is the one of a scion project of gitness, and the password an access token with the api scope.") : undefined },
              { name: "git", label: t("Target repository"), required: true, autoFocus: !editing.id, className: "mono", autoComplete: "off", placeholder: `https://$$CREDS@git.example.com/team/shop${form.protocol === "scion" ? "" : ".git"}`, hint: t("Over HTTPS. $$CREDS is added when it isn't there.") },
              { name: "variable", label: t("CI/CD variable which replaces $$CREDS"), required: true, className: "mono", autoComplete: "off", list: "mirror-variables", pattern: "[a-zA-Z0-9_]+", placeholder: "MIRROR_CREDENTIALS", hint: t("Its value must be USERNAME:PASSWORD. It may come from the project, a group above or the instance.") },
              { name: "target_branches", render: () => <div className="field"><span className="legend">{t("Target branches")}</span><small>{t("Optional. Without any, the branch which has the same name. What they have is replaced.")}</small><Branches project={project} rule={form} onChange={(v) => set("target_branches", v)} /></div> },
              { name: "enabled", label: t("Enabled"), type: "checkbox" },
            ]} />
        </Modal>
      )}
    </Card>
  );
}
