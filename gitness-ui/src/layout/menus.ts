import { FiActivity, FiBell, FiBox, FiCheckSquare, FiClock, FiCloud, FiCode, FiCpu, FiDownloadCloud, FiFolder, FiGitMerge, FiGrid, FiKey, FiLock, FiLogIn, FiMail, FiMapPin, FiMessageSquare, FiMonitor, FiPlay, FiServer, FiSettings, FiShield, FiSliders, FiTag, FiUser, FiUserPlus, FiUsers, FiZap } from "react-icons/fi";
import { LuBot, LuPalette } from "react-icons/lu";
import { t } from "../i18n";
import type { IconType } from "react-icons";
import type { Group, Project } from "../types";
import type { Me } from "../lib/access";
import { DEVELOPER, MAINTAINER, OWNER, groupLevel, projectLevel } from "../lib/access";

/** `also` is a regexp of the other addresses for which the entry is the current one. */
export type SubItem = [label: string, to: string, also?: string];
export interface MenuEntry {
  label: string;
  icon: IconType;
  to?: string;
  items?: (SubItem | false | null | undefined)[];
  hidden?: boolean;
}
export interface Menu {
  title: string;
  /** The project or the group it's about. */
  context?: (Project | Group) & { to: string };
  menus: MenuEntry[];
}

export const yourWork = (): Menu => ({
  title: t("Your work"),
  menus: [
    { label: t("Projects"), icon: FiBox, to: "/dashboard/projects" },
    { label: t("Groups"), icon: FiUsers, to: "/dashboard/groups" },
    { label: t("Issues"), icon: FiCheckSquare, to: "/dashboard/issues" },
    { label: t("Merge requests"), icon: FiGitMerge, to: "/dashboard/merge_requests" },
    { label: t("To-Do List"), icon: FiClock, to: "/dashboard/todos" },
    { label: t("Activity"), icon: FiActivity, to: "/dashboard/activity" },
    { label: t("AI assistant"), icon: LuBot, to: "/-/assistant" },
  ],
});

export const explore = (): Menu => ({
  title: t("Explore"),
  menus: [
    { label: t("Projects"), icon: FiBox, to: "/explore/projects" },
    { label: t("Groups"), icon: FiUsers, to: "/explore/groups" },
  ],
});

export const userSettings = (): Menu => ({
  title: t("User settings"),
  menus: [
    { label: t("Profile"), icon: FiUser, to: "/-/user_settings/profile" },
    { label: t("Account and two-factor authentication"), icon: FiShield, to: "/-/profile/account" },
    { label: t("Notifications"), icon: FiBell, to: "/-/profile/notifications" },
    { label: t("Password"), icon: FiLock, to: "/-/user_settings/password/edit" },
    { label: t("Access tokens"), icon: FiKey, to: "/-/user_settings/personal_access_tokens" },
    { label: t("Applications"), icon: FiLogIn, to: "/-/user_settings/applications" },
    { label: t("SSH keys"), icon: FiKey, to: "/-/user_settings/ssh_keys" },
    { label: t("Active sessions"), icon: FiMonitor, to: "/-/user_settings/active_sessions" },
    { label: t("Preferences"), icon: FiSliders, to: "/-/profile/preferences" },
    { label: t("AI subscriptions"), icon: FiZap, to: "/-/user_settings/ai_subscriptions" },
  ],
});

export const admin = (): Menu => ({
  title: t("Admin area"),
  menus: [
    { label: t("Overview"), icon: FiGrid, to: "/admin" },
    { label: t("Projects"), icon: FiBox, to: "/admin/projects" },
    { label: t("Users"), icon: FiUsers, to: "/admin/users" },
    { label: t("Sign-up"), icon: FiUserPlus, to: "/admin/application_settings/general" },
    { label: t("Groups"), icon: FiFolder, to: "/admin/groups" },
    { label: t("Runners"), icon: FiServer, to: "/admin/runners" },
    { label: t("Synchronization"), icon: FiDownloadCloud, to: "/admin/synchronization" },
    { label: t("E-mails"), icon: FiMail, to: "/admin/mail" },
    { label: t("Integrations"), icon: FiMessageSquare, to: "/admin/application_settings/integrations" },
    { label: t("Appearance"), icon: LuPalette, to: "/admin/application_settings/appearance" },
    { label: t("CI/CD variables"), icon: FiCpu, to: "/admin/application_settings/ci_cd" },
    { label: t("Applications"), icon: FiLogIn, to: "/admin/applications" },
    { label: "Vault", icon: FiLock, to: "/admin/vault" },
    { label: t("Infrastructure"), icon: FiCloud, to: "/admin/infrastructure" },
    { label: t("IP addresses"), icon: FiMapPin, to: "/admin/ips" },
    { label: t("Audit trail"), icon: FiActivity, to: "/admin/audit" },
  ],
});

