import { useMemo, useState } from "react";
import { FiAlertTriangle, FiCheckCircle, FiGitBranch, FiMessageSquare, FiThumbsUp } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, REPORTER, onlyIssues } from "../lib/access";
import { api } from "../lib/api";
import { encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged } from "../lib/useApi";
import type { Commit, Compare, Diff, MergeRequest as MergeRequestData, Pipeline, Project, UserSummary } from "../types";
import { Alert, Badge, Card, Empty, Loaded, Members, PageHead, Pager, Skeleton, Time, UserLink } from "../ui/bits";
import { CiBadge, isActive } from "../ui/ci";
import { Action, Button, CopyButton, Dropdown, MenuItem, Modal, Select, Tabs } from "../ui/controls";
import type { Option } from "../ui/controls";
import Diffs, { lineKey } from "../ui/Diff";
import { ItemReactions } from "../ui/reactions";
import { CommentForm, DiscussionList, Thread, useDiscussions } from "../ui/discussion";
import type { Discussion, Talk } from "../ui/discussion";
import { doneText } from "../ui/done";
import { Field, Form } from "../ui/form";
import { ItemList } from "../ui/items";
import MarkdownEditor from "../ui/MarkdownEditor";
import { RefPicker } from "../ui/pickers";
import { CommitList } from "../ui/repository";
import { ItemSidebar } from "../ui/sidebar";
import { attempt, useErrorToast } from "../ui/toast";
import { Description } from "./issues";
import { PipelineTable } from "../ui/pipelines";
import type { DiffLine } from "../lib/diff";
import type { ProjectPage } from "../routes";

type Save = (changes: Record<string, unknown>) => Promise<void>;

export function MergeRequests({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("Merge requests"), name], { crumbs: [[t("Merge requests")]], index: project.visibility === "public" });
  const create = level >= DEVELOPER && <Button kind="confirm" to={`${at}/merge_requests/new`}>{t("New merge request")}</Button>;
  return (
    <>
      <PageHead title={t("Merge requests")}>{project.repository_type === "scion" && level >= DEVELOPER && <Button to={`${at}/changes`}>{t("Changes to review")}</Button>}{create}</PageHead>
      <ItemList scope={scope} kind="merge_requests" project={name} empty={<Empty title={t("No open merge request")} action={create}>{t("A merge request proposes the changes of a branch, to discuss, test and merge them.")}</Empty>} />
    </>
  );
}

/** The project which gets the changes: its origin is only given in short. */
type Target = Pick<Project, "id" | "path_with_namespace"> & { default_branch: string };

/** Without a chosen source, the branches are asked first. A fork proposes its changes to its origin. */
export function NewMergeRequest({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("New merge request"), name], { crumbs: [[t("Merge requests"), `${at}/merge_requests`], [t("New merge request")]] });
  const [query] = useSearchParams();
  const asked = (key: string) => query.get(key) || query.get(`merge_request[${key}]`);
  const origin = project.forked_from_project;
  const [toOrigin, setToOrigin] = useState(!!origin && !asked("target_branch"));
  const target: Target = toOrigin ? origin! : project;
  const [source, setSource] = useState(asked("source_branch") || "");
  const [into, setInto] = useState(asked("target_branch") || "");
  const branch = into || target.default_branch;
  const [ready, setReady] = useState(!!asked("source_branch"));
  const same = !toOrigin && source === branch;
  if (!ready || !source || same)
    return (
      <>
        <PageHead title={t("New merge request")} />
        <Card>
          <div className="field"><span className="legend">{t("Source branch")}</span><RefPicker project={project} value={source || t("Select source branch")} tags={false} onPick={setSource} /></div>
          {origin && <Field label={t("Target project")} type="select" value={toOrigin ? "origin" : "own"} onChange={(v) => { setToOrigin(v === "origin"); setInto(""); }} options={[["origin", origin.path_with_namespace], ["own", name]]} />}
          <div className="field"><span className="legend">{t("Target branch")}</span><RefPicker key={target.id} project={target} value={branch} tags={false} onPick={setInto} /></div>
          {source && same && <Alert kind="warning">{t("Pick two different branches.")}</Alert>}
          <Button kind="confirm" disabled={!source || same} onClick={() => setReady(true)}>{t("Compare branches and continue")}</Button>
        </Card>
      </>
    );
  return <Proposal {...{ project, scope, at, level, target, source, branch, toOrigin }} change={() => setReady(false)} />;
}

