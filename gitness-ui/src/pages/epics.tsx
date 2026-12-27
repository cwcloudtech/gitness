import { useCallback, useEffect, useState } from "react";
import type { ReactNode } from "react";
import { FiCheck, FiChevronDown, FiChevronRight, FiCornerDownRight, FiEyeOff, FiFileText, FiLayers, FiX } from "react-icons/fi";
import { LuUnlink } from "react-icons/lu";
import { Link, useNavigate } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, OWNER, PLANNER } from "../lib/access";
import { api, getAll } from "../lib/api";
import type { Params, Problem } from "../lib/api";
import { epicPath, progressOf, whenOf } from "../lib/epics";
import { day, localPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { Epic as EpicData, Issue, Label as LabelData, Project } from "../types";
import { Badge, Card, Empty, Label, Loaded, Members, PageHead, Pager, Skeleton, Time, UserLink } from "../ui/bits";
import { Action, Button, CopyButton, Dropdown, MenuItem, Modal, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import { EpicPicker, FilterBox, LabelPicker, Picker } from "../ui/pickers";
import { Roadmap as Timeline } from "../ui/roadmap";
import { Block, None } from "../ui/sidebar";
import { attempt, toast } from "../ui/toast";
import type { GroupPage } from "../routes";
import { Description } from "./issues";

/** Reads all the pages of a list, again each time `version` changes. */
function useAll<T>(path: string, params: Params, version = 0) {
  const [state, setState] = useState<{ key?: string; data?: T[]; error?: Problem }>({});
  const key = JSON.stringify([path, params]);
  useEffect(() => {
    let left = false;
    getAll<T>(path, params, 20).then((data) => !left && setState({ key, data }), (error: Problem) => !left && setState({ key, error }));
    return () => void (left = true);
  }, [key, version]);
  const now = state.key === key ? state : {};
  return { data: now.data, error: now.error, loading: !now.data && !now.error };
}

const Meter = ({ epic }: { epic: EpicData }) => {
  const { done, total, pct } = progressOf(epic);
  if (!total) return null;
  return <div className="progress"><div role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={t("Progress")}><span style={{ width: `${pct}%` }} /></div><span className="muted">{t("{done} of {total} done", { done, total })}</span></div>;
};

const Counts = ({ epic: { descendant_counts: n } }: { epic: EpicData }) => {
  const [epics, issues] = [n.opened_epics + n.closed_epics, n.opened_issues + n.closed_issues];
  return <>{epics > 0 && <span className="icon-line" title={tn(epics, "{n} epic", "{n} epics")}><FiLayers aria-hidden /> {epics}</span>}{issues > 0 && <span className="icon-line" title={tn(issues, "{n} issue", "{n} issues")}><FiFileText aria-hidden /> {issues}</span>}</>;
};

const State = ({ open }: { open: boolean }) => <Badge kind={open ? "success" : "info"}>{open ? t("Open") : t("Closed")}</Badge>;
const Secret = () => <Badge kind="warning" icon={FiEyeOff}>{t("Confidential")}</Badge>;

/** The form of a new epic. `path`: a group, or an epic to put it in. */
const NewEpic = ({ path, onClose, onDone }: { path: string; onClose: () => void; onDone: (epic: EpicData) => void }) => (
  <Modal title={t("New epic")} onClose={onClose}>
    <Form submit={t("Create epic")} onCancel={onClose} onSubmit={async (form) => onDone(await api.post<EpicData>(`${path}/epics`, Object.fromEntries(Object.entries(form).filter(([, v]) => v !== ""))))}
      fields={[
        { name: "title", label: t("Title"), required: true, autoFocus: true, maxLength: 255 },
        { name: "start_date_fixed", label: t("Start date"), type: "date", hint: t("Without a date, the epic takes the ones of its children.") },
        { name: "due_date_fixed", label: t("Due date"), type: "date" },
        { name: "description", label: t("Description"), type: "textarea", hint: t("Markdown is supported.") },
        { name: "confidential", label: t("This epic is confidential"), type: "checkbox", hint: t("Only the members of the group who are at least Planner can see it.") },
      ]} />
  </Modal>
);

/** The list of the epics of a group, and the same ones over time. */
function EpicsPage({ scope, at, name, level, roadmap }: GroupPage & { roadmap?: boolean }) {
  const title = roadmap ? t("Roadmap") : t("Epics");
  usePage([title, name], { crumbs: [[title]] });
  const [query, setQuery] = useQuery();
  const [creating, setCreating] = useState(false);
  const navigate = useNavigate();
  const search = query.get("search") || "";
  const state = query.get("state") || (roadmap ? "all" : "opened");
  const create = level >= PLANNER && <Button kind="confirm" onClick={() => setCreating(true)}>{t("New epic")}</Button>;
  const empty = <Empty title={search ? t("No epic matches") : t("No epic here")} action={!search && create}>{t("An epic brings together issues and other epics, over several projects.")}</Empty>;
  const kept = search ? `?search=${encodeURIComponent(search)}` : "";
  return (
    <>
      <PageHead title={title}>{create}</PageHead>
      <Tabs label={t("View")} items={[{ label: t("List"), active: !roadmap, to: `${at}/epics${kept}` }, { label: t("Roadmap"), active: !!roadmap, to: `${at}/roadmap${kept}` }]} />
      <div className="filters">
        <FilterBox value={search} onChange={(text) => setQuery({ search: text })} />
        <div className="segmented" role="group" aria-label={t("State")}>{[["opened", t("Open")], ["closed", t("Closed")], ["all", t("All")]].map(([k, label]) => <button key={k} type="button" aria-pressed={state === k} onClick={() => setQuery({ state: k })}>{label}</button>)}</div>
      </div>
      {roadmap ? <Chart scope={scope} params={{ state, search }} empty={empty} /> : <List scope={scope} params={{ state, search }} empty={empty} />}
      {creating && <NewEpic path={scope} onClose={() => setCreating(false)} onDone={(e) => navigate(epicPath(e))} />}
    </>
  );
}

export const Epics = (page: GroupPage) => <EpicsPage {...page} />;
export const Roadmap = (page: GroupPage) => <EpicsPage {...page} roadmap />;

interface ViewProps {
  scope: string;
  params: Params;
  empty: ReactNode;
}
function Chart({ scope, params, empty }: ViewProps) {
  const list = useAll<EpicData>(`${scope}/epics`, params);
  return <Loaded from={list} empty={empty}>{(epics) => <Timeline epics={epics} />}</Loaded>;
}

function List({ scope, params, empty }: ViewProps) {
  const list = usePaged<EpicData[]>(`${scope}/epics`, params);
  const labels = useApi<LabelData[]>(`${scope}/labels`, { per_page: 100 }).data || [];
  return (
    <>
      <Loaded from={list} empty={empty}>
        {(epics) => (
          <ul className="rows">
            {epics.map((e) => (
              <li className="row" key={e.id}>
                <div className="grow">
                  <div className="row-title"><Link to={epicPath(e)}>{e.title}</Link>{e.state === "closed" && <State open={false} />}{e.confidential && <Secret />}{e.labels.map((l) => <Label key={l} label={labels.find((x) => x.name === l) || l} />)}</div>
                  <div className="row-sub muted"><span>{e.references?.relative}</span>{e.parent && <Link className="icon-line" title={t("Parent epic")} to={localPath(e.parent.url)}><FiCornerDownRight aria-hidden /> <span className="ellipsis">{e.parent.title}</span></Link>}<span>{whenOf(e)}</span><Counts epic={e} /></div>
                </div>
                <Meter epic={e} />
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

const closeText = (epic: EpicData) => {
  const { opened_epics: epics, opened_issues: issues } = epic.descendant_counts;
  if (!epics && !issues) return null;
  const what = [epics && tn(epics, "{n} epic", "{n} epics"), issues && tn(issues, "{n} issue", "{n} issues")].filter(Boolean).join(", ");
  return (
    <>
      <p>{t("Closing {title} also closes everything still open inside: {what}.", { title: epic.title, what })}</p>
      <p><b>{t("Reopening the epic doesn't reopen its children: each one has to be reopened on its own.")}</b></p>
    </>
  );
};

/** Closes an epic with everything inside. */
const closeEpic = async (epic: EpicData) => {
  const res = await api.post<{ still_open: number }>(`/v1/groups/${epic.group_id}/epics/${epic.iid}/close`);
  if (res.still_open) toast.error(tn(res.still_open, "{n} item inside stays open: you can't close it.", "{n} items inside stay open: you can't close them."));
};
const reopenEpic = (epic: EpicData) => api.put(`/groups/${epic.group_id}/epics/${epic.iid}`, { state_event: "reopen" });

interface AskProps {
  epic: EpicData;
  onClose: () => void;
  onDone: () => void;
}
function AskClose({ epic, onClose, onDone }: AskProps) {
  const [busy, setBusy] = useState(false);
  const go = async () => {
    setBusy(true);
    const res = await attempt(async () => { await closeEpic(epic); return true; }, t("Epic successfully closed"));
    setBusy(false);
    if (!res) return;
    onClose();
    onDone();
  };
  return <Modal title={t("Close epic")} onClose={onClose} footer={<><Button onClick={onClose}>{t("Cancel")}</Button><Button kind="danger" busy={busy} onClick={go} autoFocus>{t("Close everything")}</Button></>}>{closeText(epic)}</Modal>;
}

/** The round button of a child: a red cross while it's to do, a green check once it's done. */
function DoneButton({ done, title, onClick, disabled }: { done: boolean; title: string; onClick: () => unknown; disabled: boolean }) {
  const [busy, setBusy] = useState(false);
  const label = done ? t("Done. Reopen {title}", { title }) : t("Not done. Close {title}", { title });
  return <button type="button" className={`done-btn${done ? " done" : ""}`} aria-pressed={done} aria-label={label} title={disabled ? (done ? t("Done") : t("To do")) : label} disabled={disabled || busy} onClick={async () => { setBusy(true); await onClick(); setBusy(false); }}><FiX className="cross" aria-hidden /><FiCheck className="check" aria-hidden /></button>;
}

interface TreeProps {
  epic: Pick<EpicData, "group_id" | "iid">;
  can: boolean;
  version: number;
  onChange: () => void;
  empty?: ReactNode;
}
/** The epics and the issues of an epic. An epic opens on its own ones. */
function Tree({ epic, can, version, onChange, empty }: TreeProps) {
  const path = `/groups/${epic.group_id}/epics/${epic.iid}`;
  const epics = useAll<EpicData>(`${path}/epics`, {}, version);
  const issues = useAll<Issue>(`${path}/issues`, {}, version);
  const [open, setOpen] = useState<number[]>([]);
  const [asking, setAsking] = useState<EpicData | null>(null);
  if (!epics.data || !issues.data) return epics.error || issues.error ? <Loaded from={{ data: undefined, error: epics.error || issues.error }} /> : <Skeleton lines={3} />;
  if (!epics.data.length && !issues.data.length) return <>{empty}</>;
  const change = async (run: () => unknown, done: string) => { await attempt(run, done); onChange(); };
  return (
    <>
    <ul className="epic-tree">
      {epics.data.map((e) => {
        const inside = progressOf(e).total > 0;
        const shown = open.includes(e.id);
        const done = e.state === "closed";
        return (
          <li key={`e${e.id}`}>
            <div className="epic-child">
              {inside ? <button type="button" className="icon-btn" aria-expanded={shown} aria-label={t("Show what is in {title}", { title: e.title })} onClick={() => setOpen(shown ? open.filter((x) => x !== e.id) : [...open, e.id])}>{shown ? <FiChevronDown /> : <FiChevronRight />}</button> : <span className="fold" />}
              <DoneButton done={done} title={e.title} disabled={!can} onClick={() => (done ? change(() => reopenEpic(e), t("Epic successfully reopened")) : closeText(e) ? setAsking(e) : change(() => closeEpic(e), t("Epic successfully closed")))} />
              <FiLayers className="kind" aria-label={t("Epic")} />
              <div className="grow"><div className="row-title"><Link className={done ? "over" : undefined} to={epicPath(e)}>{e.title}</Link>{e.confidential && <Secret />}</div><div className="row-sub muted"><span>{e.reference}</span><Counts epic={e} /><span>{whenOf(e)}</span></div></div>
              <span className="desktop-only"><Meter epic={e} /></span>
              {can && <Action small kind="ghost" icon={LuUnlink} title={t("Remove from the epic")} aria-label={t("Remove {title} from the epic", { title: e.title })} done={t("Epic successfully removed")} run={async () => { await api.del(`${path}/epics/${e.id}`); onChange(); }} />}
            </div>
            {shown && <Tree epic={e} can={can} version={version} onChange={onChange} />}
          </li>
        );
      })}
      {issues.data.map((i) => {
        const done = i.state === "closed";
        const url = `/projects/${i.project_id}/issues/${i.iid}`;
        return (
          <li key={`i${i.id}`}>
            <div className="epic-child">
              <span className="fold" />
              <DoneButton done={done} title={i.title} disabled={!can} onClick={() => change(() => api.put(url, { state_event: done ? "reopen" : "close" }), done ? t("Issue successfully reopened") : t("Issue successfully closed"))} />
              <FiFileText className="kind" aria-label={t("Issue")} />
              <div className="grow"><div className="row-title"><Link className={done ? "over" : undefined} to={localPath(i.web_url)}>{i.title}</Link>{i.confidential && <Secret />}</div><div className="row-sub muted"><span>{i.references?.full}</span>{i.milestone && <span>{i.milestone.title}</span>}{i.due_date && <span>{t("Until {date}", { date: day(i.due_date) })}</span>}</div></div>
              {i.assignees.length > 0 && <Members list={i.assignees} />}
              {can && <Action small kind="ghost" icon={LuUnlink} title={t("Remove from the epic")} aria-label={t("Remove {title} from the epic", { title: i.title })} done={t("Issue successfully removed")} run={async () => { await api.put(url, { epic_id: 0 }); onChange(); }} />}
            </div>
          </li>
        );
      })}
    </ul>
    {asking && <AskClose epic={asking} onClose={() => setAsking(null)} onDone={onChange} />}
    </>
  );
}

function NewIssue({ epic, onClose, onDone }: AskProps) {
  const projects = useApi<Project[]>(`/groups/${epic.group_id}/projects`, { include_subgroups: true, per_page: 100, simple: true, archived: false }).data;
  if (!projects) return null;
  return (
    <Modal title={t("New issue")} onClose={onClose}>
      <Form submit={t("Create issue")} onCancel={onClose} values={{ project_id: projects[0]?.id }} onSubmit={async ({ project_id, ...form }) => { await api.post(`/projects/${project_id}/issues`, { ...form, epic_id: epic.id, confidential: epic.confidential }); onClose(); onDone(); }}
        fields={[
          { name: "project_id", label: t("Project"), type: "select", required: true, options: projects.map((p) => [p.id, p.path_with_namespace] as const) },
          { name: "title", label: t("Title"), required: true, autoFocus: true, maxLength: 255 },
          { name: "description", label: t("Description"), type: "textarea", hint: t("Markdown is supported.") },
        ]} />
    </Modal>
  );
}

interface DateProps {
  title: string;
  value: string | null;
  fixed: boolean;
  inherited: string | null;
  can: boolean;
  onSave: (fixed: boolean, date?: string | null) => unknown;
}
/** A date of an epic: its own one, or the one of its children. */
function EpicDate({ title, value, fixed, inherited, can, onSave }: DateProps) {
  const [editing, setEditing] = useState(false);
  return (
    <Block title={title} edit={can && <Button small onClick={() => setEditing(!editing)}>{editing ? t("Close") : t("Edit")}</Button>}>
      {editing ? (
        <div className="epic-date">
          <div className="segmented" role="group" aria-label={title}><button type="button" aria-pressed={fixed} onClick={() => attempt(() => onSave(true, value))}>{t("Fixed")}</button><button type="button" aria-pressed={!fixed} onClick={() => attempt(() => onSave(false))}>{t("Inherited")}</button></div>
          {fixed ? <input type="date" key={value} aria-label={title} defaultValue={value || ""} onChange={(e) => /^2\d{3}|^$/.test(e.target.value) && attempt(() => onSave(true, e.target.value || null))} /> : <span>{inherited ? day(inherited) : <None />}</span>}
        </div>
      ) : <>{value ? day(value) : <None />} {value && <span className="muted">({fixed ? t("Fixed") : t("Inherited")})</span>}</>}
    </Block>
  );
}

export function Epic({ group, scope, at, name, iid, level }: GroupPage) {
  const url = `${scope}/epics/${iid}`;
  const found = useApi<EpicData>(url, {}, { poll: 60000 });
  const e = found.data;
  usePage([e && `${e.title} (&${iid})`, t("Epics"), name], { crumbs: [[t("Epics"), `${at}/epics`], [`&${iid}`]], index: group.visibility === "public" && e && !e.confidential });
  const [editing, setEditing] = useState(false);
  const [version, setVersion] = useState(0);
  const [form, setForm] = useState<"epic" | "issue" | "close" | null>(null);
  const { data: labels = [], reload: reloadLabels } = useApi<LabelData[]>(`${scope}/labels`, { per_page: 100 });
  const navigate = useNavigate();
  const { reload } = found;
  const changed = useCallback(() => { reload(); setVersion((v) => v + 1); }, [reload]);
  if (!e) return found.error ? <Loaded from={found} /> : <Skeleton />;
  const can = level >= PLANNER;
  const canLabel = level >= DEVELOPER;
  const open = e.state === "opened";
  const save = async (body: Record<string, unknown>) => found.setData(await api.put<EpicData>(url, body));
  const pickLabel = async ({ name: l }: { name: string }) => {
    await attempt(() => save(e.labels.includes(l) ? { remove_labels: l } : { add_labels: l }));
    if (!labels.some((x) => x.name === l)) reloadLabels(); // it was created
  };
  const put = (run: () => unknown) => attempt(async () => { await run(); changed(); });
  const close = async () => { await closeEpic(e); changed(); };
  const add = can && (
    <Dropdown small align="right" label={t("Add")}>
      <MenuItem icon={FiFileText} onClick={() => setForm("issue")}>{t("New issue")}</MenuItem>
      <MenuItem icon={FiLayers} onClick={() => setForm("epic")}>{t("New epic")}</MenuItem>
    </Dropdown>
  );
  return (
    <>
      <div className="item-head">
        <h1>{e.title}</h1>
        {can && (
          <div className="actions">
            <Button onClick={() => setEditing(true)}>{t("Edit")}</Button>
            {!open ? <Action run={async () => { await reopenEpic(e); changed(); }} done={t("Epic successfully reopened")}>{t("Reopen epic")}</Action> : closeText(e) ? <Button onClick={() => setForm("close")}>{t("Close epic")}</Button> : <Action run={close} done={t("Epic successfully closed")}>{t("Close epic")}</Action>}
            <Dropdown align="right" title={t("More actions")} label={t("More")}>
              <MenuItem onClick={() => attempt(() => save({ confidential: !e.confidential }))}>{e.confidential ? t("Turn off confidentiality") : t("Turn on confidentiality")}</MenuItem>
              {level >= OWNER && <MenuItem danger onClick={() => window.confirm(t("Delete this epic for good? Its epics and its issues stay.")) && attempt(async () => { await api.del(url); navigate(`${at}/epics`); }, t("Epic successfully deleted"))}>{t("Delete epic")}</MenuItem>}
            </Dropdown>
          </div>
        )}
      </div>
      <p className="item-sub"><State open={open} />{e.confidential && <Secret />} <span className="muted">{t("Created")} <Time at={e.created_at} /> {t("by")}</span> <UserLink user={e.author} />{!open && e.closed_by && <span className="muted">· {t("Closed")} <Time at={e.closed_at} /></span>}</p>
      <div className="with-side">
        <div>
          <Description item={e} can={can} save={save} editing={editing} setEditing={setEditing} />
          <Card flush title={t("Epics and issues")} actions={can && <div className="actions">
            <Picker<Issue> small align="right" label={t("Existing issue")} path={`/groups/${e.group_id}/issues`} params={{ state: "opened", scope: "all", epic_id: "None" }} render={(i) => <span><span className="muted">{i.references?.full}</span> {i.title}</span>} onPick={(i) => put(() => api.post(`${url}/issues/${i.id}`))} />
            <Picker<EpicData> small align="right" label={t("Existing epic")} path={`/groups/${e.group_id}/epics`} params={{ state: "opened", parent_id: "None" }} render={(x) => <span><span className="muted">{x.references?.full}</span> {x.title}</span>} onPick={(x) => put(() => api.post(`${url}/epics/${x.id}`))} />
            {add}
          </div>}>
            <div className="pad epic-sum"><Meter epic={e} /></div>
            <Tree epic={e} can={can} version={version} onChange={changed} empty={<Empty title={t("Nothing in this epic yet")}>{t("Add issues of the projects of the group, or other epics.")}</Empty>} />
          </Card>
        </div>
        <aside className="side" aria-label={t("Details")}>
          <EpicDate title={t("Start date")} value={e.start_date} fixed={e.start_date_is_fixed} inherited={e.start_date_from_inherited_source} can={can} onSave={(fixed, date) => save({ start_date_is_fixed: fixed, ...(fixed && { start_date_fixed: date || "" }) })} />
          <EpicDate title={t("Due date")} value={e.due_date} fixed={e.due_date_is_fixed} inherited={e.due_date_from_inherited_source} can={can} onSave={(fixed, date) => save({ due_date_is_fixed: fixed, ...(fixed && { due_date_fixed: date || "" }) })} />
          <Block title={t("Labels")} edit={canLabel && <LabelPicker creates scope={scope} label={t("Edit")} small align="right" value={e.labels} onPick={pickLabel} />}>
            {e.labels.length ? <div className="badges">{e.labels.map((n) => <Label key={n} label={labels.find((l) => l.name === n) || n} onRemove={canLabel ? () => attempt(() => save({ remove_labels: n })) : undefined} />)}</div> : <None />}
          </Block>
          <Block title={t("Parent epic")} edit={can && <EpicPicker group={e.group_id} value={e.parent_id} onPick={(id) => attempt(() => save({ parent_id: id }))} />}>
            {e.parent ? <Link to={localPath(e.parent.url)}>{e.parent.title}</Link> : <None />}
          </Block>
          <Block title={t("Reference")}><span className="mono">{e.references?.full}</span> <CopyButton text={e.references?.full || ""} /></Block>
        </aside>
      </div>
      {form === "epic" && <NewEpic path={url} onClose={() => setForm(null)} onDone={() => { setForm(null); changed(); }} />}
      {form === "issue" && <NewIssue epic={e} onClose={() => setForm(null)} onDone={changed} />}
      {form === "close" && <AskClose epic={e} onClose={() => setForm(null)} onDone={changed} />}
    </>
  );
}
