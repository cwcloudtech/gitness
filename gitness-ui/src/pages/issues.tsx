import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { FiEyeOff, FiLock, FiMaximize2, FiX } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, REPORTER } from "../lib/access";
import { api, enc } from "../lib/api";
import { localPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { Loading } from "../lib/useApi";
import type { Issue as IssueData, MergeRequest, Milestone, Project, UserSummary } from "../types";
import { Alert, Badge, Card, Empty, Loaded, PageHead, Skeleton, Time, UserLink } from "../ui/bits";
import { Action, Button, CopyButton, Dropdown, MenuItem } from "../ui/controls";
import type { Option } from "../ui/controls";
import { Discussions } from "../ui/discussion";
import { doneText } from "../ui/done";
import { ItemReactions } from "../ui/reactions";
import { Form } from "../ui/form";
import { ItemList } from "../ui/items";
import { Markdown } from "../ui/Markdown";
import MarkdownEditor from "../ui/MarkdownEditor";
import { EpicPicker, LabelPicker } from "../ui/pickers";
import { Block, ItemSidebar, None } from "../ui/sidebar";
import { attempt } from "../ui/toast";
import type { ProjectPage } from "../routes";

export function Issues({ project, scope, at, name, level, user }: ProjectPage) {
  usePage([t("Issues"), name], { crumbs: [[t("Issues")]], index: project.visibility === "public" });
  const create = user && <Button kind="confirm" to={`${at}/issues/new`}>{t("New issue")}</Button>;
  const each = (iids: number[], body: object, done: () => void) => async () => {
    for (const iid of iids) await api.put(`${scope}/issues/${iid}`, body);
    done();
  };
  return (
    <>
      <PageHead title={t("Issues")}>{create}</PageHead>
      <ItemList scope={scope} kind="issues" project={name} empty={<Empty title={t("No open issue")} action={create}>{t("Issues are where the team talks about bugs, ideas and tasks.")}</Empty>}
        bulk={level >= REPORTER ? (iids, done) => (
          <>
            <span>{tn(iids.length, "{n} issue selected", "{n} issues selected")}</span>
            {level >= DEVELOPER && <LabelPicker creates scope={scope} label={t("Add a label")} small onPick={(l) => attempt(each(iids, { add_labels: l.name }, done))} />}
            <Action small done={t("Issue successfully closed")} run={each(iids, { state_event: "close" }, done)}>{t("Close")}</Action>
            <Action small done={t("Issue successfully reopened")} run={each(iids, { state_event: "reopen" }, done)}>{t("Reopen")}</Action>
          </>
        ) : undefined} />
    </>
  );
}

interface IssueForm {
  title: string;
  assignee_id?: number | string;
  milestone_id?: number | string;
  due_date?: string;
  confidential?: boolean;
}
export function NewIssue({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("New issue"), name], { crumbs: [[t("Issues"), `${at}/issues`], [t("New issue")]] });
  const navigate = useNavigate();
  const [query] = useSearchParams();
  const templates = useApi<{ key: string; name: string }[]>(`${scope}/templates/issues`).data || [];
  const [description, setDescription] = useState(query.get("issue[description]") || "");
  const members = useApi<UserSummary[]>(`${scope}/users`, { per_page: 100 }).data || [];
  const milestones = useApi<Milestone[]>(`${scope}/milestones`, { state: "active", per_page: 100, include_ancestors: true }).data || [];
  const [labels, setLabels] = useState<string[]>([]);
  return (
    <>
      <PageHead title={t("New issue")} />
      <Card>
        <Form submit={t("Create issue")} onCancel={() => navigate(-1)} values={{ title: query.get("issue[title]") || "" }}
          onSubmit={async ({ assignee_id, milestone_id, ...form }: IssueForm) => {
            const issue = await api.post<IssueData>(`${scope}/issues`, { ...form, description, labels: labels.join(","), ...(assignee_id && { assignee_ids: [Number(assignee_id)] }), ...(milestone_id && { milestone_id: Number(milestone_id) }) });
            navigate(`${at}/issues/${issue.iid}`);
          }}
          fields={[
            { name: "title", label: t("Title"), required: true, autoFocus: true, maxLength: 255 },
            level >= REPORTER && { name: "assignee_id", label: t("Assignee"), type: "select", options: [["", t("Unassigned")], ...members.map((u): Option<number> => [u.id, u.name])] },
            level >= REPORTER && { name: "milestone_id", label: t("Milestone"), type: "select", options: [["", t("No milestone")], ...milestones.map((m): Option<number> => [m.id, m.title])] },
            level >= REPORTER && { name: "due_date", label: t("Due date"), type: "date" },
            { name: "confidential", label: t("This issue is confidential"), type: "checkbox", hint: t("Only the members of the project who are at least Planner can see it.") },
          ]}>
          <div className="field">
            <div className="toolbar"><span className="legend">{t("Description")}</span>
              {templates.length > 0 && <Dropdown small label={t("Choose a template")}>{templates.map((x) => <MenuItem key={x.key} onClick={async () => { const res = await attempt(() => api.get<{ name: string; content: string }>(`${scope}/templates/issues/${enc(x.key)}`)); if (res) setDescription(res.value.content); }}>{x.name}</MenuItem>)}</Dropdown>}
            </div>
            <MarkdownEditor value={description} onChange={setDescription} project={project} label={t("Description")} rows={10} placeholder="" />
          </div>
          {level >= DEVELOPER && <div className="field"><div className="toolbar"><span className="legend">{t("Labels")}</span><LabelPicker creates scope={scope} small label={labels.length ? labels.join(", ") : t("Select labels")} value={labels} onPick={(l) => setLabels(labels.includes(l.name) ? labels.filter((x) => x !== l.name) : [...labels, l.name])} /></div></div>}
        </Form>
      </Card>
    </>
  );
}

