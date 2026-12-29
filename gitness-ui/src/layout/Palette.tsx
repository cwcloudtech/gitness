import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import type { IconType } from "react-icons";
import { FiBook, FiCheckSquare, FiCommand, FiCompass, FiMoon, FiPlus, FiSearch, FiSettings, FiSliders, FiTerminal, FiUser } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { ownsProjects } from "../lib/access";
import type { Me } from "../lib/access";
import { encPath } from "../lib/format";
import { setTheme, theme } from "../lib/preferences";
import { session } from "../lib/session";
import { opened, webCli } from "../lib/shortcuts";
import { useApi } from "../lib/useApi";
import type { Loading } from "../lib/useApi";
import type { Group, Issue, Project, Someone, TreeEntry, User } from "../types";
import { Avatar } from "../ui/bits";
import { Modal } from "../ui/controls";
import { FileIcon } from "../ui/FileIcon";
import { useDebounced } from "../ui/pickers";
import { admin, explore, userSettings, yourWork } from "./menus";
import type { Menu } from "./menus";

/** A line of the list: it goes to a page, or runs something. */
interface Entry {
  key?: string;
  label: string;
  hint?: string;
  to?: string;
  href?: string;
  run?: () => void;
  icon?: IconType;
  avatar?: Someone;
  square?: boolean;
  file?: string;
  words?: string;
}
type Section = [title: string, entries: Entry[]];
interface Here {
  menu?: Menu;
  project?: Project;
  group?: Group;
}

const plain = (text: string) => text.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

/** The pages of a menu: [{label, hint, to, icon, words}]. words: what is searched with the label, instead of the hint and the address, which have the name of the project. */
const pagesOf = ({ title, context, menus }: Menu): Entry[] =>
  menus.filter((m) => !m.hidden).flatMap((m): Entry[] => {
    const hint = context?.name || title;
    if (!m.items) return [{ label: m.label, hint, to: m.to, icon: m.icon }];
    return m.items.filter((x) => !!x).map(([label, to]) => ({ label: `${m.label} › ${label}`, hint, to, icon: m.icon, words: to.replace(context?.to || "", "") }));
  });

const actionsOf = ({ user, project, group }: Omit<Here, "menu"> & { user: Me }) => {
  const at = project ? `/${project.path_with_namespace}/-` : "";
  const all: (Entry | false | null | undefined)[] = [
    user && project?.issues_enabled && { label: t("New issue"), hint: project.name, icon: FiPlus, to: `${at}/issues/new`, words: "" },
    user && project?.merge_requests_enabled && { label: t("New merge request"), hint: project.name, icon: FiPlus, to: `${at}/merge_requests/new`, words: "" },
    user && group && { label: t("New project in this group"), icon: FiPlus, to: `/projects/new?namespace_id=${group.id}` },
    ownsProjects(user) && { label: t("New project"), icon: FiPlus, to: "/projects/new" },
    user?.can_create_group && { label: t("New group"), icon: FiPlus, to: "/groups/new" },
    user && { label: t("Web cli"), icon: FiTerminal, run: () => webCli.set(true), words: "terminal" },
    { label: t("Light or dark mode"), icon: FiMoon, run: () => setTheme(theme.get() === "dark" ? "light" : "dark") },
    { label: t("Keyboard shortcuts"), icon: FiCommand, run: () => opened.set("keys") },
    { label: t("REST API documentation"), icon: FiBook, href: "/api-docs" },
  ];
  return all.filter((x) => !!x);
};

const placesOf = (user: Me): Entry[] => [
  user && { label: t("Your work"), icon: FiCheckSquare, to: "/dashboard/projects" },
  { label: t("Explore"), icon: FiCompass, to: "/explore" },
  user && { label: t("Profile"), icon: FiUser, to: "/-/user_settings/profile" },
  user && { label: t("Preferences"), icon: FiSliders, to: "/-/profile/preferences" },
  user?.is_admin && { label: t("Admin area"), icon: FiSettings, to: "/admin" },
].filter((x) => !!x);

