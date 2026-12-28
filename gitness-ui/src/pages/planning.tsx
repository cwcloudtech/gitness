import { useState } from "react";
import { FiEdit2, FiTrash2 } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, REPORTER } from "../lib/access";
import { api } from "../lib/api";
import { day } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { Issue, Label as LabelData, Milestone as MilestoneData } from "../types";
import { Badge, Card, Empty, Label, Loaded, PageHead, Pager } from "../ui/bits";
import { JsonFiles } from "../ui/json-files";
import { Action, Button, Modal, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import type { FormField } from "../ui/form";
import { ItemRow } from "../ui/lists";
import type { Item, ItemKind } from "../ui/lists";
import { Markdown } from "../ui/Markdown";
import { FilterBox } from "../ui/pickers";
import type { ProjectPage } from "../routes";

/** What the pages of a project and of a group have. */
type PlanningPage = Pick<ProjectPage, "scope" | "at" | "name" | "level" | "iid"> & Partial<Pick<ProjectPage, "project">>;
type CountedLabel = LabelData & { open_issues_count?: number; open_merge_requests_count?: number };

const swatches = ["#009966", "#8fbc8f", "#3cb371", "#00b140", "#013220", "#6699cc", "#0000ff", "#e6e6fa", "#9400d3", "#330066", "#36454f", "#808080", "#dc143c", "#c21e56", "#cd5b45", "#ed9121", "#eee600"];

export function Labels({ project, scope, at, name, level }: PlanningPage) {
  usePage([t("Labels"), name], { crumbs: [[t("Labels")]] });
  const [query, setQuery] = useQuery();
  const [editing, setEditing] = useState<Partial<LabelData> | null>(null);
  const list = usePaged<CountedLabel[]>(`${scope}/labels`, { search: query.get("search"), with_counts: true, per_page: 50 });
  const can = level >= DEVELOPER;
  // The labels of the groups above are changed where they are.
  const own = (l: LabelData) => !project || l.is_project_label !== false;
  const create = can && <Button kind="confirm" onClick={() => setEditing({ color: "#6699cc" })}>{t("New label")}</Button>;
  const defaults = [["bug", "#d9534f"], ["confirmed", "#d9534f"], ["critical", "#d9534f"], ["discussion", "#428bca"], ["documentation", "#f0ad4e"], ["enhancement", "#5cb85c"], ["suggestion", "#428bca"], ["support", "#f0ad4e"]];
  return (
    <>
      <PageHead title={t("Labels")} sub={t("Labels sort the issues and the merge requests, and make the lists of the boards.")}>
        <JsonFiles path={`/v1${scope}/labels`} name="labels" some={!!list.data?.length} title={t("Import labels")} wrong={t("This isn't an export of labels.")} onDone={can ? () => list.reload() : undefined}
          told={(r) => t("Labels added: {created}, replaced: {replaced}, already in the group: {kept}, refused: {errors}", { created: r.created.length, replaced: r.replaced.length, kept: r.kept?.length ?? 0, errors: r.errors.length })} />
        {create}
      </PageHead>
      <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} /></div>
      <Loaded from={list} empty={<Empty title={query.get("search") ? t("No label matches") : t("No label yet")} action={can && !query.get("search") && <div className="actions">{create}<Action run={async () => { for (const [n, color] of defaults) await api.post(`${scope}/labels`, { name: n, color }); list.reload(); }}>{t("Generate a default set of labels")}</Action></div>} />}>
        {(labels) => (
          <ul className="rows">
            {labels.map((l) => (
              <li className="row" key={l.id}>
                <div className="label-cell"><Label label={l} /></div>
                <div className="grow">{l.description && <p>{l.description}</p>}<div className="row-sub muted">{["issues", "merge_requests"].map((k) => <Link key={k} to={`${at}/${k}?label_name[]=${encodeURIComponent(l.name)}`}>{k === "issues" ? t("Issues") : t("Merge requests")}{k === "issues" ? l.open_issues_count != null && ` (${l.open_issues_count})` : l.open_merge_requests_count != null && ` (${l.open_merge_requests_count})`}</Link>)}{!own(l) && <span>{t("From a group")}</span>}</div></div>
                {can && own(l) && <div className="actions"><Button small icon={FiEdit2} title={t("Edit")} aria-label={t("Edit {name}", { name: l.name })} onClick={() => setEditing(l)} /><Action small icon={FiTrash2} title={t("Delete label")} aria-label={t("Delete {name}", { name: l.name })} confirm={t("The label {name} is removed from every issue and merge request.", { name: l.name })} confirmLabel={t("Delete label")} run={async () => { await api.del(`${scope}/labels/${l.id}`); list.reload(); }} /></div>}
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {editing && (
        <Modal title={editing.id ? t("Edit label") : t("New label")} onClose={() => setEditing(null)}>
          <Form values={{ name: editing.name, description: editing.description, color: editing.color }} submit={editing.id ? t("Save changes") : t("Create label")} onCancel={() => setEditing(null)}
            onSubmit={async ({ name: title, ...form }) => { await (editing.id ? api.put(`${scope}/labels/${editing.id}`, { ...form, new_name: title }) : api.post(`${scope}/labels`, { ...form, name: title })); setEditing(null); list.reload(); }}
            fields={(form, set) => [
              { name: "name", label: t("Name"), required: true, autoFocus: true, hint: t("With key::value, an issue has only one label per key.") },
              { name: "description", label: t("Description") },
              { name: "color", label: t("Background color"), required: true, children: (props) => (
                <>
                  <div className="joined"><input type="color" value={/^#[0-9a-f]{6}$/i.test(form.color) ? form.color : "#6699cc"} onChange={(e) => set("color", e.target.value)} aria-label={t("Pick a color")} /><input {...props} pattern="#[0-9a-fA-F]{6}" /></div>
                  <div className="swatches">{swatches.map((c) => <button key={c} type="button" style={{ background: c }} onClick={() => set("color", c)} aria-label={c} title={c} />)}</div>
                </>
              ) },
            ]} />
        </Modal>
      )}
    </>
  );
}

const fields = (): FormField[] => [
  { name: "title", label: t("Title"), required: true, autoFocus: true },
  { name: "start_date", label: t("Start date"), type: "date" },
  { name: "due_date", label: t("Due date"), type: "date" },
  { name: "description", label: t("Description"), type: "textarea", hint: t("Markdown is supported.") },
];

interface EditorProps {
  values?: Partial<MilestoneData>;
  title: string;
  submit: string;
  onSubmit: (form: Partial<MilestoneData>) => unknown;
  onClose: () => void;
}
const Editor = ({ values, title, submit, onSubmit, onClose }: EditorProps) => <Modal title={title} onClose={onClose}><Form values={values} submit={submit} fields={fields()} onCancel={onClose} onSubmit={onSubmit} /></Modal>;

const Dates = ({ of: m }: { of: MilestoneData }) => (m.start_date || m.due_date ? <span>{m.start_date && day(m.start_date)} – {m.due_date && day(m.due_date)}</span> : null);
const isLate = (m: MilestoneData) => m.state === "active" && m.due_date && m.due_date < new Date().toISOString().slice(0, 10);

function Progress({ issues }: { issues: Pick<Issue, "state">[] | Item[] }) {
  const total = issues.length;
  const closed = issues.filter((i) => i.state === "closed").length;
  const pct = total ? Math.round((closed * 100) / total) : 0;
  return <div className="progress"><div role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={t("Progress")}><span style={{ width: `${pct}%` }} /></div><span className="muted">{t("{pct}% complete", { pct })}</span></div>;
}

export function Milestones({ scope, at, name, level }: PlanningPage) {
  usePage([t("Milestones"), name], { crumbs: [[t("Milestones")]] });
  const [query, setQuery] = useQuery();
  const [creating, setCreating] = useState(false);
  const state = query.get("state") || "active";
  const list = usePaged<MilestoneData[]>(`${scope}/milestones`, { state: state === "all" ? "" : state, search: query.get("search") });
  const create = level >= REPORTER && <Button kind="confirm" onClick={() => setCreating(true)}>{t("New milestone")}</Button>;
  return (
    <>
      <PageHead title={t("Milestones")}>{create}</PageHead>
      <Tabs label={t("State")} items={[["active", t("Open")], ["closed", t("Closed")], ["all", t("All")]].map(([k, label]) => ({ label, active: state === k, onClick: () => setQuery({ state: k }) }))} />
      <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} /></div>
      <Loaded from={list} empty={<Empty title={t("No milestone here")} action={create}>{t("A milestone brings issues and merge requests together for a date or a version.")}</Empty>}>
        {(rows) => (
          <ul className="rows">
            {rows.map((m) => (
              <li className="row" key={m.id}>
                <div className="grow"><div className="row-title"><Link to={`${at}/milestones/${m.iid}`}>{m.title}</Link>{m.state === "closed" && <Badge kind="info">{t("Closed")}</Badge>}{isLate(m) && <Badge kind="danger">{t("Expired")}</Badge>}</div><div className="row-sub muted"><Dates of={m} /></div></div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {creating && <Editor title={t("New milestone")} submit={t("Create milestone")} onClose={() => setCreating(false)} onSubmit={async (form) => { await api.post(`${scope}/milestones`, form); setCreating(false); list.reload(); }} />}
    </>
  );
}

export function Milestone({ scope, at, name, iid, level }: PlanningPage) {
  const found = useApi<MilestoneData[]>(`${scope}/milestones`, { iids: [iid] });
  const m = found.data?.[0];
  usePage([m?.title, t("Milestones"), name], { crumbs: [[t("Milestones"), `${at}/milestones`], [m?.title || iid]] });
  const issues = useApi<Item[]>(m && `${scope}/milestones/${m.id}/issues`, { per_page: 100 });
  const requests = useApi<Item[]>(m && `${scope}/milestones/${m.id}/merge_requests`, { per_page: 100 });
  const [editing, setEditing] = useState(false);
  const [tab, setTab] = useState<ItemKind>("issues");
  const navigate = useNavigate();
  const project = scope.startsWith("/projects") ? name : undefined;
  if (!m) return <Loaded from={found.data ? { data: undefined, error: { status: 404 } } : found} />;
  const url = `${scope}/milestones/${m.id}`;
  const list = tab === "issues" ? issues : requests;
  return (
    <>
      <PageHead title={m.title} sub={<><Badge kind={m.state === "active" ? "success" : "info"}>{m.state === "active" ? t("Open") : t("Closed")}</Badge>{isLate(m) && <Badge kind="danger">{t("Expired")}</Badge>} <Dates of={m} /></>}>
        {level >= REPORTER && <><Button onClick={() => setEditing(true)}>{t("Edit")}</Button><Action run={async () => { await api.put(url, { state_event: m.state === "active" ? "close" : "activate" }); found.reload(); }}>{m.state === "active" ? t("Close milestone") : t("Reopen milestone")}</Action><Action confirm={t("The milestone is deleted. Its issues and its merge requests stay.")} done={t("Milestone successfully deleted")} run={async () => { await api.del(url); navigate(`${at}/milestones`); }}>{t("Delete")}</Action></>}
      </PageHead>
      {m.description && <Card><Markdown text={m.description} context={{ project }} /></Card>}
      {issues.data && <Progress issues={issues.data} />}
      <Tabs label={m.title} items={([["issues", t("Issues"), issues.page?.total], ["merge_requests", t("Merge requests"), requests.page?.total]] as [ItemKind, string, number | null | undefined][]).map(([k, label, count]) => ({ label, count, active: tab === k, onClick: () => setTab(k) }))} />
      <Loaded from={list} empty={<Empty title={t("Nothing here")}>{t("Set this milestone on an issue or on a merge request to see it here.")}</Empty>}>{(rows) => <ul className="rows">{rows.map((x) => <ItemRow key={x.id} item={x} kind={tab} project={project} />)}</ul>}</Loaded>
      {editing && <Editor title={t("Edit milestone")} submit={t("Save changes")} values={{ title: m.title, start_date: m.start_date, due_date: m.due_date, description: m.description }} onClose={() => setEditing(false)} onSubmit={async (form) => { await api.put(url, form); setEditing(false); found.reload(); }} />}
    </>
  );
}
