import type { IconType } from "react-icons";
import { FiCheckSquare, FiGitMerge, FiGlobe, FiHelpCircle, FiInbox, FiMenu, FiMoon, FiPlus, FiSearch, FiSun } from "react-icons/fi";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { LANGUAGES, lang, t } from "../i18n";
import type { Lang } from "../i18n";
import { ownsProjects } from "../lib/access";
import { brandOf } from "../lib/instance";
import { setLang, setTheme, theme } from "../lib/preferences";
import { session, signOut } from "../lib/session";
import { enabled, opened } from "../lib/shortcuts";
import { useApi } from "../lib/useApi";
import type { Group, Project } from "../types";
import { Avatar } from "../ui/bits";
import { Button, Dropdown, MenuItem, MenuTitle } from "../ui/controls";
import { attempt } from "../ui/toast";

const Count = ({ to, icon: Icon, title, n = 0 }: { to: string; icon: IconType; title: string; n?: number }) => (
  <Link to={to} className="btn btn-ghost btn-icon counter" title={title} aria-label={n ? `${title} (${n})` : title}><Icon aria-hidden />{n > 0 && <span>{n > 99 ? "99+" : n}</span>}</Link>
);

export default function Topbar({ onMenu, project, group }: { onMenu: () => void; project?: Project; group?: Group }) {
  const { user, config } = session.use();
  const brand = brandOf(config);
  const mode = theme.use();
  const keys = enabled.use();
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const counts = useApi<Partial<Record<"assigned_issues" | "assigned_merge_requests" | "review_requested_merge_requests" | "todos", number>>>(user && "/user_counts", {}, { poll: 120000 }).data || {};
  const leave = () => attempt(signOut, "").then((r) => r && navigate("/users/sign_in"));
  const languages = (
    <>
      <MenuTitle icon={FiGlobe}>{t("Language")}</MenuTitle>
      {(Object.entries(LANGUAGES) as [Lang, string][]).map(([code, name]) => <MenuItem key={code} lang={code} active={lang === code} onClick={() => setLang(code)}>{name}</MenuItem>)}
    </>
  );
  return (
    <header className="topbar">
      <Button kind="ghost" icon={FiMenu} className="mobile-only" onClick={onMenu} aria-label={t("Menu")} />
      <Link to="/" className="brand" title={brand.name} aria-label={brand.name}><img src={brand.small} height="28" alt="" />{brand.text && <span>{brand.text}</span>}</Link>
      <button type="button" className="top-search" onClick={() => opened.set("")} aria-haspopup="dialog" aria-keyshortcuts={keys ? "/ s" : undefined}>
        <FiSearch aria-hidden /><span className="ellipsis">{project ? t("Search in {name}, or everywhere", { name: project.name }) : t("Search or go to…")}</span>{keys && <kbd aria-hidden>/</kbd>}
      </button>
      <div className="top-actions">
        <Button kind="ghost" icon={FiSearch} onClick={() => opened.set("")} className="mobile-only" aria-label={t("Search")} />
        {user && (
          <Dropdown kind="ghost" icon={FiPlus} caret={false} align="right" title={t("Create new…")}>
            {project && <MenuItem to={`/${project.path_with_namespace}/-/issues/new`}>{t("New issue")}</MenuItem>}
            {project && <MenuItem to={`/${project.path_with_namespace}/-/merge_requests/new`}>{t("New merge request")}</MenuItem>}
            {group && <MenuItem to={`/projects/new?namespace_id=${group.id}`}>{t("New project in this group")}</MenuItem>}
            {group && <MenuItem to={`/groups/new?parent_id=${group.id}`}>{t("New subgroup")}</MenuItem>}
            {(project || group) && <hr />}
            {ownsProjects(user) && <MenuItem to="/projects/new">{t("New project")}</MenuItem>}
            {user.can_create_group && <MenuItem to="/groups/new">{t("New group")}</MenuItem>}
          </Dropdown>
        )}
        {user && <Count to="/dashboard/issues" icon={FiCheckSquare} title={t("Assigned issues")} n={counts.assigned_issues} />}
        {user && <Count to="/dashboard/merge_requests" icon={FiGitMerge} title={t("Merge requests")} n={(counts.assigned_merge_requests || 0) + (counts.review_requested_merge_requests || 0)} />}
        {user && <Count to="/dashboard/todos" icon={FiInbox} title={t("To-Do List")} n={counts.todos} />}
        <Dropdown kind="ghost" icon={FiHelpCircle} caret={false} align="right" title={t("Help")} className="desktop-only">
          <MenuItem href="/api-docs">{t("REST API documentation")}</MenuItem>
          <MenuItem onClick={() => opened.set("keys")}>{t("Keyboard shortcuts")}</MenuItem>
          <MenuItem to="/explore">{t("Explore")}</MenuItem>
          {config.version && <p className="muted pad">gitness {config.version}</p>}
        </Dropdown>
        <Button kind="ghost" icon={mode === "dark" ? FiSun : FiMoon} onClick={() => setTheme(mode === "dark" ? "light" : "dark")} title={t("Light or dark mode")} aria-label={t("Light or dark mode")} />
        {user ? (
          <Dropdown kind="ghost" align="right" caret={false} title={t("My account")} label={<Avatar of={user} size={26} />}>
            <Link to={`/${user.username}`} className="who"><strong>{user.name}</strong><span className="muted">@{user.username}</span></Link>
            <hr />
            <MenuItem to="/-/user_settings/profile">{t("Edit profile")}</MenuItem>
            <MenuItem to="/-/profile/preferences">{t("Preferences")}</MenuItem>
            <MenuItem to="/explore">{t("Explore")}</MenuItem>
            {user.is_admin && <MenuItem to="/admin">{t("Admin area")}</MenuItem>}
            <hr />
            {languages}
            <hr />
            <MenuItem onClick={leave}>{t("Sign out")}</MenuItem>
          </Dropdown>
        ) : (
          <>
            <Dropdown kind="ghost" icon={FiGlobe} align="right" label={lang.toUpperCase()} title={t("Language")}>
              {languages}
            </Dropdown>
            <Button kind="confirm" small to="/users/sign_in" state={{ from: pathname }}>{t("Sign in")}</Button>
          </>
        )}
      </div>
    </header>
  );
}
