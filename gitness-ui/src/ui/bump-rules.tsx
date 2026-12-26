import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { FiDownload, FiGitBranch, FiPlay, FiPlus, FiTag, FiUpload } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { api, ApiError } from "../lib/api";
import { useApi, usePaged } from "../lib/useApi";
import type { Loading } from "../lib/useApi";
import type { BumpRule as ApiBumpRule, BumpRuleBranches, BumpRuleImport, Project, ProtectedBranch, ProtectedTag, Variable, With } from "../types";
import { Badge, Card, Label, Loaded, Time } from "./bits";
import { CiBadge } from "./ci";
import { Action, Button, Modal, Select } from "./controls";
import type { Option } from "./controls";
import { Field, Form } from "./form";
import { useDebounced } from "./pickers";
import { attempt, toast } from "./toast";

export type RuleStatus = "running" | "success" | "unchanged" | "failed";
export interface BumpFolder {
  source: string;
  target: string;
  /** A file which is already there never changes. */
  keep: boolean;
}
export type BumpRule = With<ApiBumpRule, { folders: BumpFolder[]; last_status: RuleStatus | null }>;
/** What the form of a rule changes. */
type BumpForm = Pick<BumpRule, "name" | "enabled" | "branch" | "protected_tag" | "protocol" | "git" | "variable" | "target_branches" | "file" | "version_file" | "prefix" | "tags" | "folders">;
/** Where the repository of a rule is. */
export type RuleRepository = Pick<BumpRule, "git" | "variable" | "protocol">;

interface NamesProps {
  names: string[];
  onChange: (names: string[]) => unknown;
  question: (name: string) => ReactNode;
  addTitle: string;
  none?: ReactNode;
  children: (add: (more: string[]) => void, close: () => void) => ReactNode;
}

/**
 * Names of a rule as badges: a cross removes one once it's confirmed, + adds others.
 * question(name): what the removal does. children(add, close): what gives the new names.
 */
export function Names({ names, onChange, question, addTitle, none, children }: NamesProps) {
  const [adding, setAdding] = useState(false);
  const [leaving, setLeaving] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const change = async (next: string[]) => { // one at a time: each one starts from the names it sees
    setSaving(true);
    await onChange(next);
    setSaving(false);
  };
  const add = (more: string[]) => {
    const added = [...new Set(more)].filter((x) => x && !names.includes(x));
    if (added.length) change([...names, ...added]);
    setAdding(false);
  };
  const remove = () => {
    setLeaving(null);
    change(names.filter((x) => x !== leaving));
  };
  return (
    <>
      <div className="badges" inert={saving}>
        {names.map((x) => <Label key={x} label={{ name: x }} onRemove={() => setLeaving(x)} />)}
        {!names.length && none}
        {adding ? children(add, () => setAdding(false)) : <Button small kind="ghost" icon={FiPlus} title={addTitle} aria-label={addTitle} onClick={() => setAdding(true)} />}
      </div>
      {leaving !== null && (
        <Modal title={t("Remove {name}", { name: leaving })} onClose={() => setLeaving(null)}
          footer={<><Button onClick={() => setLeaving(null)}>{t("Cancel")}</Button><Button kind="danger" autoFocus onClick={remove}>{t("Remove")}</Button></>}>
          <p>{question(leaving)}</p>
        </Modal>
      )}
    </>
  );
}

function Tags({ tags, onChange }: { tags: string[]; onChange: (tags: string[]) => unknown }) {
  return (
    <Names names={tags} onChange={onChange} addTitle={t("Add a tag")} question={(name) => t("The rule doesn't bump the tag {name} anymore. The other repository stays as it is.", { name })}>
      {(add, close) => (
        <input className="mono bump-tag" autoFocus autoComplete="off" spellCheck={false} aria-label={t("Add a tag")} placeholder="app_image_tag" onBlur={(e) => add(e.target.value.split(/[\s,]+/))}
          onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(e.currentTarget.value.split(/[\s,]+/)); } else if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); e.currentTarget.value = ""; close(); } }} />
      )}
    </Names>
  );
}