export interface DescriptionProps {
  item: Pick<IssueData, "title" | "description">;
  project?: Project;
  name?: string;
  can: boolean;
  save: (changes: Record<string, unknown>) => unknown;
  editing: boolean;
  setEditing: (editing: boolean) => void;
  children?: ReactNode;
}
/** The title and the description, with their form. Shared with the merge requests. */
export function Description({ item, project, name, can, save, editing, setEditing, children }: DescriptionProps) {
  const [text, setText] = useState("");
  if (editing)
    return (
      <Form submit={t("Save changes")} values={{ title: item.title }} onCancel={() => setEditing(false)}
        onSubmit={async (form) => { await save({ ...form, description: text }); setEditing(false); }}
        fields={[{ name: "title", label: t("Title"), required: true, autoFocus: true, maxLength: 255 }]}>
        <DescriptionEditor initial={item.description || ""} onChange={setText} project={project} />
        {children}
      </Form>
    );
  return item.description ? <div className="description"><Markdown text={item.description} context={{ project: name, projectId: project?.id }} /></div> : <p className="muted">{t("No description.")} {can && <button type="button" className="link" onClick={() => setEditing(true)}>{t("Add one")}</button>}</p>;
}

function DescriptionEditor({ initial, onChange, project }: { initial: string; onChange: (text: string) => void; project?: Project }) {
  const [text, setText] = useState(initial);
  const change = (v: string) => {
    setText(v);
    onChange(v);
  };
  useState(() => onChange(initial));
  return <div className="field"><span className="legend">{t("Description")}</span><MarkdownEditor value={text} onChange={change} project={project} label={t("Description")} rows={12} placeholder="" /></div>;
}

export function Issue(props: ProjectPage) {
  const { project, scope, at, name, iid } = props;
  const issue = useApi<IssueData>(`${scope}/issues/${iid}`, {}, { poll: 60000 });
  const x = issue.data;
  const navigate = useNavigate();
  usePage([x && `${x.title} (#${iid})`, t("Issues"), name], { crumbs: [[t("Issues"), `${at}/issues`], [`#${iid}`]], description: x?.description, index: project.visibility === "public" && x && !x.confidential });
  return <IssueView {...props} issue={issue} onDeleted={() => navigate(`${at}/issues`)} />;
}

