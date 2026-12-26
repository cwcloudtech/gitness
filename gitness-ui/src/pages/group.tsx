import { t } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { usePage } from "../lib/page";
import { useUser } from "../lib/session";
import { useQuery } from "../lib/useApi";
import type { GroupPage } from "../routes";
import { Avatar, Empty, PageHead, Visibility } from "../ui/bits";
import { Button, Tabs } from "../ui/controls";
import { ItemList } from "../ui/items";
import { Markdown } from "../ui/Markdown";
import { NotificationPicker } from "../ui/notifications";
import { GroupList, ProjectList } from "./home";

export function Overview({ group, scope, name, level }: GroupPage) {
  usePage(group.full_name || name, { index: group.visibility === "public", description: group.description || t("The projects of the group {name}.", { name: group.full_name }) });
  const user = useUser();
  const [query, setQuery] = useQuery();
  const tab = query.get("tab") || "projects";
  const newProject = level >= DEVELOPER && <Button kind="confirm" to={`/projects/new?namespace_id=${group.id}`}>{t("New project")}</Button>;
  const newGroup = level >= MAINTAINER && <Button to={`/groups/new?parent_id=${group.id}`}>{t("New subgroup")}</Button>;
  return (
    <>
      <div className="project-head"><Avatar of={group} square size={48} /><h1>{group.name} <Visibility level={group.visibility} /></h1><div className="actions">{user && <NotificationPicker path={`/groups/${group.id}`} />}{newGroup}{newProject}</div></div>
      {group.description && <Markdown text={group.description} />}
      <Tabs label={group.name} items={[["projects", t("Projects")], ["subgroups", t("Subgroups")], ["all", t("All projects")]].map(([k, label]) => ({ label, active: tab === k, onClick: () => setQuery({ tab: k, name: "" }) }))} />
      {tab === "subgroups" ? <GroupList path={`${scope}/subgroups`} empty={<Empty title={t("No subgroup yet")} action={newGroup} />} />
        : <ProjectList key={tab} path={`${scope}/projects`} params={{ include_subgroups: tab === "all" }} relative={tab === "projects"} empty={<Empty title={t("No project in this group")} action={newProject} />} />}
    </>
  );
}

export function Issues({ scope, name }: GroupPage) {
  usePage([t("Issues"), name], { crumbs: [[t("Issues")]] });
  return <><PageHead title={t("Issues")} /><ItemList scope={scope} kind="issues" empty={<Empty title={t("No open issue")} />} /></>;
}

export function MergeRequests({ scope, name }: GroupPage) {
  usePage([t("Merge requests"), name], { crumbs: [[t("Merge requests")]] });
  return <><PageHead title={t("Merge requests")} /><ItemList scope={scope} kind="merge_requests" empty={<Empty title={t("No open merge request")} />} /></>;
}
