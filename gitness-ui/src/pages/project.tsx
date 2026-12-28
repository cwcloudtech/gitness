import { useState } from "react";
import { FiBell, FiEye, FiCode, FiDownload, FiGitBranch, FiGitCommit, FiPlus, FiStar, FiTag } from "react-icons/fi";
import { LuScale } from "react-icons/lu";
import { Link, Navigate, useNavigate } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, MAINTAINER, ownsProjects } from "../lib/access";
import { api } from "../lib/api";
import { encPath, ideUrl } from "../lib/format";
import { languageColor } from "../lib/languages";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import { Alert, Avatar, Badge, Card, Failure, PageHead, Skeleton, Time, Visibility } from "../ui/bits";
import { Action, Button, CopyField, Dropdown, MenuItem } from "../ui/controls";
import { Events } from "../ui/events";
import { Markdown } from "../ui/Markdown";
import { NotificationPicker } from "../ui/notifications";
import { RefPicker } from "../ui/pickers";
import { FileTable, LastCommit, Readme } from "../ui/repository";
import { doneText } from "../ui/done";
import type { Problem } from "../lib/api";
import type { ProjectPage, OpenPage } from "../routes";
import type { Project, TreeEntry } from "../types";

export function ById({ id }: OpenPage) {
  const { data, error } = useApi<Project>(`/projects/${id}`);
  if (error) return <Failure error={error} />;
  return data ? <Navigate replace to={`/${data.path_with_namespace}`} /> : <Skeleton />;
}

const CloneMenu = ({ project, gitRef }: { project: Project; gitRef: string }) => (
  <Dropdown kind="confirm" label={t("Code")} icon={FiCode} align="right" panelClass="panel-clone">
    {() => (
      <>
        {project.repository_type === "scion" && <CopyField label={t("Clone with the gitness CLI")} value={`gitness scion clone ${project.path_with_namespace}`} />}
        <CopyField label={t("Clone with SSH")} value={project.ssh_url_to_repo} />
        <CopyField label={t("Clone with HTTP")} value={project.http_url_to_repo} />
        {gitRef && <p className="muted">{t("Download source code")}</p>}
        {gitRef && <div className="actions">{["zip", "tar.gz", "tar"].map((f) => <Button key={f} small icon={FiDownload} href={`/${project.path_with_namespace}/-/archive/${encPath(gitRef)}/${project.path}-${gitRef.replaceAll("/", "-")}.${f}`} download>{f}</Button>)}</div>}
      </>
    )}
  </Dropdown>
);

const Languages = ({ scope }: { scope: string }) => {
  const list = Object.entries(useApi<Record<string, number>>(`${scope}/languages`).data || {}).sort((a, b) => b[1] - a[1]).slice(0, 8);
  if (!list.length) return null;
  return (
    <div className="languages">
      <div className="language-bar" aria-hidden>{list.map(([name, pct], i) => <span key={name} style={{ width: `${pct}%`, background: languageColor(name, i) }} />)}</div>
      <ul>{list.map(([name, pct], i) => <li key={name}><i style={{ background: languageColor(name, i) }} aria-hidden /> {name} <span className="muted">{pct}%</span></li>)}</ul>
    </div>
  );
};

type Start = Pick<ProjectPage, "project" | "at" | "level">;

const EmptyRepository = ({ project, at, level }: Start) => (
  <Card title={t("The repository for this project is empty")}>
    {level >= DEVELOPER ? (
      <>
        <p>{t("Create a file here, or push a repository from your computer.")}</p>
        <div className="actions"><Button kind="confirm" icon={FiPlus} to={`${at}/new/${encPath(project.default_branch || "main")}`}>{t("New file")}</Button></div>
        <h3>{t("Create a new repository")}</h3>
        <pre className="commands">{`git clone ${project.ssh_url_to_repo}\ncd ${project.path}\ngit switch --create ${project.default_branch || "main"}\ntouch README.md\ngit add README.md\ngit commit -m "Add README"\ngit push --set-upstream origin ${project.default_branch || "main"}`}</pre>
        <h3>{t("Push an existing repository")}</h3>
        <pre className="commands">{`cd existing_repo\ngit remote add origin ${project.ssh_url_to_repo}\ngit push --set-upstream origin --all\ngit push --set-upstream origin --tags`}</pre>
      </>
    ) : <p>{t("Nothing was pushed yet.")}</p>}
  </Card>
);

/** What to do first in a scion project, until it has a file. */
const FirstChangeset = ({ project, at, level }: Start) => (
  <Card title={t("The repository for this project is empty")}>
    {level >= DEVELOPER ? (
      <>
        <p>{t("Create a file here, or send a first changeset from your computer with the gitness CLI.")}</p>
        <div className="actions"><Button kind="confirm" icon={FiPlus} to={`${at}/new/${encPath(project.default_branch)}`}>{t("New file")}</Button></div>
        <pre className="commands">{`gitness scion clone ${project.path_with_namespace}\ncd ${project.path}\necho "# ${project.name}" > README.md\ngitness scion commit -m "Add README"\ngitness scion land`}</pre>
      </>
    ) : <p>{t("Nothing was pushed yet.")}</p>}
  </Card>
);