function Folders({ folders, onChange }: { folders: BumpFolder[]; onChange: (folders: BumpFolder[]) => void }) {
  const set = (i: number, change: Partial<BumpFolder>) => onChange(folders.map((f, j) => (j === i ? { ...f, ...change } : f)));
  return (
    <fieldset className="field">
      <legend>{t("Folders to override")}</legend>
      <small>{t("Their files replace the ones of the other repository, and nothing is deleted there. A migration of Flyway which is already there (V1__name.sql) never changes.")}</small>
      {folders.map((f, i) => (
        <div className="bump-folder" key={i}>
          <input className="mono" value={f.source} required placeholder="db/migrations" aria-label={t("Folder of this project")} onChange={(e) => set(i, { source: e.target.value })} />
          <span aria-hidden>→</span>
          <input className="mono" value={f.target} required placeholder="roles/app/files/migrations" aria-label={t("Folder of the other repository")} onChange={(e) => set(i, { target: e.target.value })} />
          <label className="check"><input type="checkbox" checked={f.keep} onChange={(e) => set(i, { keep: e.target.checked })} /> <span>{t("Only add the missing files")}</span></label>
          <Button small onClick={() => onChange(folders.filter((_, j) => j !== i))}>{t("Remove")}</Button>
        </div>
      ))}
      <div><Button small icon={FiPlus} onClick={() => onChange([...folders, { source: "", target: "", keep: false }])}>{t("Add a folder")}</Button></div>
    </fieldset>
  );
}

/** The branches of the repository of a rule, which its server gives. */
export const useBranches = (project: Pick<Project, "id">, rule: RuleRepository, wanted = true) => useApi<BumpRuleBranches>(wanted && rule.git && rule.variable ? `/v1/projects/${project.id}/bump-rules-branches` : null, { git: rule.git, variable: rule.variable, protocol: rule.protocol });

const aboutBranches = (found: Loading<BumpRuleBranches>) => found.loading ? `${t("Loading")}…`
  : found.error ? found.error.message
  : found.data?.protected ? t("Only the protected branches of the repository are listed.")
  : t("This server doesn't tell which branches are protected: pick one, or type its name.");

interface BranchesProps {
  names: string[];
  found: Loading<BumpRuleBranches>;
  onChange: (names: string[]) => unknown;
  onAdding?: (adding: boolean) => void;
}

/** The branches to bump: the default one of the other repository, until others are chosen. */
function Branches({ names, found, onChange, onAdding }: BranchesProps) {
  const { branches = [], default_branch: main, protected: known }: Partial<BumpRuleBranches> = found.data || {};
  const left = branches.filter((b) => !names.includes(b));
  return (
    <Names names={names} onChange={onChange} addTitle={t("Add a branch")} none={<Badge icon={FiGitBranch}>{main ? t("The default one ({name})", { name: main }) : t("The default one")}</Badge>}
      question={(name) => names.length > 1 ? t("The rule doesn't bump the branch {name} anymore. The other repository stays as it is.", { name }) : t("The rule doesn't bump the branch {name} anymore, but the default one of the repository.", { name })}>
      {(add, close) => <PickBranch options={left} free={!known} onPick={(b) => add([b])} onClose={close} onShown={onAdding} />}
    </Names>
  );
}

interface PickBranchProps {
  options: string[];
  /** Any name may be typed. */
  free?: boolean;
  onPick: (name: string) => void;
  onClose: () => void;
  onShown?: (shown: boolean) => void;
}

export function PickBranch({ options, free, onPick, onClose, onShown }: PickBranchProps) {
  useEffect(() => {
    onShown?.(true);
    return () => onShown?.(false);
  }, []);
  return (
    <>
      <Select className="bump-branch" search free={free} value="" onChange={onPick} aria-label={t("Add a branch")} options={[["", t("Select a branch")], ...options.map((b): Option => [b, b])]} />
      <Button small onClick={onClose}>{t("Cancel")}</Button>
    </>
  );
}