interface ProposalProps extends Pick<ProjectPage, "project" | "scope" | "at" | "level"> {
  target: Target;
  source: string;
  branch: string;
  toOrigin: boolean;
  change: () => void;
}
interface ProposalForm {
  title: string;
  draft?: boolean;
  assignee_id?: number | string;
  reviewer_id?: number | string;
  remove_source_branch: boolean;
  squash: boolean;
}
function Proposal({ project, scope, at, level, target, source, branch, toOrigin, change }: ProposalProps) {
  const navigate = useNavigate();
  const [query] = useSearchParams();
  // The compare route works inside a project: against another one, the commits are only shown once created.
  const compare = useApi<Compare>(!toOrigin && `${scope}/repository/compare`, { from: branch, to: source });
  useErrorToast(compare.error);
  const commits = compare.data?.commits || [];
  const members = useApi<UserSummary[]>(`/projects/${target.id}/users`, { per_page: 100 }).data || [];
  const issue = /^(\d+)-/.exec(source)?.[1];
  const [description, setDescription] = useState<string | null>(null);
  if (compare.loading) return <Skeleton />;
  const suggested = commits.length === 1 ? commits[0].message!.slice(commits[0].title.length).trim() : "";
  const text = description ?? [suggested, issue && `Closes #${issue}`].filter(Boolean).join("\n\n");
  const create = async ({ assignee_id, reviewer_id, draft, title, ...form }: ProposalForm) => {
    const mr = await api.post<MergeRequestData>(`${scope}/merge_requests`, {
      ...form, title: draft && !/^draft:/i.test(title) ? `Draft: ${title}` : title, description: text, source_branch: source, target_branch: branch, target_project_id: target.id,
      ...(assignee_id && { assignee_ids: [Number(assignee_id)] }), ...(reviewer_id && { reviewer_ids: [Number(reviewer_id)] }),
    });
    navigate(`/${target.path_with_namespace}/-/merge_requests/${mr.iid}`);
  };
  const people: Option<string | number>[] = [["", t("Unassigned")], ...members.map((u): Option<string | number> => [u.id, u.name])];
  return (
    <>
      <PageHead title={t("New merge request")} sub={<>{t("From")} <code>{source}</code> {t("into")} <code>{toOrigin ? `${target.path_with_namespace}:${branch}` : branch}</code> <button type="button" className="link" onClick={change}>{t("Change branches")}</button></>} />
      {compare.data && !commits.length && <Alert kind="warning">{t("{source} has no commit which isn't in {target} yet.", { source, target: branch })}</Alert>}
      <Card>
        <Form submit={t("Create merge request")} onSubmit={create} onCancel={() => navigate(-1)}
          values={{ title: query.get("merge_request[title]") || (commits.length === 1 ? commits[0].title : source.replace(/[-_/]+/g, " ").replace(/^./, (c) => c.toUpperCase())), remove_source_branch: true, squash: ["always", "default_on"].includes(project.squash_option) }}
          fields={[
            { name: "title", label: t("Title"), required: true, autoFocus: true, maxLength: 255 },
            { name: "draft", label: t("Mark as draft"), type: "checkbox", hint: t("A draft can't be merged until it's marked as ready.") },
            level >= REPORTER && { name: "assignee_id", label: t("Assignee"), type: "select", options: people },
            level >= REPORTER && { name: "reviewer_id", label: t("Reviewer"), type: "select", options: people },
            { name: "remove_source_branch", label: t("Delete source branch when merge request is accepted"), type: "checkbox" },
            project.squash_option !== "never" && { name: "squash", label: t("Squash commits when merge request is accepted"), type: "checkbox" },
          ]}>
          <div className="field"><span className="legend">{t("Description")}</span><MarkdownEditor value={text} onChange={setDescription} project={project} label={t("Description")} rows={10} placeholder="" /></div>
        </Form>
      </Card>
      {commits.length > 0 && <><h2>{tn(commits.length, "{n} commit", "{n} commits")}</h2><CommitList commits={[...commits].reverse()} at={at} /><Diffs files={compare.data!.diffs} at={at} scope={scope} sha={source} /></>}
    </>
  );
}

