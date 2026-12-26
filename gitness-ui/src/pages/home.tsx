import type { ReactNode } from "react";
import { FiCheck } from "react-icons/fi";
import { Link, Navigate } from "react-router-dom";
import { t } from "../i18n";
import { ownsProjects } from "../lib/access";
import { api } from "../lib/api";
import { localPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useUser } from "../lib/session";
import type { Params } from "../lib/api";
import { usePaged, useQuery } from "../lib/useApi";
import type { Group, Project, Todo, User, With } from "../types";
import { Avatar, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, Select, Tabs } from "../ui/controls";
import type { Option } from "../ui/controls";
import { Events } from "../ui/events";
import { GroupRow, ItemRow, ProjectRow } from "../ui/lists";
import type { Item, ItemKind } from "../ui/lists";
import { FilterBox } from "../ui/pickers";
import type { OpenPage, SignedPage } from "../routes";

export function Home() {
  const user = useUser();
  return <Navigate replace to={user ? "/dashboard/projects" : "/explore"} />;
}

const sorts = (): Option[] => [
  ["last_activity_at:desc", t("Updated date")],
  ["created_at:desc", t("Created date")],
  ["name:asc", t("Name")],
  ["star_count:desc", t("Stars")],
];

interface ListProps {
  path?: string;
  params?: Params | null;
  empty?: ReactNode;
}

