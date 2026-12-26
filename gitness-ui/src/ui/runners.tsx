import { useState } from "react";
import { FiPause, FiPlay, FiX } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import { usePaged, useQuery } from "../lib/useApi";
import type { Runner as ApiRunner, RunnerToken, User, With } from "../types";
import { Alert, Badge, Card, Empty, Loaded, Pager, Time } from "./bits";
import { Action, Button, CopyField, Modal, Select } from "./controls";
import type { Option } from "./controls";
import { CiIcon } from "./ci";
import { Form } from "./form";
import type { FormField } from "./form";
import { FilterBox, Picker, UserPicker } from "./pickers";
import { attempt } from "./toast";

/** A project or a group which a runner works for: only a group has a full_path. */
export interface RunnerOwner {
  id: number;
  name: string;
  web_url: string;
  path_with_namespace?: string;
  full_path?: string;
}
export interface RunningJob {
  id: number;
  name: string;
  /** Its path. */
  project: string;
  started_at: string | null;
  web_url: string;
  pipeline: { id: number; web_url: string };
}
/** A runner. The lists don't give all its details. */
export type Runner = With<ApiRunner, {
  running_jobs?: RunningJob[];
  ip_address?: string | null;
  created_at?: string;
  created_by?: User | null;
  contacted_at?: string | null;
  version?: string | null;
  platform?: string | null;
  architecture?: string | null;
  run_untagged?: boolean;
  locked?: boolean;
  maximum_timeout?: number | null;
  projects?: RunnerOwner[];
  groups?: RunnerOwner[];
}>;
/** The form of a runner: a field which was never written isn't there. */
interface RunnerForm {
  description?: string;
  tag_list?: string;
  run_untagged?: boolean;
  locked?: boolean;
  maximum_timeout?: string | number;
}

export const kinds = (): Record<Runner["runner_type"], string> => ({ instance_type: t("Instance"), group_type: t("Group"), project_type: t("Project") });
/** The last contact. Being paused is something else, with its own badge. */
export const state = ({ status, contact_status = status }: { status?: string; contact_status?: string }): [kind: string, text: string] => (contact_status === "online" ? ["success", t("Online")] : contact_status === "never_contacted" ? ["warning", t("Never contacted")] : contact_status === "stale" ? ["danger", t("Stale")] : ["neutral", t("Offline")]);

/** The projects, or the groups, that a runner works for. It keeps at least one. */
export function Owners({ runner, onChange }: { runner: Runner; onChange: (runner: Runner) => void }) {
  const group = runner.runner_type === "group_type";
  const owners = (group ? runner.groups : runner.projects) || [];
  const nameOf = (x: RunnerOwner) => (group ? x.full_path! : x.path_with_namespace!);
  const at = (x: RunnerOwner) => (group ? `/v1/groups/${x.id}/runners` : `/projects/${x.id}/runners`);
  const change = async (call: Promise<unknown>) => {
    await call;
    onChange(await api.get<Runner>(`/runners/${runner.id}`));
  };
  return (
    <Card title={group ? t("Assigned groups") : t("Assigned projects")} count={owners.length} flush actions={(
      <Picker small align="right" label={group ? t("Add a group") : t("Add a project")} path={group ? "/groups" : "/projects"} params={group ? { min_access_level: 50 } : { min_access_level: 40, simple: true }}
        render={nameOf} value={owners.map((x) => x.id)} onPick={(x: RunnerOwner) => !owners.some((o) => o.id === x.id) && attempt(() => change(api.post(at(x), { runner_id: runner.id })), group ? t("Group successfully added") : t("Project successfully added"))} />
    )}>
      <ul className="rows">
        {owners.map((x) => (
          <li className="row" key={x.id}>
            <Link className="grow" to={group ? `/groups/${x.full_path}` : `/${x.path_with_namespace}`}>{nameOf(x)}</Link>
            {owners.length > 1 && <Action small icon={FiX} title={t("Remove")} done={group ? t("Group successfully removed") : t("Project successfully removed")} aria-label={t("Remove {name}", { name: nameOf(x) })} run={() => change(api.del(`${at(x)}/${runner.id}`))} />}
          </li>
        ))}
      </ul>
    </Card>
  );
}