const blockers = (): Record<string, string> => ({
  draft_status: t("This merge request is still a draft."),
  conflict: t("There are merge conflicts: they must be resolved in the source branch."),
  broken_status: t("There are merge conflicts: they must be resolved in the source branch."),
  need_rebase: t("The source branch must be rebased onto the target branch."),
  discussions_not_resolved: t("Every thread must be resolved."),
  ci_must_pass: t("The pipeline must succeed."),
  ci_still_running: t("The pipeline must succeed. It's still running."),
  not_approved: t("An approval is missing."),
  requested_changes: t("A reviewer asked for changes."),
  not_open: t("This merge request is closed."),
  checking: t("Checking if it can be merged…"),
  unchecked: t("Checking if it can be merged…"),
  preparing: t("Checking if it can be merged…"),
});

interface MergeBoxProps extends Pick<ProjectPage, "project" | "scope" | "at" | "level" | "user"> {
  mr: MergeRequestData;
  save: Save;
  reload: () => Promise<void>;
  talk: Talk;
}
interface MergeOptions {
  squash?: boolean;
  remove?: boolean;
  message?: string;
}
function MergeBox({ mr, project, scope, at, level, user, save, reload, talk }: MergeBoxProps) {
  const [editing, setEditing] = useState(false);
  const [options, setOptions] = useState<MergeOptions>({});
  const approvals = useApi<{ approved_by: { user: UserSummary; approved_at: string }[] }>(`${scope}/merge_requests/${mr.iid}/approvals`, {}, { poll: 30000 });
  const url = `${scope}/merge_requests/${mr.iid}`;
  const canMerge = mr.user?.can_merge ?? level >= DEVELOPER;
  const status = mr.detailed_merge_status || (mr.merge_status === "can_be_merged" ? "mergeable" : mr.merge_status);
  const pipeline = mr.head_pipeline;
  const running = pipeline && isActive(pipeline.status);
  const squash = options.squash ?? mr.squash;
  const remove = options.remove ?? mr.force_remove_source_branch ?? mr.should_remove_source_branch ?? false;
  const merge = (auto: boolean) => async () => {
    await api.put(`${url}/merge`, {
      sha: mr.sha, squash, should_remove_source_branch: remove,
      ...(auto && { auto_merge: true, merge_when_pipeline_succeeds: true }),
      ...(editing && options.message && { [squash ? "squash_commit_message" : "merge_commit_message"]: options.message }),
    });
    await Promise.all([reload(), talk.reload()]);
  };
  const approved = approvals.data?.approved_by?.map((a) => a.user) || [];
  const mine = approved.some((u) => u.id === user?.id);
  const approve = async () => {
    await api.post(`${url}/${mine ? "unapprove" : "approve"}`, mine ? {} : { sha: mr.sha });
    approvals.reload();
    talk.reload();
  };
  const open = mr.state === "opened";
  const mergeable = status === "mergeable";
  return (
    <section className="merge-box" aria-label={t("Merge")}>
      {pipeline && (
        <div className="merge-line"><CiBadge status={pipeline.status} to={`${at}/pipelines/${pipeline.id}`} /><span>{t("Pipeline")} <Link to={`${at}/pipelines/${pipeline.id}`}>#{pipeline.id}</Link> {t("for")} <Link className="mono" to={`${at}/commit/${pipeline.sha}`}>{pipeline.sha?.slice(0, 8)}</Link></span></div>
      )}
      <div className="merge-line">
        <FiThumbsUp aria-hidden />
        <span>{approved.length ? t("Approved by") : t("Approval is optional")}</span>{approved.length > 0 && <Members list={approved} />}
        <span className="push" />
        {open && user && level >= DEVELOPER && <Action small kind={mine ? "default" : "confirm"} run={approve}>{mine ? t("Revoke approval") : t("Approve")}</Action>}
      </div>
      {mr.state === "merged" && (
        <div className="merge-line merged"><FiCheckCircle aria-hidden /><div className="grow"><strong>{t("Merged")}</strong> {t("by")} <UserLink user={mr.merge_user || mr.merged_by} avatar={false} /> <Time at={mr.merged_at} /><p className="muted">{t("The changes are in {branch}.", { branch: mr.target_branch })} {(mr.merge_commit_sha || mr.squash_commit_sha) && <Link className="mono" to={`${at}/commit/${mr.merge_commit_sha || mr.squash_commit_sha}`}>{(mr.merge_commit_sha || mr.squash_commit_sha)!.slice(0, 8)}</Link>}</p></div></div>
      )}
      {mr.state === "closed" && <div className="merge-line"><FiAlertTriangle aria-hidden /><span>{t("Closed")} <Time at={mr.closed_at} />. {t("The changes were not merged.")}</span></div>}
      {open && (
        <div className="merge-line">
          {mergeable ? <FiCheckCircle className="ok" aria-hidden /> : <FiAlertTriangle className="warn" aria-hidden />}
          <div className="grow">
            <p><strong>{mr.merge_when_pipeline_succeeds ? t("It will be merged when the pipeline succeeds.") : mergeable ? t("Ready to merge!") : t("It can't be merged yet.")}</strong> {!mergeable && !mr.merge_when_pipeline_succeeds && (blockers()[status] || mr.merge_error || status)}</p>
            {mr.merge_error && <Alert kind="danger">{mr.merge_error}</Alert>}
            {canMerge && !mr.merge_when_pipeline_succeeds && (mergeable || status === "ci_still_running") && (
              <>
                <div className="merge-options">
                  <Field type="checkbox" label={t("Delete source branch")} value={remove} onChange={(v) => setOptions({ ...options, remove: v })} />
                  <Field type="checkbox" label={t("Squash commits")} value={squash} onChange={(v) => setOptions({ ...options, squash: v })} />
                  {(squash || project.repository_type !== "scion") && <Field type="checkbox" label={t("Edit commit message")} value={editing} onChange={setEditing} />}
                </div>
                {editing && (squash || project.repository_type !== "scion") && <Field type="textarea" label={squash ? t("Squash commit message") : t("Merge commit message")} value={options.message ?? (squash ? mr.title : `Merge branch '${mr.source_branch}' into '${mr.target_branch}'\n\n${mr.title}\n\nSee merge request ${mr.references?.full}`)} rows={5} onChange={(message) => setOptions({ ...options, message })} />}
              </>
            )}
          </div>
          <div className="actions">
            {canMerge && mr.merge_when_pipeline_succeeds && <Action run={async () => { await api.post(`${url}/cancel_merge_when_pipeline_succeeds`); await reload(); }}>{t("Cancel auto-merge")}</Action>}
            {canMerge && !mr.merge_when_pipeline_succeeds && mergeable && <Action kind="confirm" run={merge(false)}>{t("Merge")}</Action>}
            {canMerge && !mr.merge_when_pipeline_succeeds && (mergeable || status === "ci_still_running") && running && <Action kind={mergeable ? "default" : "confirm"} run={merge(true)}>{t("Set to auto-merge")}</Action>}
            {status === "need_rebase" && level >= DEVELOPER && <Action kind="confirm" done={t("The rebase has started")} run={async () => { await api.put(`${url}/rebase`); setTimeout(reload, 2000); }}>{t("Rebase")}</Action>}
            {mr.draft && level >= DEVELOPER && <Action run={() => save({ title: mr.title.replace(/^\s*(\[draft\]|draft:|\(draft\))\s*/i, "") })}>{t("Mark as ready")}</Action>}
          </div>
        </div>
      )}
    </section>
  );
}

