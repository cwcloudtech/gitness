import { t } from "../i18n";

export const GUEST = 10;
export const REPORTER = 20;
export const DEVELOPER = 30;
export const MAINTAINER = 40;
export const OWNER = 50;

/** An external reporter only opens issues on the public projects: no project, no group and no fork of their own. */
export const ownsProjects = (user) => !!user && (user.is_admin || user.instance_role !== "external_reporter");

/** Who only opens issues on a project: an external reporter who isn't a member of it. */
export const onlyIssues = (user, level) => !ownsProjects(user) && !!user && level < GUEST;

/** My role in a project. */
export const projectLevel = (project, user) => (user?.is_admin ? OWNER : Math.max(project?.permissions?.project_access?.access_level || 0, project?.permissions?.group_access?.access_level || 0));

/** My role in a group: the API doesn't tell it with the group, it's read from the members. */
export const groupLevel = (group, user, member) => (user?.is_admin ? OWNER : member?.access_level || 0);

export const roles = () => ({ 10: t("Guest"), 15: t("Planner"), 20: t("Reporter"), 30: t("Developer"), 40: t("Maintainer"), 50: t("Owner") });
export const roleName = (level) => roles()[level] || String(level);
export const roleOptions = (max = OWNER) => Object.entries(roles()).filter(([l]) => l <= max).map(([l, name]) => [Number(l), name]);