/** A list of projects with its search and its order. */
export function ProjectList({ path = "/projects", params, empty, relative }: ListProps & { relative?: boolean }) {
  const [query, setQuery] = useQuery();
  const sort = query.get("sort") || "last_activity_at:desc";
  const [order_by, direction] = sort.split(":");
  const list = usePaged<Project[]>(path, { ...params, search: query.get("name"), order_by, sort: direction });
  return (
    <>
      <div className="filters">
        <FilterBox value={query.get("name") || ""} onChange={(name) => setQuery({ name })} placeholder={t("Filter by name")} />
        <Select aria-label={t("Sort by")} prefix={t("Sort by")} value={sort} onChange={(next) => setQuery({ sort: next })} options={sorts()} />
      </div>
      <Loaded from={list} empty={query.get("name") ? <Empty title={t("No project matches")} /> : empty || <Empty title={t("No project yet")} />}>
        {(projects) => <ul className="rows">{projects.map((p) => <ProjectRow key={p.id} project={p} relative={relative} />)}</ul>}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function GroupList({ path = "/groups", params, empty }: ListProps) {
  const [query, setQuery] = useQuery();
  const list = usePaged<Group[]>(path, { ...params, search: query.get("name") });
  return (
    <>
      <div className="filters"><FilterBox value={query.get("name") || ""} onChange={(name) => setQuery({ name })} placeholder={t("Filter by name")} /></div>
      <Loaded from={list} empty={query.get("name") ? <Empty title={t("No group matches")} /> : empty || <Empty title={t("No group yet")} />}>
        {(groups) => <ul className="rows">{groups.map((g) => <GroupRow key={g.id} group={g} />)}</ul>}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function ExploreProjects({ rest }: OpenPage) {
  usePage(t("Explore projects"), { crumbs: [[t("Explore"), "/explore"], [t("Projects")]], index: true, description: t("The public projects hosted on this gitness: source code, issues, merge requests and pipelines.") });
  return (
    <>
      <PageHead title={t("Explore projects")} />
      <ProjectList params={rest === "starred" ? { order_by: "star_count" } : { archived: false }} />
    </>
  );
}

export function ExploreGroups() {
  usePage(t("Explore groups"), { crumbs: [[t("Explore"), "/explore"], [t("Groups")]], index: true });
  return <><PageHead title={t("Explore groups")} /><GroupList /></>;
}

const NewProjectButton = () => ownsProjects(useUser()) && <Button kind="confirm" to="/projects/new">{t("New project")}</Button>;

export function MyProjects({ rest = "" }: SignedPage) {
  const user = useUser()!;
  usePage(t("Projects"), { crumbs: [[t("Your work"), "/dashboard/projects"], [t("Projects")]] });
  const tabs: [key: string, label: string, params: Params | null][] = [
    ["", t("Member"), { membership: true, archived: false }],
    ["starred", t("Starred"), { starred: true }],
    ["personal", t("Personal"), null],
    ["inactive", t("Archived"), { membership: true, archived: true }],
  ];
  const [, , params] = tabs.find(([k]) => k === rest) || tabs[0];
  return (
    <>
      <PageHead title={t("Projects")}><Button to="/explore/projects">{t("Explore projects")}</Button><NewProjectButton /></PageHead>
      <Tabs label={t("Projects")} items={tabs.map(([k, label]) => ({ to: `/dashboard/projects${k && `/${k}`}`, label, active: k === rest }))} />
      <ProjectList key={rest} path={params ? "/projects" : `/users/${user.id}/projects`} params={params}
        empty={<Empty title={rest === "starred" ? t("No starred project") : t("No project yet")} action={!rest && <NewProjectButton />}>{!rest && t("A project holds a repository, its issues, its merge requests and its pipelines.")}</Empty>} />
    </>
  );
}

export function MyGroups() {
  const user = useUser()!;
  usePage(t("Groups"), { crumbs: [[t("Your work"), "/dashboard/projects"], [t("Groups")]] });
  const create = user.can_create_group && <Button kind="confirm" to="/groups/new">{t("New group")}</Button>;
  return (
    <>
      <PageHead title={t("Groups")}><Button to="/explore/groups">{t("Explore groups")}</Button>{create}</PageHead>
      <GroupList params={{ min_access_level: 10 }} empty={<Empty title={t("No group yet")} action={create}>{t("A group brings projects and people together.")}</Empty>} />
    </>
  );
}

/** The issues or the merge requests of everywhere, for me. */
function Mine({ kind, title, choices }: { kind: ItemKind; title: string; choices: [who: string, label: string][] }) {
  const user = useUser()!;
  usePage(title, { crumbs: [[t("Your work"), "/dashboard/projects"], [title]] });
  const [query, setQuery] = useQuery();
  const who = query.get("who") || choices[0][0];
  const state = query.get("state") || "opened";
  const list = usePaged<Item[]>(`/${kind}`, { scope: "all", with_labels_details: true, state, [who]: who === "author_id" || who === "assignee_id" || who === "reviewer_id" ? user.id : undefined, search: query.get("search") });
  return (
    <>
      <PageHead title={title} />
      <Tabs label={title} items={choices.map(([k, label]) => ({ label, active: who === k, onClick: () => setQuery({ who: k }) }))} />
      <div className="filters">
        <FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} />
        <Select aria-label={t("State")} value={state} onChange={(next) => setQuery({ state: next })} options={[["opened", t("Open")], ...(kind === "issues" ? [] : [["merged", t("Merged")] as const]), ["closed", t("Closed")], ["all", t("All")]]} />
      </div>
      <Loaded from={list} empty={<Empty title={t("Nothing here")} />}>{(items) => <ul className="rows">{items.map((x) => <ItemRow key={x.id} item={x} kind={kind} />)}</ul>}</Loaded>
      <Pager page={list.page} />
    </>
  );
}

export const MyIssues = () => <Mine kind="issues" title={t("Issues")} choices={[["assignee_id", t("Assigned to me")], ["author_id", t("Created by me")]]} />;
export const MyMergeRequests = () => <Mine kind="merge_requests" title={t("Merge requests")} choices={[["assignee_id", t("Assigned to me")], ["reviewer_id", t("Review requests")], ["author_id", t("Created by me")]]} />;

type TodoItem = With<Todo, { project?: Pick<Project, "id" | "name" | "name_with_namespace" | "path_with_namespace">; group?: Pick<Group, "name">; target: Pick<Item, "title"> | null }>;
const reasons = (): Record<string, string> => ({
  assigned: t("assigned you"), mentioned: t("mentioned you"), build_failed: t("the pipeline failed"), marked: t("you added a to-do"), approval_required: t("asked for your approval"),
  unmergeable: t("can't be merged"), directly_addressed: t("addressed you"), review_requested: t("asked for your review"), merge_train_removed: t("left the merge train"),
});

export function Todos() {
  usePage(t("To-Do List"), { crumbs: [[t("Your work"), "/dashboard/projects"], [t("To-Do List")]] });
  const [query, setQuery] = useQuery();
  const state = query.get("state") || "pending";
  const list = usePaged<TodoItem[]>("/todos", { state });
  const done = async (id?: number) => {
    await api.post(`/todos/${id ? `${id}/` : ""}mark_as_done`);
    list.reload();
  };
  return (
    <>
      <PageHead title={t("To-Do List")}>{state === "pending" && !!list.data?.length && <Action run={() => done()}>{t("Mark all as done")}</Action>}</PageHead>
      <Tabs label={t("To-Do List")} items={[["pending", t("To do")], ["done", t("Done")]].map(([k, label]) => ({ label, active: state === k, onClick: () => setQuery({ state: k }) }))} />
      <Loaded from={list} empty={<Empty title={t("Nothing to do")}>{t("The issues and the merge requests which need you come here.")}</Empty>}>
        {(todos) => (
          <ul className="rows">
            {todos.map((x) => (
              <li className="row" key={x.id}>
                <Avatar of={x.author} size={32} />
                <div className="grow">
                  <div className="row-title"><Link to={localPath(x.target_url)}>{x.target?.title || x.body}</Link></div>
                  <div className="row-sub muted"><span>{x.author?.name} {reasons()[x.action_name] || x.action_name}</span><span>{x.project?.name_with_namespace || x.group?.name}</span><Time at={x.created_at} /></div>
                </div>
                {state === "pending" && <Action small icon={FiCheck} run={() => done(x.id)} title={t("Mark as done")} aria-label={t("Mark as done")} />}
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function Activity() {
  usePage(t("Activity"), { crumbs: [[t("Your work"), "/dashboard/projects"], [t("Activity")]] });
  return <><PageHead title={t("Activity")} /><Events path="/events" params={{ scope: "all" }} /></>;
}

export function UserPage({ person }: { person: User }) {
  usePage([person.name, `@${person.username}`], { crumbs: [[person.name]], index: true });
  const me = useUser();
  const [query, setQuery] = useQuery();
  const tab = query.get("tab") || "projects";
  return (
    <>
      <div className="profile">
        <Avatar of={person} size={96} />
        <div>
          <h1>{person.name}</h1>
          <p className="muted">@{person.username}{person.job_title && ` · ${person.job_title}`}{person.location && ` · ${person.location}`}</p>
          {person.bio && <p>{person.bio}</p>}
          {/^https?:\/\//.test(person.website_url) && <p><a href={person.website_url} rel="noopener noreferrer nofollow" target="_blank">{person.website_url}</a></p>}
          {me?.id === person.id && <Button small to="/-/user_settings/profile">{t("Edit profile")}</Button>}
        </div>
      </div>
      <Tabs label={t("Profile")} items={[["projects", t("Personal projects")], ["activity", t("Activity")]].map(([k, label]) => ({ label, active: tab === k, onClick: () => setQuery({ tab: k }) }))} />
      {tab === "activity" ? <Card><Events path={`/users/${person.id}/events`} /></Card> : <ProjectList path={`/users/${person.id}/projects`} relative />}
    </>
  );
}
