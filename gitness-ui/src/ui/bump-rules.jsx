import { useState } from "react";
import { FiDownload, FiGitBranch, FiPlay, FiPlus, FiTag, FiUpload } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import { useApi, usePaged } from "../lib/useApi";
import { Badge, Card, Label, Loaded, Time } from "./bits";
import { CiBadge } from "./ci";
import { Action, Button, Modal, Select } from "./controls";
import { Field, Form } from "./form";
import { useDebounced } from "./pickers";
import { attempt, toast } from "./toast";

/** The tags of a rule: a cross removes one, + adds others. */
function Tags({ tags, onChange }) {
  const [adding, setAdding] = useState(false);
  const [text, setText] = useState("");
  const [saving, setSaving] = useState(false);
  const change = async (next) => { // one at a time: each one starts from the tags it sees
    setSaving(true);
    await onChange(next);
    setSaving(false);
  };
  const add = () => {
    const more = text.split(/[\s,]+/).filter((x) => x && !tags.includes(x));
    if (more.length) change([...tags, ...new Set(more)]);
    setText("");
    setAdding(false);
  };
  return (
    <div className="badges" inert={saving}>
      {tags.map((x) => <Label key={x} label={{ name: x }} onRemove={() => change(tags.filter((y) => y !== x))} />)}
      {adding
        ? <input className="mono bump-tag" value={text} autoFocus autoComplete="off" spellCheck={false} aria-label={t("Add a tag")} placeholder="app_image_tag" onChange={(e) => setText(e.target.value)} onBlur={add}
            onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); add(); } else if (e.key === "Escape") { e.stopPropagation(); setText(""); setAdding(false); } }} />
        : <Button small kind="ghost" icon={FiPlus} title={t("Add a tag")} aria-label={t("Add a tag")} onClick={() => setAdding(true)} />}
    </div>
  );
}

