import type { ReactNode } from "react";
import { FiGitBranch, FiMessageSquare, FiStar } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { day } from "../lib/format";
import { roleName } from "../lib/access";
import type { Group, Issue, Label as LabelData, MergeRequest, Project } from "../types";
import { Avatar, Badge, Label, Members, Time, Visibility } from "./bits";
import { CiIcon } from "./ci";
import { MarkdownLine } from "./Markdown";

export const ProjectRow = ({ project: p, relative }: { project: Project; relative?: boolean }) => (
  <li className="row">
    <Avatar of={p} square size={40} />
    <div className="grow">
      <div className="row-title">
        <Link to={`/${p.path_with_namespace}`}>{!relative && <span className="muted">{p.namespace?.name} / </span>}<strong>{p.name}</strong></Link>
        <Visibility level={p.visibility} />
        {p.permissions?.project_access && <Badge>{roleName(p.permissions.project_access.access_level)}</Badge>}
        {p.archived && <Badge kind="warning">{t("Archived")}</Badge>}
        {p.topics?.map((x) => <Badge key={x}>{x}</Badge>)}
      </div>
      {p.description && <p className="muted ellipsis"><MarkdownLine text={p.description} project={p.path_with_namespace} /></p>}
    </div>
    <div className="row-end muted">
      <span className="icon-line" title={t("Stars")}><FiStar aria-hidden /> {p.star_count}</span>
      <span className="icon-line desktop-only" title={t("Forks")}><FiGitBranch aria-hidden /> {p.forks_count}</span>
      <span className="desktop-only">{t("Updated")} <Time at={p.last_activity_at} /></span>
    </div>
  </li>
);

export const GroupRow = ({ group: g }: { group: Group }) => (
  <li className="row">
    <Avatar of={g} square size={40} />
    <div className="grow">
      <div className="row-title"><Link to={`/groups/${g.full_path}`}><strong>{g.full_name}</strong></Link><Visibility level={g.visibility} /></div>
      {g.description && <p className="muted ellipsis"><MarkdownLine text={g.description} /></p>}
    </div>
  </li>
);

export type ItemKind = "issues" | "merge_requests";
type Labels = (string | LabelData)[];
/** An issue or a merge request, as a list shows it. */
export type Item = Omit<Pick<Issue | MergeRequest, keyof Issue & keyof MergeRequest>, "labels"> & { labels: Labels } & Partial<Pick<Issue, "due_date"> & Pick<MergeRequest, "target_branch" | "head_pipeline">>;
export const labelName = (label: Labels[number]) => (typeof label === "string" ? label : label.name);

const pathOf = (item: Item, kind: ItemKind) => item.references?.full?.split(kind === "issues" ? "#" : "!")[0] || new URL(item.web_url).pathname.split("/-/")[0].slice(1);

/** An issue or a merge request in a list. `project`: its path, when the list is the one of a project. */
export function ItemRow({ item: x, kind, project, children }: { item: Item; kind: ItemKind; project?: string; children?: ReactNode }) {
  const path = project || pathOf(x, kind);
  const to = `/${path}/-/${kind}/${x.iid}`;
  const list = `/${path}/-/${kind}`;
  const closed = x.state !== "opened";
  return (
    <li className="row">
      {children}
      <div className="grow">
        <div className="row-title"><Link to={to} className={closed ? "muted" : ""}>{x.title}</Link></div>
        <div className="row-sub muted">
          <span>{project ? "" : path}{kind === "issues" ? "#" : "!"}{x.iid}</span>
          <span>{t("Created")} <Time at={x.created_at} /> {t("by")} <Link to={`/${x.author?.username}`}>{x.author?.name}</Link></span>
          {x.milestone && <Link to={`/${path}/-/milestones/${x.milestone.iid}`}>{x.milestone.title}</Link>}
          {x.due_date && <span className={x.state === "opened" && x.due_date < new Date().toISOString().slice(0, 10) ? "danger-text" : ""}>{t("Due {date}", { date: day(x.due_date) })}</span>}
          {x.target_branch && x.target_branch !== "main" && x.target_branch !== "master" && <span className="icon-line"><FiGitBranch aria-hidden /> {x.target_branch}</span>}
          {x.labels?.map((l) => <Label key={labelName(l)} label={l} to={`${list}?label_name[]=${encodeURIComponent(labelName(l))}`} />)}
        </div>
      </div>
      <div className="row-end muted">
        <span className="row-line">
          {x.state === "merged" && <Badge kind="info">{t("Merged")}</Badge>}
          {x.state === "closed" && <Badge kind="danger">{t("Closed")}</Badge>}
          {x.head_pipeline && <CiIcon status={x.head_pipeline.status} to={`/${path}/-/pipelines/${x.head_pipeline.id}`} />}
          {x.assignees?.length > 0 && <Members list={x.assignees} size={20} />}
          {x.user_notes_count > 0 && <span className="icon-line" title={t("Comments")}><FiMessageSquare aria-hidden /> {x.user_notes_count}</span>}
        </span>
        <span className="desktop-only">{t("Updated")} <Time at={x.updated_at} /></span>
      </div>
    </li>
  );
}