export const projectMenu = (project: Project, user: Me): Menu => {
  const at = `/${project.path_with_namespace}`;
  const level = projectLevel(project, user);
  const hasWiki = project.wiki_access_level !== "disabled";
  const ref = encodeURIComponent(project.default_branch || "main").replaceAll("%2F", "/");
  return {
    title: t("Project"),
    context: { ...project, to: at },
    menus: [
      { label: t("Manage"), icon: FiUsers, items: [[t("Activity"), `${at}/activity`], user && [t("Members"), `${at}/-/project_members`], [t("Labels"), `${at}/-/labels`]] },
      {
        label: t("Plan"), icon: FiCheckSquare, hidden: !project.issues_enabled && !hasWiki,
        items: [...(project.issues_enabled ? ([[t("Issues"), `${at}/-/issues`, "work_items"], [t("Issue boards"), `${at}/-/boards`], [t("Milestones"), `${at}/-/milestones`]] as SubItem[]) : []), hasWiki && [t("Wiki"), `${at}/-/wikis`]],
      },
      {
        label: t("Code"), icon: FiCode,
        items: [
          project.merge_requests_enabled && [t("Merge requests"), `${at}/-/merge_requests`],
          [t("Repository"), `${at}/-/tree/${ref}`, "tree|blob|blame|edit|new"],
          [t("Branches"), `${at}/-/branches`],
          [t("Commits"), `${at}/-/commits/${ref}`, "commits?"],
          [t("Tags"), `${at}/-/tags`],
          [t("AI skills"), `${at}/-/skills`],
          [t("Repository graph"), `${at}/-/network`],
          [t("Contributor analytics"), `${at}/-/graphs/${ref}`, "graphs"],
          [t("Compare revisions"), `${at}/-/compare`],
        ],
      },
      {
        label: t("Build"), icon: FiPlay, hidden: !project.jobs_enabled,
        items: [[t("Pipelines"), `${at}/-/pipelines`], [t("Jobs"), `${at}/-/jobs`], level >= DEVELOPER && [t("Pipeline editor"), `${at}/-/ci/editor`], [t("Pipeline schedules"), `${at}/-/pipeline_schedules`], [t("Artifacts"), `${at}/-/artifacts`]],
      },
      { label: t("Deploy"), icon: FiTag, items: [[t("Releases"), `${at}/-/releases`], project.packages_enabled && [t("Package registry"), `${at}/-/packages`], project.container_registry_enabled && [t("Container registry"), `${at}/-/container_registry`], ["Pages", `${at}/-/pages`]] },
      { label: t("Operate"), icon: FiCloud, items: [[t("Environments"), `${at}/-/environments`]] },
      {
        label: t("Settings"), icon: FiSettings, hidden: level < MAINTAINER,
        items: [
          [t("General"), `${at}/edit`],
          [t("Access tokens"), `${at}/-/settings/access_tokens`],
          [t("Integrations"), `${at}/-/settings/integrations`],
          [t("Webhooks"), `${at}/-/hooks`],
          [t("Repository"), `${at}/-/settings/repository`],
          [t("Merge requests"), `${at}/-/settings/merge_requests`],
          [t("CI/CD"), `${at}/-/settings/ci_cd`],
          project.packages_enabled && [t("Packages and registries"), `${at}/-/settings/packages_and_registries`],
        ],
      },
    ],
  };
};

export const groupMenu = (group: Group, user: Me, level?: { access_level: number } | null): Menu => {
  const at = `/groups/${group.full_path}`;
  return {
    title: t("Group"),
    context: { ...group, to: at },
    menus: [
      { label: t("Manage"), icon: FiUsers, items: [user && [t("Members"), `${at}/-/group_members`], [t("Labels"), `${at}/-/labels`]] },
      { label: t("Plan"), icon: FiCheckSquare, items: [[t("Issues"), `${at}/-/issues`], [t("Epics"), `${at}/-/epics`], [t("Roadmap"), `${at}/-/roadmap`], [t("Milestones"), `${at}/-/milestones`]] },
      { label: t("Code"), icon: FiCode, items: [[t("Merge requests"), `${at}/-/merge_requests`], [t("AI skills"), `${at}/-/skills`]] },
      { label: t("Deploy"), icon: FiTag, hidden: !group.packages_enabled, items: [[t("Package registry"), `${at}/-/packages`], [t("Container registry"), `${at}/-/container_registries`]] },
      {
        label: t("Settings"), icon: FiSettings, hidden: groupLevel(group, user, level) < MAINTAINER,
        items: [[t("General"), `${at}/-/edit`], [t("Access tokens"), `${at}/-/settings/access_tokens`], groupLevel(group, user, level) >= OWNER && [t("Applications"), `${at}/-/settings/applications`], [t("CI/CD"), `${at}/-/settings/ci_cd`], [t("Runners"), `${at}/-/runners`], group.packages_enabled && [t("Packages and registries"), `${at}/-/settings/packages_and_registries`]],
      },
    ],
  };
};
