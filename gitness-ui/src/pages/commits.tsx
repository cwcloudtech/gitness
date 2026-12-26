import { useState } from "react";
import { FiFolder, FiRefreshCw } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER } from "../lib/access";
import { api } from "../lib/api";
import { dateTime, encPath } from "../lib/format";
import { usePage } from "../lib/page";
import type { Crumb } from "../lib/page";
import { useRefPath } from "../lib/refs";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Commit as CommitData, Compare as Comparison, Diff, MergeRequest, NetworkRef, With } from "../types";
import { Badge, Card, Empty, Loaded, PageHead, Skeleton } from "../ui/bits";
import { CiBadge } from "../ui/ci";
import { Button, CopyButton, Dropdown, MenuItem, Modal, Tabs } from "../ui/controls";
import Diffs from "../ui/Diff";
import { Discussions } from "../ui/discussion";
import { Form } from "../ui/form";
import { FilterBox, RefPicker } from "../ui/pickers";
import { CommitAvatar, CommitList, CommitName } from "../ui/repository";
import { PathBar } from "./files";

export function Commits({ project, scope, at, name, rest = "" }: ProjectPage) {
  const where = useRefPath(project, rest);
  usePage([t("Commits"), where?.path, where?.ref, name], { crumbs: [[t("Commits")]], index: project.visibility === "public" });
  const [query, setQuery] = useQuery();
  const list = usePaged<CommitData[]>(where && `${scope}/repository/commits`, { ref_name: where?.ref, path: where?.path, search: query.get("search"), author: query.get("author"), per_page: 40 });
  if (project.empty_repo) return <Empty title={t("The repository for this project is empty")} />;
  if (!where) return <Skeleton />;
  return (
    <>
      <div className="toolbar"><PathBar project={project} gitRef={where.ref} path={where.path} at={at} kind="commits" /><span className="push" /><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Search by message")} /></div>
      <Loaded from={list} empty={<Empty title={t("No commit matches")} />}>{(commits) => <CommitList commits={commits} at={at} page={list.page} />}</Loaded>
    </>
  );
}

type Change = "revert" | "cherry-pick";
interface PickProps extends Pick<ProjectPage, "project" | "scope" | "at" | "user"> {
  commit: CommitData;
  action: Change;
  onClose: () => void;
}

/** Applies or undoes a commit on a branch, directly or in a new branch with a merge request. */
function Pick({ project, scope, at, commit, action, user, onClose }: PickProps) {
  const navigate = useNavigate();
  const [target, setTarget] = useState(project.default_branch);
  const title = action === "revert" ? t("Revert this commit") : t("Cherry-pick this commit");
  const run = async ({ request }: { request: boolean }) => {
    let branch = target;
    if (request) {
      branch = `${action}-${commit.short_id}`;
      await api.post(`${scope}/repository/branches`, { branch, ref: target });
    }
    const made = await api.post<CommitData>(`${scope}/repository/commits/${commit.id}/${action === "revert" ? "revert" : "cherry_pick"}`, { branch });
    navigate(request ? `${at}/merge_requests/new?source_branch=${encodeURIComponent(branch)}&target_branch=${encodeURIComponent(target)}` : `${at}/commit/${made.id}`);
  };
  return (
    <Modal title={title} onClose={onClose}>
      <div className="field"><span className="legend">{t("Branch")}</span><RefPicker project={project} value={target} tags={false} onPick={setTarget} /></div>
      <Form submit={title} onSubmit={run} onCancel={onClose} values={{ request: true }} fields={[{ name: "request", label: t("Start a new merge request with these changes"), type: "checkbox", hint: user && t("In the branch {name}.", { name: `${action}-${commit.short_id}` }) }]} />
    </Modal>
  );
}

type TabText = [key: string, label: string, count?: number | null];