export function Overview({ project, scope, at, name, level, user, setProject }: ProjectPage) {
  usePage([project.name, name], { index: project.visibility === "public", description: project.description });
  const navigate = useNavigate();
  const ref = project.default_branch;
  const starred = useApi<Project[]>(user && "/projects", { starred: true, search: project.path, per_page: 100, simple: true });
  const [star, setStar] = useState<boolean | null>(null);
  const isStarred = star ?? !!starred.data?.some((p) => p.id === project.id);
  const commits = useApi<{ count: number }>(!project.empty_repo && `${scope}/repository/commits/${encodeURIComponent(ref)}/sequence`).data?.count;
  const branches = useApi(!project.empty_repo && `${scope}/repository/branches`, { per_page: 1 }).page?.total;
  const tags = useApi(!project.empty_repo && `${scope}/repository/tags`, { per_page: 1 }).page?.total;
  const scion = project.repository_type === "scion";
  const waiting = useApi<unknown[]>(scion && level >= DEVELOPER && `${scope}/scion/changes`).data?.length;
  const files = useApi<TreeEntry[]>(scion && `${scope}/repository/tree`, { ref, per_page: 1 });
  const toggleStar = async () => {
    // 304: it was already so in another tab.
    const p = await api.post<Project>(`${scope}/${isStarred ? "unstar" : "star"}`).catch((e: Problem) => {
      if (e.status !== 304) throw e;
    });
    setStar(!isStarred);
    if (p) setProject((old) => old && ({ ...old, star_count: p.star_count }));
  };
  return (
    <>
      <div className="project-head">
        <Avatar of={project} square size={48} />
        <h1>{project.name} <Visibility level={project.visibility} />{scion && <> <Badge kind="info">Scion</Badge></>}</h1>
        <div className="actions">
          {user && <NotificationPicker path={`/projects/${project.id}`} />}
          {user && <Action small icon={FiStar} run={toggleStar} done={doneText(isStarred ? t("Unstar") : t("Star"))} aria-pressed={isStarred}>{`${isStarred ? t("Unstar") : t("Star")} · ${project.star_count}`}</Action>}
          {ownsProjects(user) && <Button small icon={FiGitBranch} to={`${at}/forks/new`}>{`${t("Fork")} · ${project.forks_count}`}</Button>}
        </div>
      </div>
      {project.archived && <Alert kind="warning">{t("This project is archived: it's read-only.")}</Alert>}
      {project.repository_converting && <Alert kind="info">{t("The repository is being converted: it's read-only until the end.")}</Alert>}
      {project.forked_from_project && <p className="muted">{t("Forked from")} <Link to={`/${project.forked_from_project.path_with_namespace}`}>{project.forked_from_project.name_with_namespace}</Link></p>}
      {project.description && <Markdown text={project.description} context={{ project: name, projectId: project.id, ref }} />}
      {project.topics?.length > 0 && <p className="badges">{project.topics.map((x) => <Badge key={x}>{x}</Badge>)}</p>}
      {project.empty_repo ? <EmptyRepository project={project} at={at} level={level} /> : (
        <>
          <ul className="stats">
            <li><Link to={`${at}/commits/${encPath(ref)}`}><FiGitCommit aria-hidden /> {commits == null ? t("Commits") : tn(commits, "{n} commit", "{n} commits")}</Link></li>
            <li><Link to={`${at}/branches`}><FiGitBranch aria-hidden /> {branches == null ? t("Branches") : tn(branches, "{n} branch", "{n} branches")}</Link></li>
            <li><Link to={`${at}/tags`}><FiTag aria-hidden /> {tags == null ? t("Tags") : tn(tags, "{n} tag", "{n} tags")}</Link></li>
            {!!waiting && waiting > 0 && <li><Link to={`${at}/changes`}><FiEye aria-hidden /> {tn(waiting, "{n} change to review", "{n} changes to review")}</Link></li>}
            {project.license && project.license_url && <li><Link to={`${at}/blob/${project.license_url.split("/-/blob/")[1]}`} title={t("License")}><LuScale aria-hidden /> {project.license.key === "other" ? t("License") : project.license.nickname || project.license.name}</Link></li>}
            <li className="muted">{t("Created")} <Time at={project.created_at} /></li>
          </ul>
          <Languages scope={scope} />
          <div className="toolbar">
            <RefPicker project={project} value={ref} onPick={(r) => navigate(`${at}/tree/${encPath(r)}`)} />
            {level >= DEVELOPER && (
              <Dropdown icon={FiPlus} title={t("Add")}>
                <MenuItem to={`${at}/new/${encPath(ref)}`}>{t("New file")}</MenuItem>
                <MenuItem to={ideUrl(name, ref)}>{t("Web IDE")}</MenuItem>
                {project.jobs_enabled && <MenuItem to={`${at}/ci/editor`}>{t("CI/CD configuration")}</MenuItem>}
                <MenuItem to={`${at}/branches/new`}>{t("New branch")}</MenuItem>
                <MenuItem to={`${at}/tags/new`}>{t("New tag")}</MenuItem>
              </Dropdown>
            )}
            <span className="push" />
            <Button to={`${at}/commits/${encPath(ref)}`} className="desktop-only">{t("History")}</Button>
            <CloneMenu project={project} gitRef={ref} />
          </div>
          {files.data?.length === 0 ? <FirstChangeset project={project} at={at} level={level} /> : (
            <>
              <LastCommit project={project} gitRef={ref} at={at} />
              <FileTable project={project} gitRef={ref} path="" at={at} />
              <Readme project={project} gitRef={ref} path="" />
            </>
          )}
        </>
      )}
      {level >= MAINTAINER && project.auto_devops_enabled && <Alert><FiBell aria-hidden /> {t("Auto DevOps builds, tests and deploys this project when it has no CI/CD configuration file.")} <Link to={`${at}/settings/ci_cd`}>{t("Settings")}</Link></Alert>}
    </>
  );
}

export function ProjectActivity({ scope, name }: ProjectPage) {
  usePage([t("Activity"), name], { crumbs: [[t("Activity")]] });
  return <><PageHead title={t("Activity")} /><Events path={`${scope}/events`} project={name} /></>;
}