function Folders({ folders, onChange }) {
  const set = (i, change) => onChange(folders.map((f, j) => (j === i ? { ...f, ...change } : f)));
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

/** The branch of the other repository: one of the protected ones, which its server gives. */
function TargetBranch({ project, form, onChange }) {
  const [git, variable] = [useDebounced(form.git.trim(), 600), useDebounced(form.variable.trim(), 600)];
  const found = useApi(git && variable ? `/v1/projects/${project.id}/bump-rules-branches` : null, { git, variable, protocol: form.protocol });
  const { branches = [], default_branch: main, protected: known } = found.data || {};
  const hint = !git || !variable ? t("Give the repository and its variable first: its protected branches are listed here.")
    : found.loading ? `${t("Loading")}…`
    : found.error ? found.error.message
    : known ? t("Only the protected branches of the repository are listed.")
    : t("This server doesn't tell which branches are protected: pick one, or type its name.");
  return (
    <Field label={t("Branch to bump")} hint={hint}>
      {({ id, "aria-describedby": described }) => (
        <Select id={id} aria-describedby={described} search free={!known} value={form.target_branch} onChange={onChange}
          options={[["", main ? t("The default one ({name})", { name: main }) : t("The default one")], ...[...new Set([form.target_branch, ...branches].filter(Boolean))].map((b) => [b, b])]} />
      )}
    </Field>
  );
}

const states = () => ({ running: ["info", t("Running")], success: ["success", t("Bumped")], unchanged: ["neutral", t("Up to date")], failed: ["danger", t("Failed")] });

function Last({ rule: r, project }) {
  if (!r.last_status) return <span className="muted">{t("Never")}</span>;
  const [kind, text] = states()[r.last_status];
  return (
    <>
      <div className="badges"><Badge kind={kind}>{text}</Badge>{r.last_version && <span className="mono">{r.last_version}</span>}</div>
      <small className="muted">{r.last_pipeline_id ? <Link to={`/${project.path_with_namespace}/-/pipelines/${r.last_pipeline_id}`}>#{r.last_pipeline_id}</Link> : r.last_sha && <Link className="mono" to={`/${project.path_with_namespace}/-/commit/${r.last_sha}`}>{r.last_sha.slice(0, 8)}</Link>} <Time at={r.last_at} /></small>
      {r.last_error && <p className="danger-text">{r.last_error}</p>}
    </>
  );
}

/** What a rule follows: a protected branch, or protected tags. */
const Kind = ({ tag }) => <Badge kind={tag ? "neutral" : "info"} icon={tag ? FiTag : FiGitBranch}>{tag ? t("Tag") : t("Branch")}</Badge>;

/** Bumps now. When the last pipeline isn't all green, a dialog asks first. */
function Play({ rule: r, path, project, onStart }) {
  const [asking, setAsking] = useState(null);
  const run = async (force) => {
    try {
      onStart(await api.post(`${path}/${r.id}/run`, force ? { force } : {}));
      toast.ok(t("Bump successfully started"));
    } catch (e) {
      if (e.status !== 409 || e.data?.pipeline_status === undefined) throw e;
      setAsking(e.data);
      return;
    }
    setAsking(null);
  };
  const { pipeline_id: id, pipeline_status: status, ref } = asking || {};
  const tag = !!r.protected_tag;
  const title = t(tag ? "Bump now, from the tag which has the latest version" : "Bump now, from the last commit of the branch");
  return (
    <>
      <Action small icon={FiPlay} title={title} aria-label={title} disabled={r.last_status === "running" || undefined} done="" run={() => run(false)} />
      {asking && (
        <Modal title={t("Bump even so?")} onClose={() => setAsking(null)}
          footer={<><Button onClick={() => setAsking(null)}>{t("Cancel")}</Button><Action kind="danger" done="" autoFocus run={() => run(true)}>{t("Bump even so")}</Action></>}>
          <p className="badges"><Kind tag={tag} /><span className="mono">{ref}</span>{id && <><Link to={`/${project.path_with_namespace}/-/pipelines/${id}`}>#{id}</Link> <CiBadge status={status} /></>}</p>
          <p>{id ? t("Its pipeline isn't all green. The version may not have all its images.") : t("It has no pipeline. The version may not have all its images.")}</p>
        </Modal>
      )}
    </>
  );
}

const fresh = (branches = [], main) => ({ name: "", enabled: true, branch: branches.includes(main) ? main : branches[0] || "", protected_tag: "", protocol: "git", git: "", variable: "", target_branch: "", file: "", version_file: "VERSION", prefix: "", tags: [], folders: [] });

/** The version of the project, written in the repositories of its deployments once a pipeline is all green. */
export function BumpRules({ project, scope }) {
  const path = `/v1/projects/${project.id}/bump-rules`;
  const [running, setRunning] = useState(false);
  const list = usePaged(path, { per_page: 100 }, { poll: running && 3000 });
  const variables = useApi(`${scope}/variables`, { per_page: 100 });
  const guarded = useApi(`${scope}/protected_branches`, { per_page: 100 });
  const branches = (guarded.data || []).map((b) => b.name);
  const guardedTags = useApi(`${scope}/protected_tags`, { per_page: 100 });
  const tagNames = (guardedTags.data || []).map((x) => x.name);
  // What a rule may follow, the branches first: the value of a choice begins with its kind.
  const refs = (form) => [
    ...[...new Set([form.branch, ...branches].filter(Boolean))].map((b) => [`branch:${b}`, b, <Kind key="kind" />]),
    ...[...new Set([form.protected_tag, ...tagNames].filter(Boolean))].map((x) => [`tag:${x}`, x, <Kind key="kind" tag />]),
  ];
  const [editing, setEditing] = useState(null);
  const [picked, setPicked] = useState([]);
  const rules = list.data || [];
  const busy = rules.some((r) => r.last_status === "running");
  if (busy !== running) setRunning(busy);
  const chosen = picked.filter((id) => rules.some((r) => r.id === id));

  const replace = (rule) => list.setData((rows) => rows.map((x) => (x.id === rule.id ? rule : x)));
  const change = async (r, body, done) => {
    const saved = await attempt(() => api.put(`${path}/${r.id}`, body), done);
    if (saved) replace(saved.value);
  };
  const save = async (form) => {
    await (editing.id ? api.put(`${path}/${editing.id}`, form) : api.post(path, form));
    setEditing(null);
    list.reload();
  };
  const exportRules = async () => {
    const data = await api.get(`${path}-export`, chosen.length ? { ids: chosen.join(",") } : undefined);
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2) + "\n"], { type: "application/json" }));
    a.download = "gitness_bump_rules.json";
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  const importRules = (file) => attempt(async () => {
    let data;
    try {
      data = JSON.parse(await file.text());
    } catch { /* told below */ }
    if (!Array.isArray(data?.bump_rules)) throw new Error(t("This isn't an export of bump rules."));
    const r = await api.post(`${path}-import`, { bump_rules: data.bump_rules });
    toast.ok(t("Rules added: {created}, replaced: {replaced}, refused: {errors}", { created: r.created.length, replaced: r.replaced.length, errors: r.errors.length }));
    r.errors.forEach((e) => toast.error(`${e.name || `#${e.index + 1}`}: ${e.error}`));
    list.reload();
  }, "");

  return (
    <Card id="bump-rules" title={t("GitOps bump rules")} sub={t("When a pipeline of the branch or of the tag is all green, the version of the project is written in the repository of a deployment.")} flush
      actions={<>
        {rules.length > 0 && <Action small icon={FiDownload} done="" run={exportRules}>{chosen.length ? tn(chosen.length, "Export {n} rule", "Export {n} rules") : t("Export")}</Action>}
        <span className="btn btn-default btn-sm pick-file"><FiUpload aria-hidden />{t("Import")}<input type="file" accept=".json,application/json" aria-label={t("Import bump rules")} onChange={(e) => { const [file] = e.target.files; e.target.value = ""; if (file) importRules(file); }} /></span>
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
                  <td className="value"><Badge kind="neutral">{r.protocol}</Badge> <span className="mono">{r.git}</span><div><small className="muted mono">$$CREDS = {r.variable}{r.target_branch && ` · ${r.target_branch}`}</small></div>{r.file && <small className="mono">{r.file}</small>}</td>
                  <td><Tags tags={r.tags} onChange={(tags) => change(r, { tags }, t("Tags successfully saved"))} /></td>
                  <td>{r.folders.map((f, i) => <div key={i} className="mono"><small>{f.source} → {f.target}</small></div>)}</td>
                  <td><Last rule={r} project={project} /></td>
                  <td className="nowrap"><div className="actions"><Play rule={r} path={path} project={project} onStart={replace} /><Button small onClick={() => setEditing(r)}>{t("Edit")}</Button><Action small confirm={t("The rule {name} is deleted. The other repository stays as it is.", { name: r.name })} done={t("Bump rule successfully deleted")} run={async () => { await api.del(`${path}/${r.id}`); list.reload(); }}>{t("Delete")}</Action></div></td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </Loaded>
      {editing && (
        <Modal wide title={editing.id ? t("Edit bump rule") : t("Add bump rule")} onClose={() => setEditing(null)}>
          <datalist id="bump-variables">{(variables.data || []).map((v) => <option key={`${v.key}${v.environment_scope}`} value={v.key} />)}</datalist>
          <Form submit={editing.id ? t("Save changes") : t("Add bump rule")} done={t("Bump rule successfully saved")} onCancel={() => setEditing(null)} onSubmit={save}
            values={Object.fromEntries(Object.keys(fresh()).map((k) => [k, editing[k]]))}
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
              { name: "target_branch", render: () => <TargetBranch project={project} form={form} onChange={(v) => set("target_branch", v)} /> },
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