/** One push. The list of the versions doesn't give their changes. */
interface Version {
  id: number;
  head_commit_sha: string;
  base_commit_sha: string;
  start_commit_sha: string;
  created_at: string;
  diffs?: Diff[];
}
interface ChangesProps extends Pick<ProjectPage, "project" | "scope" | "at" | "name" | "level" | "user"> {
  mr: MergeRequestData;
  talk: Talk;
}
/** The files, with the discussions put on their lines. */
function Changes({ mr, scope, at, user, talk, project, name, level }: ChangesProps) {
  const url = `${scope}/merge_requests/${mr.iid}`;
  const [versionId, setVersion] = useState<string | number>("");
  const versions = useApi<Version[]>(`${url}/versions`).data || [];
  const old = useApi<Version>(versionId && `${url}/versions/${versionId}`);
  const latest = useApi<Diff[]>(!versionId && `${url}/diffs`, { per_page: 100 });
  const files = versionId ? old.data?.diffs : latest.data;
  const [target, setTarget] = useState<{ file: Diff; line: DiffLine; key: string } | null>(null); // where the comment is being written
  const placed = useMemo(() => {
    const map: Record<string, Discussion[]> = {};
    for (const d of talk.list || []) {
      const p = d.notes[0]?.position;
      if (p?.position_type === "text") (map[`${p.new_path}:${lineKey(p.old_line, p.new_line)}`] ||= []).push(d);
    }
    return map;
  }, [talk.list]);
  const refs = (versionId && versions.find((v) => v.id === Number(versionId))) || versions[0];
  const send = async (body: string) => {
    const { file, line } = target!;
    const sha = refs ? { base_sha: refs.base_commit_sha, start_sha: refs.start_commit_sha, head_sha: refs.head_commit_sha } : mr.diff_refs;
    await api.post(`${url}/discussions`, { body, position: { position_type: "text", ...sha, old_path: file.old_path, new_path: file.new_path, ...(line.old && { old_line: line.old }), ...(line.new && { new_line: line.new }) } });
    await talk.reload();
    setTarget(null);
  };
  const props = { talk, project, name, user, level };
  const below = (file: Diff, line: DiffLine) => {
    if (line.kind === "hunk" || line.kind === "note") return null;
    const key = `${file.new_path}:${lineKey(line.old, line.new)}`;
    const threads = placed[key];
    const writing = target?.key === key;
    if (!threads && !writing) return null;
    return <>{threads?.map((d) => <Thread key={d.id} thread={d} {...props} />)}{writing && <CommentForm project={project} autoFocus rows={3} submit={t("Start thread")} line={target.line.new ? target.line.text : undefined} onSend={send} onCancel={() => setTarget(null)} />}</>;
  };
  const pins = (file: Diff) => (talk.list || []).map((d) => d.notes[0]?.position).filter((p) => p?.new_path === file.new_path && p.old_line && p.new_line).map((p) => p!.new_line!);
  const comment = user ? (file: Diff, line: DiffLine) => setTarget({ file, line, key: `${file.new_path}:${lineKey(line.old, line.new)}` }) : undefined;
  return (
    <>
      {versions.length > 1 && <div className="toolbar"><label className="muted" htmlFor="version">{t("Version")}</label><Select id="version" value={versionId} onChange={setVersion} options={[["", t("latest version")], ...versions.slice(1).map((v, i): Option<string | number> => [v.id, `${t("version {n}", { n: versions.length - 1 - i })} (${v.head_commit_sha.slice(0, 8)})`])]} /></div>}
      <Loaded from={versionId ? { data: files, error: old.error, loading: old.loading, reload: old.reload } : latest}>{(list) => <Diffs files={list} at={at} scope={scope} sha={refs?.head_commit_sha || mr.sha} onComment={comment} below={below} pins={pins} />}</Loaded>
    </>
  );
}