export function Commit({ project, scope, at, name, sha, level, user }: ProjectPage) {
  const commit = useApi<CommitData>(`${scope}/repository/commits/${sha}`, { stats: true });
  const c = commit.data;
  usePage([c?.title || sha, t("Commits"), name], { crumbs: [[t("Commits"), `${at}/commits/${encPath(project.default_branch || "")}`], [sha.slice(0, 8)]], index: project.visibility === "public" });
  const diff = useApi<Diff[]>(`${scope}/repository/commits/${sha}/diff`, { per_page: 100 });
  const refs = useApi<NetworkRef[]>(`${scope}/repository/commits/${sha}/refs`, { per_page: 100 }).data || [];
  const requests = useApi<MergeRequest[]>(c && `${scope}/repository/commits/${sha}/merge_requests`).data || [];
  const [action, setAction] = useState<Change | "">("");
  const [tab, setTab] = useState("changes");
  return (
    <Loaded from={commit}>
      {(c) => (
        <>
          <PageHead title={c.title} sub={<><span className="user-link"><CommitAvatar commit={c} size={20} /> <CommitName commit={c} /></span> · {dateTime(c.authored_date)}{c.committer_name !== c.author_name && ` · ${t("committed by {name}", { name: c.committer_name })}`}</>}>
            <Button icon={FiFolder} to={`${at}/tree/${c.id}`}>{t("Browse files")}</Button>
            {level >= DEVELOPER && (
              <Dropdown label={t("Options")} align="right">
                <MenuItem onClick={() => setAction("revert")}>{t("Revert")}</MenuItem>
                <MenuItem onClick={() => setAction("cherry-pick")}>{t("Cherry-pick")}</MenuItem>
                <MenuItem to={`${at}/tags/new?ref=${c.id}`}>{t("Create tag")}</MenuItem>
              </Dropdown>
            )}
          </PageHead>
          <Card>
            {c.message!.trim() !== c.title && <pre className="message">{c.message!.slice(c.title.length).trim()}</pre>}
            <dl className="facts">
              <dt>{t("Commit")}</dt><dd className="mono">{c.id} <CopyButton text={c.id} /></dd>
              {c.changeset_id && <><dt>{t("Changeset")}</dt><dd className="mono">{c.changeset_id} <CopyButton text={c.changeset_id} /></dd></>}
              {c.change_id && <><dt>{t("Change")}</dt><dd className="mono">{c.change_id} <CopyButton text={c.change_id} /></dd></>}
              {c.parent_ids.length > 0 && <><dt>{tn(c.parent_ids.length, "Parent", "Parents")}</dt><dd className="mono">{c.parent_ids.map((p) => <Link key={p} to={`${at}/commit/${p}`}>{p.slice(0, 8)} </Link>)}</dd></>}
              {refs.length > 0 && <><dt>{t("Branches and tags")}</dt><dd className="badges">{refs.slice(0, 12).map((r) => <Link key={r.type + r.name} to={`${at}/${r.type === "tag" ? "tags" : "commits"}/${encPath(r.name)}`}><Badge>{r.name}</Badge></Link>)}{refs.length > 12 && ` +${refs.length - 12}`}</dd></>}
              {requests.length > 0 && <><dt>{t("Merge requests")}</dt><dd>{requests.map((m) => <Link key={m.id} to={`${at}/merge_requests/${m.iid}`}>!{m.iid} {m.title} </Link>)}</dd></>}
              {c.last_pipeline && <><dt>{t("Pipeline")}</dt><dd><CiBadge status={c.last_pipeline.status} to={`${at}/pipelines/${c.last_pipeline.id}`} /> #{c.last_pipeline.id}</dd></>}
            </dl>
          </Card>
          <Tabs label={t("Commit")} items={([["changes", t("Changes"), diff.page?.total ?? diff.data?.length], ["comments", t("Comments")]] satisfies TabText[]).map(([k, label, count]: TabText) => ({ label, count, active: tab === k, onClick: () => setTab(k) }))} />
          {tab === "changes" ? <Loaded from={diff}>{(files) => <Diffs files={files} at={at} scope={scope} sha={c.id} />}</Loaded>
            : <Discussions path={`${scope}/repository/commits/${sha}`} project={project} name={name} user={user} level={level} />}
          {action && <Pick project={project} scope={scope} at={at} commit={c} action={action} user={user} onClose={() => setAction("")} />}
        </>
      )}
    </Loaded>
  );
}

export function Compare({ project, scope, at, name, rest = "", level }: ProjectPage) {
  const [, first, second] = /^(.*?)\.{2,3}(.*)$/.exec(rest) || [];
  const navigate = useNavigate();
  const [from, setFrom] = useState(first || project.default_branch);
  const [to, setTo] = useState(second || project.default_branch);
  usePage([rest || t("Compare revisions"), name], { crumbs: [[t("Compare revisions"), `${at}/compare`], ...(rest ? [[rest]] satisfies Crumb[] : [])] });
  const straight = /[^.]\.\.[^.]/.test(rest);
  const result = useApi<With<Comparison, { commit: CommitData | null; commits: CommitData[] }>>(first && second && `${scope}/repository/compare`, { from: first, to: second, straight });
  return (
    <>
      <PageHead title={t("Compare revisions")} sub={t("What changed on the source since it left the target.")} />
      <div className="toolbar">
        <span className="muted">{t("Source")}</span><RefPicker project={project} value={to} onPick={setTo} />
        <Button icon={FiRefreshCw} title={t("Swap")} aria-label={t("Swap")} onClick={() => { setFrom(to); setTo(from); }} />
        <span className="muted">{t("Target")}</span><RefPicker project={project} value={from} onPick={setFrom} />
        <Button kind="confirm" to={`${at}/compare/${encPath(from)}...${encPath(to)}`}>{t("Compare")}</Button>
        {level >= DEVELOPER && first && second && (result.data?.commits.length || 0) > 0 && <Button onClick={() => navigate(`${at}/merge_requests/new?source_branch=${encodeURIComponent(second)}&target_branch=${encodeURIComponent(first)}`)}>{t("Create merge request")}</Button>}
      </div>
      {first && second && (
        <Loaded from={result}>
          {(r) => (r.commits.length || r.diffs.length ? (
            <>
              <h2>{tn(r.commits.length, "{n} commit", "{n} commits")}</h2>
              <CommitList commits={[...r.commits].reverse().slice(0, 100)} at={at} />
              <Diffs files={r.diffs} at={at} scope={scope} sha={r.commit?.id} />
            </>
          ) : <Empty title={t("There isn't anything to compare")} />)}
        </Loaded>
      )}
    </>
  );
}
