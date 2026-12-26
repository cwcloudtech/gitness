import { FiDownload, FiGitBranch, FiTag, FiTrash2 } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { api, enc } from "../lib/api";
import { encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Branch, Project, Tag as TagData } from "../types";
import { Badge, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, Select } from "../ui/controls";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import { FilterBox } from "../ui/pickers";

export function Branches({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("Branches"), name], { crumbs: [[t("Branches")]], index: project.visibility === "public" });
  const [query, setQuery] = useQuery();
  const sort = query.get("sort") || "updated_desc";
  const list = usePaged<Branch[]>(`${scope}/repository/branches`, { search: query.get("search"), sort });
  return (
    <>
      <PageHead title={t("Branches")}>
        {level >= MAINTAINER && <Action title={t("Delete merged branches")} confirm={t("Every branch already merged into {name} is deleted, except the protected ones.", { name: project.default_branch })} done={t("The merged branches are being deleted")}
          run={async () => { await api.del(`${scope}/repository/merged_branches`); list.reload(); }}>{t("Delete merged branches")}</Action>}
        {level >= DEVELOPER && <Button kind="confirm" to={`${at}/branches/new`}>{t("New branch")}</Button>}
      </PageHead>
      <div className="filters">
        <FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Filter by branch name")} />
        <Select aria-label={t("Sort by")} prefix={t("Sort by")} value={sort} onChange={(next) => setQuery({ sort: next })} options={[["updated_desc", t("Last updated")], ["updated_asc", t("Oldest updated")], ["name_asc", t("Name")]]} />
      </div>
      <Loaded from={list} empty={<Empty title={t("No branch matches")} />}>
        {(branches) => (
          <ul className="rows">
            {branches.map((b) => (
              <li className="row" key={b.name}>
                <div className="grow">
                  <div className="row-title"><FiGitBranch aria-hidden /> <Link className="mono" to={`${at}/tree/${encPath(b.name)}`}>{b.name}</Link>{b.default && <Badge kind="info">{t("default")}</Badge>}{b.protected && <Badge kind="success">{t("protected")}</Badge>}{b.merged && !b.default && <Badge>{t("merged")}</Badge>}</div>
                  <div className="row-sub muted"><Link className="mono" to={`${at}/commit/${b.commit.id}`}>{b.commit.short_id}</Link><span className="ellipsis">{b.commit.title}</span><Time at={b.commit.committed_date} /></div>
                </div>
                <div className="actions">
                  {!b.default && <Button small className="desktop-only" to={`${at}/compare/${encPath(project.default_branch)}...${encPath(b.name)}`}>{t("Compare")}</Button>}
                  {!b.default && level >= DEVELOPER && <Button small className="desktop-only" to={`${at}/merge_requests/new?source_branch=${enc(b.name)}`}>{t("New merge request")}</Button>}
                  {!b.default && level >= DEVELOPER && <Action small icon={FiTrash2} title={t("Delete branch")} aria-label={t("Delete branch {name}", { name: b.name })} confirm={t("The branch {name} is deleted. Its commits which aren't merged are lost.", { name: b.name })} confirmLabel={t("Delete branch")} run={async () => { await api.del(`${scope}/repository/branches/${enc(b.name)}`); list.reload(); }} />}
                </div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function NewBranch({ project, scope, at, name }: ProjectPage) {
  usePage([t("New branch"), name], { crumbs: [[t("Branches"), `${at}/branches`], [t("New branch")]] });
  const navigate = useNavigate();
  const [query] = useSearchParams();
  return (
    <>
      <PageHead title={t("New branch")} />
      <Card><Form submit={t("Create branch")} onCancel={() => navigate(-1)} values={{ branch: query.get("branch_name") || "", ref: query.get("ref") || project.default_branch }}
        onSubmit={async (form) => navigate(`${at}/tree/${encPath((await api.post<Branch>(`${scope}/repository/branches`, form)).name)}`)}
        fields={[{ name: "branch", label: t("Branch name"), required: true, autoFocus: true }, { name: "ref", label: t("Create from"), required: true, hint: t("Existing branch name, tag, or commit SHA") }]} /></Card>
    </>
  );
}

const Downloads = ({ project, at, tag }: { project: Project; at: string; tag: string }) => ["zip", "tar.gz"].map((f) => <Button key={f} small icon={FiDownload} href={`${at}/archive/${encPath(tag)}/${project.path}-${tag.replaceAll("/", "-")}.${f}`} download>{f}</Button>);

export function Tags({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("Tags"), name], { crumbs: [[t("Tags")]], index: project.visibility === "public" });
  const [query, setQuery] = useQuery();
  const list = usePaged<TagData[]>(`${scope}/repository/tags`, { search: query.get("search"), order_by: query.get("order_by") || "updated" });
  return (
    <>
      <PageHead title={t("Tags")}>{level >= DEVELOPER && <Button kind="confirm" to={`${at}/tags/new`}>{t("New tag")}</Button>}</PageHead>
      <div className="filters">
        <FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Filter by tag name")} />
        <Select aria-label={t("Sort by")} prefix={t("Sort by")} value={query.get("order_by") || "updated"} onChange={(order) => setQuery({ order_by: order })} options={[["updated", t("Last updated")], ["version", t("Version")], ["name", t("Name")]]} />
      </div>
      <Loaded from={list} empty={<Empty title={query.get("search") ? t("No tag matches") : t("No tag yet")}>{t("A tag marks a point of the history, like a version.")}</Empty>}>
        {(tags) => (
          <ul className="rows">
            {tags.map((x) => (
              <li className="row" key={x.name}>
                <div className="grow">
                  <div className="row-title"><FiTag aria-hidden /> <Link className="mono" to={`${at}/tags/${encPath(x.name)}`}>{x.name}</Link>{x.protected && <Badge kind="success">{t("protected")}</Badge>}{x.release && <Badge kind="info">{t("release")}</Badge>}</div>
                  <div className="row-sub muted"><Link className="mono" to={`${at}/commit/${x.commit.id}`}>{x.commit.short_id}</Link><span className="ellipsis">{x.message || x.commit.title}</span><Time at={x.created_at || x.commit.committed_date} /></div>
                </div>
                <div className="actions">
                  <span className="desktop-only actions"><Downloads project={project} at={at} tag={x.name} /></span>
                  {level >= DEVELOPER && !x.release && <Button small className="desktop-only" to={`${at}/releases/new?tag_name=${enc(x.name)}`}>{t("Create release")}</Button>}
                  {level >= DEVELOPER && <Action small icon={FiTrash2} title={t("Delete tag")} aria-label={t("Delete tag {name}", { name: x.name })} confirm={t("The tag {name} is deleted.", { name: x.name })} confirmLabel={t("Delete tag")} run={async () => { await api.del(`${scope}/repository/tags/${enc(x.name)}`); list.reload(); }} />}
                </div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function Tag({ project, scope, at, name, rest }: ProjectPage) {
  usePage([rest, t("Tags"), name], { crumbs: [[t("Tags"), `${at}/tags`], [rest]], index: project.visibility === "public" });
  const tag = useApi<TagData>(`${scope}/repository/tags/${enc(rest)}`);
  return (
    <Loaded from={tag}>
      {(x) => (
        <>
          <PageHead title={x.name} sub={<><Link className="mono" to={`${at}/commit/${x.commit.id}`}>{x.commit.short_id}</Link> {x.commit.title} · <Time at={x.commit.committed_date} /></>}><Button to={`${at}/tree/${encPath(x.name)}`}>{t("Browse files")}</Button><Button to={`${at}/commits/${encPath(x.name)}`}>{t("Commits")}</Button><Downloads project={project} at={at} tag={x.name} /></PageHead>
          {x.message && <Card><pre className="message">{x.message}</pre></Card>}
          {x.release?.description && <Card title={t("Release notes")}><Markdown text={x.release.description} context={{ project: name }} /></Card>}
        </>
      )}
    </Loaded>
  );
}

export function NewTag({ project, scope, at, name }: ProjectPage) {
  usePage([t("New tag"), name], { crumbs: [[t("Tags"), `${at}/tags`], [t("New tag")]] });
  const navigate = useNavigate();
  const [query] = useSearchParams();
  return (
    <>
      <PageHead title={t("New tag")} />
      <Card><Form submit={t("Create tag")} onCancel={() => navigate(-1)} values={{ tag_name: query.get("tag_name") || "", ref: query.get("ref") || project.default_branch }}
        onSubmit={async (form) => navigate(`${at}/tags/${encPath((await api.post<TagData>(`${scope}/repository/tags`, form)).name)}`)}
        fields={[
          { name: "tag_name", label: t("Tag name"), required: true, autoFocus: true },
          { name: "ref", label: t("Create from"), required: true, hint: t("Existing branch name, tag, or commit SHA") },
          { name: "message", label: t("Message"), type: "textarea", hint: t("With a message, an annotated tag is created. Without it, a lightweight one.") },
        ]} /></Card>
    </>
  );
}