export interface IssuePanelProps extends ProjectPage {
  /** Changes when something outside of the panel changed the issue. */
  stamp: number;
  /** Called when the issue isn't what it was any more, or is deleted. */
  onChange: () => void;
  onClose: () => void;
}
/** An issue at the right of a board, which stays on screen. */
export function IssuePanel({ stamp, onChange, onClose, ...props }: IssuePanelProps) {
  const { scope, at, name, iid } = props;
  const issue = useApi<IssueData>(`${scope}/issues/${iid}`, {}, { poll: 60000 });
  const x = issue.data;
  const head = useRef<HTMLAnchorElement>(null);
  const last = useRef({ stamp, updated: "", onChange, onClose });
  last.current.onChange = onChange;
  last.current.onClose = onClose;
  const { reload } = issue;
  useEffect(() => {
    if (last.current.stamp !== stamp) reload();
    last.current.stamp = stamp;
  }, [stamp, reload]);
  useEffect(() => {
    if (!x) return;
    if (last.current.updated && last.current.updated !== x.updated_at) last.current.onChange();
    last.current.updated = x.updated_at;
  }, [x]);
  useEffect(() => {
    head.current?.focus({ preventScroll: true });
    const press = (e: KeyboardEvent) => {
      const from = e.target as Element;
      if (e.key === "Escape" && !e.defaultPrevented && !document.querySelector("dialog[open]") && !from.closest?.("input, textarea, select, [contenteditable], .panel, .chat-window")) last.current.onClose();
    };
    document.addEventListener("keydown", press);
    return () => document.removeEventListener("keydown", press);
  }, []);
  const page = `${at}/issues/${iid}`;
  return (
    <aside className="issue-panel" aria-label={`${t("Issue")} #${iid}`}>
      <header>
        <Link ref={head} to={page} className="ellipsis">{name.split("/").at(-1)}#{iid}</Link>
        <CopyButton text={window.location.origin + page} title={t("Copy link")} />
        <span className="push" />
        <Button small kind="ghost" icon={FiMaximize2} title={t("Full page")} aria-label={t("Full page")} to={page} />
        <Button small kind="ghost" icon={FiX} title={t("Close")} aria-label={t("Close")} onClick={onClose} />
      </header>
      <div className="issue-panel-body"><IssueView {...props} issue={issue} panel onDeleted={() => { onChange(); onClose(); }} /></div>
    </aside>
  );
}