const projectEntry = (x: Project): Entry => ({ key: `p${x.id}`, label: x.name_with_namespace, avatar: x, square: true, to: `/${x.path_with_namespace}` });
const groupEntry = (x: Group): Entry => ({ key: `g${x.id}`, label: x.full_name, avatar: x, square: true, to: `/groups/${x.full_path}` });
const userEntry = (x: User): Entry => ({ key: `u${x.id}`, label: x.name, hint: `@${x.username}`, avatar: x, to: `/${x.username}` });

/** Search or go to…, as in GitLab: the pages, the actions, and what the instance has. The first character may choose what is searched. */
export default function Palette({ first, menu, project, group }: Here & { first: string }) {
  const { user } = session.use();
  const navigate = useNavigate();
  const id = useId();
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const [text, setText] = useState(first);
  const [at, setAt] = useState(0);
  const kinds = [[">", t("Pages and actions")], [":", t("Projects")], ...(user ? [["@", t("Users")]] : []), ...(project ? [["~", t("Files")]] : [])];
  const kind = kinds.find(([k]) => text.startsWith(k))?.[0] || "";
  const wanted = text.slice(kind.length).trim();
  const slow = useDebounced(wanted, 200);
  const asked = slow === wanted && slow;

  const pages = useMemo(() => {
    const all = [menu, user && yourWork(), explore(), user && userSettings(), user?.is_admin && admin()].filter((x) => !!x).flatMap(pagesOf);
    return [...new Map(all.map((x) => [x.to, x])).values()];
  }, [menu, user]);

  const has = (k: string) => !kind || kind === k;
  const mine = useApi<Project[]>(!wanted && has(":") && "/projects", { per_page: kind ? 20 : 5, simple: true, order_by: "last_activity_at", ...(user && { membership: true }) });
  const projects = useApi<Project[]>(asked && has(":") && "/projects", { search: slow, search_namespaces: true, per_page: kind ? 20 : 5, simple: true });
  const groups = useApi<Group[]>(asked && !kind && "/groups", { search: slow, per_page: 5 });
  const users = useApi<User[]>(asked && user && has("@") && "/users", { search: slow, per_page: kind ? 20 : 5 });
  const issues = useApi<Issue[]>(asked && user && !kind && "/issues", { search: slow, scope: "all", per_page: 5 });
  const files = useApi<TreeEntry[]>(asked && project && has("~") && `/projects/${project.id}/repository/tree`, { search: slow, per_page: kind ? 20 : 5 });
  const loading = wanted !== slow || [mine, projects, groups, users, issues, files].some((x) => x.loading);

  const words = plain(wanted).split(/\s+/).filter(Boolean);
  const matching = (entries: Entry[]) => entries.filter((x) => words.every((w) => plain(`${x.label} ${x.words ?? `${x.hint || ""} ${x.to || ""}`}`).includes(w)));
  const search = (scope?: { project_id: number }) => `/search?${new URLSearchParams({ search: wanted, ...(scope && { project_id: String(scope.project_id) }) })}`;
  const found = matching(pages);
  const doing = matching(actionsOf({ user, project, group }));
  const from = <T,>(result: Loading<T[]>, entry: (x: T) => Entry) => (!wanted || asked ? result.data || [] : []).map(entry);
  const branch = encPath(project?.default_branch || "main");

  const everywhere: Section | false = !!wanted && !kind && [t("Search"), [
    project && { key: "here", label: t("Search “{text}” in {name}", { text: wanted, name: project.name }), icon: FiSearch, to: search({ project_id: project.id }) },
    { key: "all", label: t("Search “{text}” everywhere", { text: wanted }), icon: FiSearch, to: search() },
  ].filter((x) => !!x)];
  const known: Section | false = (!!wanted || kind === ">") && has(">") && [t("Pages"), kind ? found : found.slice(0, 6)];
  // "admin" goes to the admin area, and any other text is searched.
  const named = found.some((x) => plain(`${x.label.split(" › ").pop()}`).startsWith(plain(wanted)) || (x.words === undefined && plain(x.hint || "").startsWith(plain(wanted))));
  const all: (Section | false | "" | null | undefined)[] = [
    !wanted && !kind && [t("Places"), placesOf(user)],
    ...(named ? [known, everywhere] : [everywhere, known]),
    (wanted || kind === ">") && has(">") && [t("Actions"), kind ? doing : doing.slice(0, 4)],
    has(":") && [t("Projects"), from(wanted ? projects : mine, projectEntry)],
    wanted && !kind && [t("Groups"), from(groups, groupEntry)],
    wanted && has("@") && [t("Users"), from(users, userEntry)],
    wanted && !kind && [t("Issues"), from(issues, (x) => ({ key: `i${x.id}`, label: x.title, hint: x.references?.full, icon: FiCheckSquare, to: `/${x.references?.full.split("#")[0]}/-/issues/${x.iid}` }))],
    wanted && has("~") && project && [t("Files"), from(files, (x) => ({ key: `f${x.path}`, label: x.path, file: x.path, to: `/${project.path_with_namespace}/-/blob/${branch}/${encPath(x.path)}` }))],
  ];
  const sections = all.filter((x): x is Section => !!x && x[1].length > 0);
  const entries = sections.flatMap(([, x]) => x);
  const now = Math.min(at, entries.length - 1);

  useEffect(() => {
    list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [now]);

  const close = () => opened.set(null);
  const go = (entry: Entry) => {
    close();
    if (entry.run) entry.run();
    else if (entry.href) window.location.assign(entry.href);
    else if (entry.to) navigate(entry.to);
  };
  const type = (value: string) => {
    setText(value);
    setAt(0);
  };
  const keys = (e: KeyboardEvent) => {
    if (e.nativeEvent.isComposing) return;
    const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
    if (step && entries.length) {
      e.preventDefault();
      setAt((now + step + entries.length) % entries.length);
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (entries[now] && !(loading && kind)) go(entries[now]);
    } else if (e.key.toLowerCase() === "k" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      close();
    }
  };
  let n = -1;
  return (
    <Modal plain title={t("Search or go to…")} onClose={close}>
      <div className="search palette-search">
        <FiSearch aria-hidden />
        <input ref={input} type="search" autoFocus autoComplete="off" spellCheck={false} value={text} placeholder={t("Search or go to…")} aria-label={t("Search or go to…")}
          role="combobox" aria-expanded aria-controls={id} aria-autocomplete="list" aria-activedescendant={entries.length ? `${id}-${now}` : undefined} onChange={(e) => type(e.target.value)} onKeyDown={keys} />
      </div>
      <div className="palette-kinds" role="group" aria-label={t("What to search")}>
        {kinds.map(([k, label]) => (
          <button key={k} type="button" aria-pressed={kind === k} onClick={() => { type((kind === k ? "" : k) + wanted); input.current!.focus(); }}><kbd>{k}</kbd> {label}</button>
        ))}
      </div>
      <div className="palette-list" role="listbox" id={id} aria-label={t("Results")} aria-busy={loading} ref={list}>
        {sections.map(([title, items]) => (
          <div key={title} role="group" aria-label={title}>
            <p className="menu-title" aria-hidden>{title}</p>
            {items.map((x) => {
              n++;
              const i = n;
              const inside = <>{x.avatar ? <Avatar of={x.avatar} square={x.square} size={20} /> : x.file ? <FileIcon path={x.file} /> : x.icon && <x.icon aria-hidden />}<span className="ellipsis">{x.label}</span>{x.hint && <span className="muted push">{x.hint}</span>}</>;
              const shared = { key: x.key || x.to || x.label, id: `${id}-${i}`, role: "option", tabIndex: -1, "aria-selected": i === now, className: "palette-item", onMouseMove: () => i !== now && setAt(i) };
              const { key, ...rest } = shared;
              return x.to
                ? <Link key={key} {...rest} to={x.to} onClick={(e) => !(e.metaKey || e.ctrlKey || e.shiftKey) && close()}>{inside}</Link>
                : <button key={key} type="button" {...rest} onClick={() => go(x)}>{inside}</button>;
            })}
          </div>
        ))}
        {!entries.length && <p className="muted pad" role="status">{loading ? t("Loading…") : wanted ? t("Nothing found") : t("What are you looking for?")}</p>}
      </div>
    </Modal>
  );
}