/** In the table: the server of the repository is only asked when a branch is added. */
function RuleBranches({ project, rule, onChange }: { project: Project; rule: BumpRule; onChange: (names: string[]) => unknown }) {
  const [adding, setAdding] = useState(false);
  const found = useBranches(project, rule, adding);
  return (
    <>
      <Branches names={rule.target_branches} found={found} onChange={onChange} onAdding={setAdding} />
      {adding && <small className="muted">{aboutBranches(found)}</small>}
    </>
  );
}

/** In the form. */
function TargetBranches({ project, form, onChange }: { project: Project; form: BumpForm; onChange: (names: string[]) => void }) {
  const [git, variable] = [useDebounced(form.git.trim(), 600), useDebounced(form.variable.trim(), 600)];
  const found = useBranches(project, { git, variable, protocol: form.protocol });
  return (
    <div className="field">
      <span className="legend">{t("Branches to bump")}</span>
      <small>{t("Without any, the default one. Each branch gets its own commit.")} {git && variable ? aboutBranches(found) : t("Give the repository and its variable first: its protected branches are listed here.")}</small>
      <Branches names={form.target_branches} found={found} onChange={onChange} />
    </div>
  );
}

const states = (): Record<RuleStatus, [kind: string, text: string]> => ({ running: ["info", t("Running")], success: ["success", t("Bumped")], unchanged: ["neutral", t("Up to date")], failed: ["danger", t("Failed")] });

/** The last run of a rule. */
type LastRun = Pick<BumpRule, "last_status" | "last_pipeline_id" | "last_sha" | "last_at" | "last_error"> & { last_version?: string | null };