interface IssueViewProps extends ProjectPage {
  issue: Loading<IssueData>;
  panel?: boolean;
  onDeleted: () => void;
}
function IssueView({ project, scope, at, name, iid, level, user, issue, panel, onDeleted }: IssueViewProps) {
  const x = issue.data;
  const [editing, setEditing] = useState(false);
  const linked = useApi<MergeRequest[]>(x && `${scope}/issues/${iid}/related_merge_requests`).data || [];
  const links = useApi<IssueData[]>(x && `${scope}/issues/${iid}/links`).data || [];
  if (!x) return issue.error ? <Loaded from={issue} /> : <Skeleton />;
  const can = !!user && (level >= REPORTER || x.author?.id === user.id);
  const save = async (body: Record<string, unknown>) => issue.setData(await api.put<IssueData>(`${scope}/issues/${iid}`, body));
  const open = x.state === "opened";
  const toggle = () => save({ state_event: open ? "close" : "reopen" });
  const Title = panel ? "h2" : "h1";
  return (
    <>
      <div className="item-head">
        <Title>{x.title}</Title>
        {can && (
          <div className="actions">
            <Button onClick={() => setEditing(true)}>{t("Edit")}</Button>
            <Action run={toggle}>{open ? t("Close issue") : t("Reopen issue")}</Action>
            <Dropdown align="right" title={t("More actions")} label={t("More")}>
              {level >= REPORTER && <MenuItem onClick={() => attempt(() => save({ confidential: !x.confidential }))}>{x.confidential ? t("Turn off confidentiality") : t("Turn on confidentiality")}</MenuItem>}
              {level >= REPORTER && <MenuItem onClick={() => attempt(() => save({ discussion_locked: !x.discussion_locked }))}>{x.discussion_locked ? t("Unlock discussion") : t("Lock discussion")}</MenuItem>}
              <MenuItem to={`${at}/branches/new?branch_name=${enc(`${iid}-${x.title.toLowerCase().replace(/[^a-z0-9]+/g, "-").slice(0, 60)}`)}`}>{t("Create a branch")}</MenuItem>
              {level >= 50 && <MenuItem danger onClick={() => window.confirm(t("Delete this issue for good?")) && attempt(async () => { await api.del(`${scope}/issues/${iid}`); onDeleted(); }, doneText(t("Delete issue")))}>{t("Delete issue")}</MenuItem>}
            </Dropdown>
          </div>
        )}
      </div>
      <p className="item-sub"><Badge kind={open ? "success" : "info"}>{open ? t("Open") : t("Closed")}</Badge>{x.confidential && <Badge kind="warning" icon={FiEyeOff}>{t("Confidential")}</Badge>}{x.discussion_locked && <Badge icon={FiLock}>{t("Locked")}</Badge>} <span className="muted">{t("Created")} <Time at={x.created_at} /> {t("by")}</span> <UserLink user={x.author} />{!open && x.closed_by && <span className="muted">· {t("closed")} <Time at={x.closed_at} /> {t("by")} {x.closed_by.name}</span>}</p>
      <div className="with-side">
        <div>
          <Description item={x} project={project} name={name} can={can} save={save} editing={editing} setEditing={setEditing} />
          <ItemReactions path={`${scope}/issues/${iid}`} user={user} />
          {(linked.length > 0 || links.length > 0) && (
            <Card title={t("Linked items")} flush>
              <ul className="rows tight">
                {links.map((l) => <li className="row" key={`i${l.id}`}><Link to={`/${l.references?.full?.split("#")[0] || name}/-/issues/${l.iid}`}>#{l.iid} {l.title}</Link><Badge kind={l.state === "opened" ? "success" : "info"}>{l.state === "opened" ? t("Open") : t("Closed")}</Badge></li>)}
                {linked.map((m) => <li className="row" key={`m${m.id}`}><Link to={`/${m.references?.full?.split("!")[0] || name}/-/merge_requests/${m.iid}`}>!{m.iid} {m.title}</Link><Badge kind={m.state === "opened" ? "success" : "info"}>{m.state === "opened" ? t("Open") : m.state === "merged" ? t("Merged") : t("Closed")}</Badge></li>)}
              </ul>
            </Card>
          )}
          {x.discussion_locked && <Alert kind="warning">{t("The discussion is locked: only the members of the project can comment.")}</Alert>}
          <Discussions path={`${scope}/issues/${iid}`} project={project} name={name} user={user} level={level}
            extra={(run, busy, text, send) => can && <Action run={async () => { if (text.trim()) await run(send); await toggle(); }}>{text.trim() ? (open ? t("Comment and close") : t("Comment and reopen")) : open ? t("Close issue") : t("Reopen issue")}</Action>} />
        </div>
        <ItemSidebar item={x} kind="issues" scope={scope} at={at} user={user} can={level >= REPORTER} canLabel={level >= DEVELOPER} save={save}>
          {project.namespace?.kind === "group" && (
            <Block title={t("Epic")} edit={level >= REPORTER && <EpicPicker group={project.namespace.id} value={x.epic?.id} onPick={(id) => attempt(() => save({ epic_id: id }))} />}>
              {x.epic ? <Link to={localPath(x.epic.url)}>{x.epic.title}</Link> : <None />}
            </Block>
          )}
        </ItemSidebar>
      </div>
    </>
  );
}