const fields = (): FormField<RunnerForm>[] => [
  { name: "description", label: t("Runner description"), autoFocus: true },
  { name: "tag_list", label: t("Tags"), placeholder: "docker, linux", hint: t("Separated by commas. The runner only takes the jobs which have the same tags.") },
  { name: "run_untagged", label: t("Run untagged jobs"), type: "checkbox" },
  { name: "locked", label: t("Lock to current projects"), type: "checkbox" },
  { name: "maximum_timeout", label: t("Maximum job timeout"), type: "number", min: 600, hint: t("In seconds, at least 600.") },
];

interface RunnerActionsProps {
  runner: Runner;
  small?: boolean;
  onChange: () => void;
  onDelete: () => void;
}

/** Pause, edit and delete. `onChange` follows a change, `onDelete` the end of the runner. */
export function RunnerActions({ runner: r, small, onChange, onDelete }: RunnerActionsProps) {
  const [editing, setEditing] = useState<Runner | null>(null);
  const save = async (body: object) => {
    await api.put(`/runners/${r.id}`, body);
    onChange();
  };
  return (
    <>
      <Action small={small} icon={r.paused ? FiPlay : FiPause} title={r.paused ? t("Resume") : t("Pause")} done={r.paused ? t("Runner successfully resumed") : t("Runner successfully paused")} aria-label={`${r.paused ? t("Resume") : t("Pause")} #${r.id}`} run={() => save({ paused: !r.paused })} />
      <Button small={small} onClick={async () => setEditing(await api.get<Runner>(`/runners/${r.id}`).catch(() => r))}>{t("Edit")}</Button>
      <Action small={small} confirm={t("The runner #{id} can't take any job anymore.", { id: r.id })} done={t("Runner successfully deleted")} run={async () => { await api.del(`/runners/${r.id}`); onDelete(); }}>{t("Delete")}</Action>
      {editing && <Modal title={t("Edit runner #{id}", { id: editing.id })} onClose={() => { setEditing(null); onChange(); }}><Form<RunnerForm> values={{ description: editing.description || "", tag_list: (editing.tag_list || []).join(", "), run_untagged: editing.run_untagged, locked: editing.locked, maximum_timeout: editing.maximum_timeout || "" }} onCancel={() => setEditing(null)} fields={fields()}
        onSubmit={async (form) => { await save({ ...form, tag_list: form.tag_list!.split(",").map((x) => x.trim()).filter(Boolean), maximum_timeout: form.maximum_timeout ? Number(form.maximum_timeout) : null }); setEditing(null); }} />
        {editing.runner_type !== "instance_type" && editing.projects && <Owners runner={editing} onChange={setEditing} />}</Modal>}
    </>
  );
}

const filters = ["search", "type", "status", "paused", "version_prefix", "creator_username"];

interface RunnersProps {
  path: string;
  owner: { runner_type: Runner["runner_type"]; project_id?: number; group_id?: number };
  to?: string;
  admin?: boolean;
  filtered?: boolean;
}