export function Last({ rule: r, project, done }: { rule: LastRun; project: Project; done?: string }) {
  if (!r.last_status) return <span className="muted">{t("Never")}</span>;
  const [kind, text] = states()[r.last_status];
  const about = r.last_status === "success" && done ? done : text;
  return (
    <>
      <div className="badges"><Badge kind={kind}>{about}</Badge>{r.last_version && <span className="mono">{r.last_version}</span>}</div>
      <small className="muted">{r.last_pipeline_id ? <Link to={`/${project.path_with_namespace}/-/pipelines/${r.last_pipeline_id}`}>#{r.last_pipeline_id}</Link> : r.last_sha && <Link className="mono" to={`/${project.path_with_namespace}/-/commit/${r.last_sha}`}>{r.last_sha.slice(0, 8)}</Link>} <Time at={r.last_at} /></small>
      {r.last_error?.split("\n").map((x) => <p key={x} className="danger-text">{x}</p>)}
    </>
  );
}

/** What a rule follows: a protected branch, or protected tags. */
export const Kind = ({ tag }: { tag?: boolean }) => <Badge kind={tag ? "neutral" : "info"} icon={tag ? FiTag : FiGitBranch}>{tag ? t("Tag") : t("Branch")}</Badge>;

export interface PlayTexts {
  title: string;
  started: string;
  question: string;
  confirm: string;
  risk: string;
}
interface PlayProps<R> {
  rule: R;
  path: string;
  project: Project;
  onStart: (rule: R) => void;
  texts: PlayTexts;
}
/** Why a rule didn't start. */
type Refused = { ref: string; pipeline_id: number | null; pipeline_status: string | null };

/**
 * Runs a rule now. When the last pipeline isn't all green, a dialog asks first.
 * texts: title of the button, started once it's done, question and confirm of the dialog, risk after the state of the pipeline.
 */
export function Play<R extends { id: number; last_status: RuleStatus | null; protected_tag?: string }>({ rule: r, path, project, onStart, texts }: PlayProps<R>) {
  const [asking, setAsking] = useState<Refused | null>(null);
  const run = async (force: boolean) => {
    try {
      onStart(await api.post<R>(`${path}/${r.id}/run`, force ? { force } : {}));
      toast.ok(texts.started);
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 409 || e.data?.pipeline_status === undefined) throw e;
      setAsking(e.data as Refused);
      return;
    }
    setAsking(null);
  };
  const { pipeline_id: id, pipeline_status: status, ref }: Partial<Refused> = asking || {};
  const tag = !!r.protected_tag;
  return (
    <>
      <Action small icon={FiPlay} title={texts.title} aria-label={texts.title} disabled={r.last_status === "running" || undefined} done="" run={() => run(false)} />
      {asking && (
        <Modal title={texts.question} onClose={() => setAsking(null)}
          footer={<><Button onClick={() => setAsking(null)}>{t("Cancel")}</Button><Action kind="danger" done="" autoFocus run={() => run(true)}>{texts.confirm}</Action></>}>
          <p className="badges"><Kind tag={tag} /><span className="mono">{ref}</span>{id && <><Link to={`/${project.path_with_namespace}/-/pipelines/${id}`}>#{id}</Link> <CiBadge status={status!} /></>}</p>
          <p>{id ? t("Its pipeline isn't all green.") : t("It has no pipeline.")} {texts.risk}</p>
        </Modal>
      )}
    </>
  );
}

const playTexts = (r: BumpRule): PlayTexts => ({
  title: t(r.protected_tag ? "Bump now, from the tag which has the latest version" : "Bump now, from the last commit of the branch"),
  started: t("Bump successfully started"), question: t("Bump even so?"), confirm: t("Bump even so"), risk: t("The version may not have all its images."),
});

interface RuleFilesProps {
  path: string;
  name: string;
  some: boolean;
  chosen: number[];
  title: string;
  wrong: string;
  onDone: () => void;
}
type Imported = With<BumpRuleImport, { errors: { index: number; name: string; error: string }[] }>;

/** The export and the import of rules. name is their key in the file, title what the import says, wrong what it answers to another file. */
export function RuleFiles({ path, name, some, chosen, title, wrong, onDone }: RuleFilesProps) {
  const exportRules = async () => {
    const data = await api.get(`${path}-export`, chosen.length ? { ids: chosen.join(",") } : undefined);
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2) + "\n"], { type: "application/json" }));
    a.download = `gitness_${name}.json`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  const importRules = (file: File) => attempt(async () => {
    let data: Record<string, unknown> | null | undefined;
    try {
      data = JSON.parse(await file.text());
    } catch { /* told below */ }
    if (!Array.isArray(data?.[name])) throw new Error(wrong);
    const r = await api.post<Imported>(`${path}-import`, { [name]: data[name] });
    toast.ok(t("Rules added: {created}, replaced: {replaced}, refused: {errors}", { created: r.created.length, replaced: r.replaced.length, errors: r.errors.length }));
    r.errors.forEach((e) => toast.error(`${e.name || `#${e.index + 1}`}: ${e.error}`));
    onDone();
  }, "");
  return (
    <>
      {some && <Action small icon={FiDownload} done="" run={exportRules}>{chosen.length ? tn(chosen.length, "Export {n} rule", "Export {n} rules") : t("Export")}</Action>}
      <span className="btn btn-default btn-sm pick-file"><FiUpload aria-hidden />{t("Import")}<input type="file" accept=".json,application/json" aria-label={title} onChange={(e) => { const [file] = e.target.files!; e.target.value = ""; if (file) importRules(file); }} /></span>
    </>
  );
}

const fresh = (branches: string[] = [], main = ""): BumpForm => ({ name: "", enabled: true, branch: branches.includes(main) ? main : branches[0] || "", protected_tag: "", protocol: "git", git: "", variable: "", target_branches: [], file: "", version_file: "VERSION", prefix: "", tags: [], folders: [] });

/** The version of the project, written in the repositories of its deployments once a pipeline is all green. */
export function BumpRules({ project, scope }: { project: Project; scope: string }) {
  const path = `/v1/projects/${project.id}/bump-rules`;
  const [running, setRunning] = useState(false);
  const list = usePaged<BumpRule[]>(path, { per_page: 100 }, { poll: running && 3000 });
  const variables = useApi<Variable[]>(`${scope}/variables`, { per_page: 100 });
  const guarded = useApi<ProtectedBranch[]>(`${scope}/protected_branches`, { per_page: 100 });
  const branches = (guarded.data || []).map((b) => b.name);
  const guardedTags = useApi<ProtectedTag[]>(`${scope}/protected_tags`, { per_page: 100 });
  const tagNames = (guardedTags.data || []).map((x) => x.name);
  // What a rule may follow, the branches first: the value of a choice begins with its kind.
  const refs = (form: BumpForm): Option[] => [
    ...[...new Set([form.branch, ...branches].filter(Boolean))].map((b): Option => [`branch:${b}`, b, <Kind key="kind" />]),
    ...[...new Set([form.protected_tag, ...tagNames].filter(Boolean))].map((x): Option => [`tag:${x}`, x, <Kind key="kind" tag />]),
  ];
  const [editing, setEditing] = useState<(BumpForm & { id?: number }) | null>(null);
  const [picked, setPicked] = useState<number[]>([]);
  const rules = list.data || [];
  const busy = rules.some((r) => r.last_status === "running");
  if (busy !== running) setRunning(busy);
  const chosen = picked.filter((id) => rules.some((r) => r.id === id));

  const replace = (rule: BumpRule) => list.setData((rows) => rows?.map((x) => (x.id === rule.id ? rule : x)));
  const change = async (r: BumpRule, body: Partial<BumpForm>, done: string) => {
    const saved = await attempt(() => api.put<BumpRule>(`${path}/${r.id}`, body), done);
    if (saved) replace(saved.value);
  };
  const save = async (form: BumpForm) => {
    await (editing!.id ? api.put(`${path}/${editing!.id}`, form) : api.post(path, form));
    setEditing(null);
    list.reload();
  };
  return (
    <Card id="bump-rules" title={t("GitOps bump rules")} sub={t("When a pipeline of the branch or of the tag is all green, the version of the project is written in the repository of a deployment.")} flush
      actions={<>
        <RuleFiles path={path} name="bump_rules" some={rules.length > 0} chosen={chosen} title={t("Import bump rules")} wrong={t("This isn't an export of bump rules.")} onDone={() => list.reload()} />
        <Button small kind="confirm" onClick={() => setEditing(fresh(branches, project.default_branch))}>{t("Add bump rule")}</Button>
      </>}>
      <Loaded from={list} lines={2} empty={<p className="muted pad">{t("No bump rule.")}</p>}>
        {(rows) => (
          <div className="table-scroll"><table className="table">
            <thead><tr>
              <th><input type="checkbox" aria-label={t("Select all")} checked={chosen.length === rows.length} onChange={(e) => setPicked(e.target.checked ? rows.map((r) => r.id) : [])} /></th>
              <th>{t("Rule")}</th><th>{t("Repository to bump")}</th><th>{t("Tags")}</th><th>{t("Folders")}</th><th>{t("Last bump")}</th><th />
            </tr></thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id}>
                  <td><input type="checkbox" aria-label={t("Select {name}", { name: r.name })} checked={chosen.includes(r.id)} onChange={() => setPicked(chosen.includes(r.id) ? chosen.filter((id) => id !== r.id) : [...chosen, r.id])} /></td>
                  <td><strong>{r.name}</strong><div className="badges"><Kind tag={!!r.protected_tag} /><span className="mono">{r.protected_tag || r.branch}</span>{!r.enabled && <Badge kind="warning">{t("Disabled")}</Badge>}</div><small className="muted mono">{r.prefix}{!r.protected_tag && r.version_file}</small></td>
                  <td className="value"><Badge kind="neutral">{r.protocol}</Badge> <span className="mono">{r.git}</span><div><small className="muted mono">$$CREDS = {r.variable}</small></div><RuleBranches project={project} rule={r} onChange={(target_branches) => change(r, { target_branches }, t("Branches successfully saved"))} />{r.file && <small className="mono">{r.file}</small>}</td>
                  <td><Tags tags={r.tags} onChange={(tags) => change(r, { tags }, t("Tags successfully saved"))} /></td>
                  <td>{r.folders.map((f, i) => <div key={i} className="mono"><small>{f.source} → {f.target}</small></div>)}</td>
                  <td><Last rule={r} project={project} /></td>
                  <td className="nowrap"><div className="actions"><Play rule={r} path={path} project={project} onStart={replace} texts={playTexts(r)} /><Button small onClick={() => setEditing(r)}>{t("Edit")}</Button><Action small confirm={t("The rule {name} is deleted. The other repository stays as it is.", { name: r.name })} done={t("Bump rule successfully deleted")} run={async () => { await api.del(`${path}/${r.id}`); list.reload(); }}>{t("Delete")}</Action></div></td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </Loaded>
      {editing && (
        <Modal wide title={editing.id ? t("Edit bump rule") : t("Add bump rule")} onClose={() => setEditing(null)}>
          <datalist id="bump-variables">{(variables.data || []).map((v) => <option key={`${v.key}${v.environment_scope}`} value={v.key} />)}</datalist>
          <Form<BumpForm> submit={editing.id ? t("Save changes") : t("Add bump rule")} done={t("Bump rule successfully saved")} onCancel={() => setEditing(null)} onSubmit={save}
            values={Object.fromEntries((Object.keys(fresh()) as (keyof BumpForm)[]).map((k) => [k, editing[k]])) as Partial<BumpForm>}
            fields={(form, set) => [
              { name: "name", label: t("Name"), required: true, autoFocus: !editing.id, placeholder: "production" },
              { name: "ref", render: () => (
                <Field label={t("Protected branch or tag")} type="select" search required options={refs(form)} value={form.protected_tag ? `tag:${form.protected_tag}` : form.branch && `branch:${form.branch}`}
                  onChange={(v) => { const at = v.indexOf(":"), tag = v.slice(0, at) === "tag", name = v.slice(at + 1); set("branch", tag ? "" : name); set("protected_tag", tag ? name : ""); }}
                  hint={form.protected_tag ? t("The version is the name of the tag, without its v: v1.2.3 makes 1.2.3. A tag which isn't a version doesn't bump.") : refs(form).length ? undefined : t("Only a protected branch or tag can bump: protect one first.")} />
              ) },
              { name: "protocol", label: t("Protocol"), type: "select", options: [["git", "git"], ["scion", "scion"]], hint: form.protocol === "scion" ? t("The address is the one of a scion project of gitness, or of another scion server. For a project of gitness, the password is an access token with the api scope.") : undefined },
              { name: "git", label: t("Repository to bump"), required: true, className: "mono", autoComplete: "off", placeholder: `https://$$CREDS@git.example.com/infra/playbook${form.protocol === "scion" ? "" : ".git"}`, hint: t("Over HTTPS. $$CREDS is added when it isn't there.") },
              { name: "variable", label: t("CI/CD variable which replaces $$CREDS"), required: true, className: "mono", autoComplete: "off", list: "bump-variables", pattern: "[a-zA-Z0-9_]+", placeholder: "GIT_INFRA_CREDENTIALS", hint: t("Its value must be USERNAME:PASSWORD. It may come from the project, a group above or the instance.") },
              { name: "target_branches", render: () => <TargetBranches project={project} form={form} onChange={(v) => set("target_branches", v)} /> },
              { name: "file", label: t("YAML file of the tags"), className: "mono", required: form.tags.length > 0, placeholder: "env/prod.yml" },
              { name: "tags", render: () => <div className="field"><span className="legend">{t("Tags to bump")}</span><small>{t("The keys of the file which get the version. image.tag is the key tag of image.")}</small><Tags tags={form.tags} onChange={(tags) => set("tags", tags)} /></div> },
              { name: "folders", render: () => <Folders folders={form.folders} onChange={(folders) => set("folders", folders)} /> },
              !form.protected_tag && { name: "version_file", label: t("Version file"), className: "mono", required: true, hint: t("The file of this project whose first line is the version.") },
              { name: "prefix", label: t("Prefix"), className: "mono", placeholder: "ee-", hint: t("Written before the version: ee- makes ee-1.2.3.") },
              { name: "enabled", label: t("Enabled"), type: "checkbox" },
            ]} />
        </Modal>
      )}
    </Card>
  );
}