function CheckOut({ mr, project, onClose }: { mr: MergeRequestData; project: Project; onClose: () => void }) {
  const scion = project.repository_type === "scion" && mr.source_project_id === mr.target_project_id;
  const fork = mr.source_project_id !== mr.target_project_id;
  const commands = scion ? `gitness scion clone ${project.path_with_namespace} --ref ${mr.target_branch}\ncd ${project.path}\ngitness scion goto ${mr.source_branch}` : fork ? `git fetch ${project.http_url_to_repo} refs/merge-requests/${mr.iid}/head\ngit checkout -b "mr-${mr.iid}" FETCH_HEAD` : `git fetch origin\ngit checkout -b "${mr.source_branch}" "origin/${mr.source_branch}"`;
  return <Modal title={t("Check out branch")} onClose={onClose}><pre className="commands">{commands}</pre><CopyButton text={commands} /></Modal>;
}

export function MergeRequest({ project, scope, at, name, iid, tab = "", level, user: reader }: ProjectPage) {
  const user = onlyIssues(reader, level) ? null : reader;
  const url = `${scope}/merge_requests/${iid}`;
  const request = useApi<MergeRequestData>(url, {}, { poll: 15000 });
  const mr = request.data;
  const talk = useDiscussions(url);
  usePage([mr && `${mr.title} (!${iid})`, t("Merge requests"), name], { crumbs: [[t("Merge requests"), `${at}/merge_requests`], [`!${iid}`]], description: mr?.description, index: project.visibility === "public" });
  const commits = usePaged<Commit[]>(tab === "commits" && `${url}/commits`, { per_page: 100 });
  const pipelines = usePaged<Pipeline[]>(tab === "pipelines" && `${url}/pipelines`, {}, { poll: 15000 });
  const [editing, setEditing] = useState(false);
  const [checkout, setCheckout] = useState(false);
  if (!mr) return request.error ? <Loaded from={request} /> : <Skeleton />;
  const can = !!user && (level >= DEVELOPER || mr.author?.id === user.id);
  const reload = async () => request.setData(await api.get<MergeRequestData>(url));
  const save: Save = async (body) => {
    const next = await api.put<MergeRequestData>(url, body);
    request.setData((o) => ({ ...o, ...next }));
    talk.reload();
  };
  const open = mr.state === "opened";
  const toggle = () => save({ state_event: open ? "close" : "reopen" });
  const base = `${at}/merge_requests/${iid}`;
  const unresolved = (talk.list || []).filter((d) => d.notes.some((n) => n.resolvable && !n.resolved)).length;
  const comments = (talk.list || []).filter((d) => !d.notes[0]?.system).length;
  return (
    <>
      <div className="item-head">
        <h1>{mr.title}</h1>
        <div className="actions">
          {can && <Button onClick={() => setEditing(true)}>{t("Edit")}</Button>}
          <Dropdown align="right" label={t("Code")}>
            {!!user && open && <MenuItem to={`/-/ide/project/${encPath(name)}/merge_requests/${iid}`}>{t("Open in the Web IDE")}</MenuItem>}
            <MenuItem onClick={() => setCheckout(true)}>{t("Check out branch")}</MenuItem>
            <MenuItem href={`/api/v4${url}/raw_diffs`}>{t("Plain diff")}</MenuItem>
          </Dropdown>
          {can && mr.state !== "merged" && (
            <Dropdown align="right" title={t("More actions")} label={t("More")}>
              {open && <MenuItem onClick={() => attempt(() => save({ title: mr.draft ? mr.title.replace(/^\s*(\[draft\]|draft:|\(draft\))\s*/i, "") : `Draft: ${mr.title}` }))}>{mr.draft ? t("Mark as ready") : t("Mark as draft")}</MenuItem>}
              <MenuItem onClick={() => attempt(toggle, doneText(open ? t("Close merge request") : t("Reopen merge request")))}>{open ? t("Close merge request") : t("Reopen merge request")}</MenuItem>
            </Dropdown>
          )}
        </div>
      </div>
      <p className="item-sub">
        <Badge kind={open ? "success" : mr.state === "merged" ? "info" : "danger"}>{open ? t("Open") : mr.state === "merged" ? t("Merged") : t("Closed")}</Badge>{mr.draft && <Badge kind="warning">{t("Draft")}</Badge>}
        <UserLink user={mr.author} /> <span className="muted">{t("requested to merge")}</span> <Link className="ref" to={`${at}/tree/${encPath(mr.source_branch)}`}><FiGitBranch aria-hidden /> {mr.source_branch}</Link><CopyButton text={mr.source_branch} title={t("Copy branch name")} /> <span className="muted">{t("into")}</span> <Link className="ref" to={`${at}/tree/${encPath(mr.target_branch)}`}>{mr.target_branch}</Link> <span className="muted"><Time at={mr.created_at} /></span>
      </p>
      <Tabs label={t("Merge request")} items={[
        { to: base, label: t("Overview"), active: !tab, count: comments || undefined },
        { to: `${base}/commits`, label: t("Commits"), active: tab === "commits", count: commits.page?.total },
        { to: `${base}/pipelines`, label: t("Pipelines"), active: tab === "pipelines" },
        { to: `${base}/diffs`, label: t("Changes"), active: tab === "diffs", count: mr.changes_count },
      ]} />
      {unresolved > 0 && <p className="unresolved"><FiMessageSquare aria-hidden /> {tn(unresolved, "{n} unresolved thread", "{n} unresolved threads")}</p>}
      {!tab && (
        <div className="with-side">
          <div>
            <Description item={mr} project={project} name={name} can={can} save={save} editing={editing} setEditing={setEditing} />
            <ItemReactions path={url} user={user} />
            <MergeBox mr={mr} project={project} scope={scope} at={at} level={level} user={user} save={save} reload={reload} talk={talk} />
            <DiscussionList talk={talk} project={project} name={name} user={user} level={level}
              where={(d) => d.notes[0].position && <Link className="mono" to={`${base}/diffs`}>{d.notes[0].position.new_path}:{d.notes[0].position.new_line || d.notes[0].position.old_line}</Link>}
              extra={(run, busy, text, send) => can && mr.state !== "merged" && <Action run={async () => { if (text.trim()) await run(send); await toggle(); }}>{text.trim() ? (open ? t("Comment and close") : t("Comment and reopen")) : open ? t("Close merge request") : t("Reopen merge request")}</Action>} />
          </div>
          <ItemSidebar item={mr} kind="merge_requests" scope={scope} at={at} user={user} can={level >= DEVELOPER} canLabel={level >= DEVELOPER} save={save} />
        </div>
      )}
      {tab === "commits" && <Loaded from={commits} empty={<Empty title={t("No commit")} />}>{(list) => <CommitList commits={list} at={at} page={commits.page} />}</Loaded>}
      {tab === "pipelines" && (
        <>
          {can && <div className="toolbar"><span className="push" /><Action kind="confirm" done={t("Pipeline successfully started")} run={async () => { await api.post(`${url}/pipelines`); pipelines.reload(); }}>{t("Run pipeline")}</Action></div>}
          <Loaded from={pipelines} empty={<Empty title={t("No pipeline ran for this merge request")} />}>{(list) => <PipelineTable pipelines={list} at={at} scope={scope} level={level} reload={pipelines.reload} />}</Loaded>
          <Pager page={pipelines.page} />
        </>
      )}
      {tab === "diffs" && <Changes {...{ mr, scope, at, user, talk, project, name, level }} />}
      {editing && tab && <Modal wide title={t("Edit merge request")} onClose={() => setEditing(false)}><Description item={mr} project={project} name={name} can save={save} editing setEditing={setEditing} /></Modal>}
      {checkout && <CheckOut mr={mr} project={project} onClose={() => setCheckout(false)} />}
    </>
  );
}