/** The runners of a project, a group or everywhere. `owner`: what a new one belongs to. `to`: the address of their pages. */
export function Runners({ path, owner, to, admin, filtered = admin }: RunnersProps) {
  const [query, setQuery] = useQuery();
  const tags = query.getAll("tag_list");
  const creator = query.get("creator_username");
  const toggle = (tag: string) => setQuery({ tag_list: tags.includes(tag) ? tags.filter((x) => x !== tag) : [...tags, tag] });
  const list = usePaged<Runner[]>(path, filtered ? { ...Object.fromEntries(filters.map((k) => [k, query.get(k)])), tag_list: tags.join(",") } : {}, { poll: 10000 });
  const [creating, setCreating] = useState(false);
  const [made, setMade] = useState<RunnerToken | null>(null);
  const create = async (form: RunnerForm) => {
    setMade(await api.post<RunnerToken>("/user/runners", { ...owner, ...form, tag_list: (form.tag_list || "").split(",").map((x) => x.trim()).filter(Boolean), maximum_timeout: form.maximum_timeout ? Number(form.maximum_timeout) : undefined }));
    setCreating(false);
    list.reload();
  };
  const own = (r: Runner) => admin || r.runner_type === owner.runner_type;
  return (
    <Card title={t("Runners")} sub={t("They run the jobs. An official gitlab-runner works as well as gitness-runner.")} count={list.page?.total} flush actions={<Button small kind="confirm" onClick={() => setCreating(true)}>{t("New runner")}</Button>}>
      {filtered && <div className="filters pad">
        <FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Search or filter results…")} />
        {admin && <Picker path="/v1/runners/tags" label={t("Tags")} many keyOf={(x) => x} value={tags} render={(x) => x} onPick={toggle} />}
        <Select aria-label={t("Type")} value={query.get("type")} onChange={(type) => setQuery({ type })} options={[["", t("Every type")], ...Object.entries(kinds())]} />
        <Select aria-label={t("Status")} value={query.get("status")} onChange={(status) => setQuery({ status })} options={[["", t("Every status")], ...["online", "offline", "stale", "never_contacted"].map((s): Option => [s, state({ status: s })[1]])]} />
        <Select aria-label={t("Paused")} value={query.get("paused")} onChange={(paused) => setQuery({ paused })} options={[["", t("Paused or not")], ["true", t("Paused")], ["false", t("Not paused")]]} />
        <UserPicker label={t("Creator")} onPick={(u) => setQuery({ creator_username: u.username })} />
        <FilterBox value={query.get("version_prefix") || ""} onChange={(version_prefix) => setQuery({ version_prefix })} placeholder={t("Beginning of the version")} />
      </div>}
      {filtered && (tags.length > 0 || creator) && <div className="badges picked-filters pad">
        {tags.map((x) => <Badge kind="info" key={x}>{x} <button type="button" className="icon-btn" onClick={() => toggle(x)} aria-label={t("Remove {name}", { name: x })}><FiX /></button></Badge>)}
        {creator && <Badge>{t("Creator")}: {creator} <button type="button" className="icon-btn" onClick={() => setQuery({ creator_username: "" })} aria-label={t("Remove {name}", { name: t("Creator") })}><FiX /></button></Badge>}
        <Button small kind="ghost" onClick={() => setQuery({ tag_list: [], creator_username: "" })}>{t("Clear")}</Button>
      </div>}
      <Loaded from={list} lines={3} empty={filtered && (tags.length > 0 || filters.some((k) => query.get(k))) ? <Empty title={t("Nothing found")} /> : <Empty title={t("No runner here")}>{t("Without a runner, the jobs stay pending.")}</Empty>}>
        {(rows) => (
          <ul className="rows">
            {rows.map((r) => {
              const [kind, text] = state(r);
              return (
                <li className="row" key={r.id}>
                  <Badge kind={kind}>{text}</Badge>
                  <div className="grow"><div className="row-title">{to && r.user_is_owner ? <Link to={`${to}/${r.id}`}>#{r.id} {r.description || r.name}</Link> : <><strong>#{r.id}</strong> {r.description || r.name}</>}<Badge>{kinds()[r.runner_type] || r.runner_type}</Badge>{r.paused && <Badge kind="warning">{t("Paused")}</Badge>}{r.tag_list?.map((x) => <Badge kind="info" key={x}>{x}</Badge>)}</div><div className="row-sub muted">{r.version && <span>{r.version}</span>}{r.ip_address && <span>{r.ip_address}</span>}{r.contacted_at && <span>{t("last contact")} <Time at={r.contacted_at} /></span>}</div>
                    {r.running_jobs?.map((j) => (
                      <div className="row-sub" key={j.id}><CiIcon status="running" size={16} /><Link to={`/${j.project}/-/jobs/${j.id}`}>{j.name}</Link><Link to={`/${j.project}/-/pipelines/${j.pipeline.id}`}>{t("Pipeline")} #{j.pipeline.id}</Link><Link to={`/${j.project}`}>{j.project}</Link>{j.started_at && <span className="muted"><Time at={j.started_at} /></span>}</div>
                    ))}
                  </div>
                  {own(r) && <div className="actions"><RunnerActions small runner={r} onChange={list.reload} onDelete={list.reload} /></div>}
                </li>
              );
            })}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {creating && <Modal title={t("New runner")} onClose={() => setCreating(false)}><Form submit={t("Create runner")} onCancel={() => setCreating(false)} onSubmit={create} fields={fields().filter((f) => f.name !== "locked" || owner.runner_type === "project_type")} /></Modal>}
      {made && (
        <Modal wide title={t("Register the runner")} onClose={() => setMade(null)}>
          <Alert kind="warning">{t("Copy the token now: it isn't shown again.")}</Alert>
          <CopyField label={t("Runner authentication token")} value={made.token} />
          <CopyField label={t("With gitlab-runner")} value={`gitlab-runner register --non-interactive --url ${window.location.origin} --token ${made.token} --executor docker --docker-image alpine:latest`} />
        </Modal>
      )}
    </Card>
  );
}
