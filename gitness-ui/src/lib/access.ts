import { t } from "../i18n";
import type { Project, User } from "../types";

/** Who looks at the page: null without an account. */
export type Me = User | null | undefined;

export const GUEST = 10;
export const PLANNER = 15;
export const REPORTER = 20;
export const DEVELOPER = 30;
export const MAINTAINER = 40;
export const OWNER = 50;

/** An external reporter only opens issues on the public projects: no project, no group and no fork of their own. */
export const ownsProjects = (user: Me) => !!user && (user.is_admin || user.instance_role !== "external_reporter");

/** Who only opens issues on a project: an external reporter who isn't a member of it. */
export const onlyIssues = (user: Me, level: number) => !ownsProjects(user) && !!user && level < GUEST;

/** My role in a project. */
export const projectLevel = (project: Pick<Project, "permissions"> | null | undefined, user: Me) => (user?.is_admin ? OWNER : Math.max(project?.permissions?.project_access?.access_level || 0, project?.permissions?.group_access?.access_level || 0));

/** My role in a group: the API doesn't tell it with the group, it's read from the members. */
export const groupLevel = (group: unknown, user: Me, member?: { access_level: number } | null) => (user?.is_admin ? OWNER : member?.access_level || 0);

export const roles = (): Record<number, string> => ({ 10: t("Guest"), 15: t("Planner"), 20: t("Reporter"), 30: t("Developer"), 40: t("Maintainer"), 50: t("Owner") });
export const roleName = (level: number) => roles()[level] || String(level);
export const roleOptions = (max = OWNER) => Object.entries(roles()).filter(([l]) => Number(l) <= max).map(([l, name]): [number, string] => [Number(l), name]);
