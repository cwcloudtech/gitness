import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import type { Params } from "../lib/api";
import { encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { OpenPage } from "../routes";
import type { Group, Project, User } from "../types";
import { Empty, Loaded, PageHead, Pager, UserLink } from "../ui/bits";
import { Button, Tabs } from "../ui/controls";
import { FileIcon } from "../ui/FileIcon";
import { GroupRow, ItemRow, ProjectRow } from "../ui/lists";
import type { Item } from "../ui/lists";
import { FilterBox } from "../ui/pickers";
import { CommitList } from "../ui/repository";

/** A part of a file which matches. */
interface FoundText {
  path: string;
  ref: string;
  startline: number;
  data: string;
}

export function Search({ user }: Pick<OpenPage, "user">) {
  usePage(t("Search"), { crumbs: [[t("Search")]] });
  const [query, setQuery] = useQuery();
  const search = query.get("search") || "";
  const id = query.get("project_id");
  const project = useApi<Project>(id && `/projects/${id}`).data;
  const inside = `/projects/${id}`;
  // scope: [name, path, parameters]
  const scopes: Record<string, [name: string, path: string, params: Params]> = id
    ? { blobs: [t("Code"), `${inside}/search`, { scope: "blobs", search }], issues: [t("Issues"), `${inside}/issues`, { search }], merge_requests: [t("Merge requests"), `${inside}/merge_requests`, { search }], commits: [t("Commits"), `${inside}/repository/commits`, { search }] }
    : {
        projects: [t("Projects"), "/projects", { search }], groups: [t("Groups"), "/groups", { search }],
        ...(user && { issues: [t("Issues"), "/issues", { scope: "all", search }], merge_requests: [t("Merge requests"), "/merge_requests", { scope: "all", search }], users: [t("Users"), "/users", { search }] }),
      };
  const scope = Object.hasOwn(scopes, query.get("scope") || "") ? query.get("scope")! : Object.keys(scopes)[0];
  const [, path, params] = scopes[scope];
  // What is found depends on the scope: only its own row reads it.
  const list = usePaged<never[]>(search && (!id || project) && path, params);
  const at = project && `/${project.path_with_namespace}/-`;
  const rows: Record<string, (x: never, i: number) => ReactNode> = {
    projects: (x: Project) => <ProjectRow key={x.id} project={x} />,
    groups: (x: Group) => <GroupRow key={x.id} group={x} />,
    issues: (x: Item) => <ItemRow key={x.id} item={x} kind="issues" project={project?.path_with_namespace} />,
    merge_requests: (x: Item) => <ItemRow key={x.id} item={x} kind="merge_requests" project={project?.path_with_namespace} />,
    users: (x: User) => <li className="row" key={x.id}><UserLink user={x} size={32} /> <span className="muted">@{x.username}</span></li>,
    blobs: (x: FoundText, i) => (
      <li className="row" key={i}>
        <div className="grow"><FileIcon path={x.path} /> <Link className="mono" to={`${at}/blob/${encPath(x.ref)}/${encPath(x.path)}#L${x.startline}`}>{x.path}</Link><pre className="commands">{x.data?.replace(/\n$/, "").split("\n").map((l, n) => `${String(x.startline + n).padStart(5)}  ${l}`).join("\n")}</pre></div>
      </li>
    ),
  };
  return (
    <>
      <PageHead title={project ? t("Search in {name}", { name: project.name_with_namespace }) : t("Search")}>{id && <Button onClick={() => setQuery({ project_id: "", scope: "" })}>{t("Search everywhere")}</Button>}</PageHead>
      <FilterBox key={id} value={search} onChange={(v) => setQuery({ search: v })} autoFocus={!search} />
      <Tabs label={t("Search")} items={Object.entries(scopes).map(([k, [label]]) => ({ label, active: scope === k, count: scope === k ? list.page?.total : undefined, onClick: () => setQuery({ scope: k }) }))} />
      {!search ? <Empty title={t("What are you looking for?")} /> : (
        <Loaded from={list} empty={<Empty title={t("Nothing found")}>{t("Nothing matches {text}.", { text: search })}</Empty>}>
          {(data) => (scope === "commits" ? <CommitList commits={data} at={at!} /> : <ul className="rows">{data.map(rows[scope])}</ul>)}
        </Loaded>
      )}
      <Pager page={list.page} />
    </>
  );
}
