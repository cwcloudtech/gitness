import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import type { NavigateFunction } from "react-router-dom";
import { t } from "../i18n";
import { session } from "../lib/session";
import { act, enabled, keyName, opened, place } from "../lib/shortcuts";
import { DEVELOPER, projectLevel } from "../lib/access";
import type { Me } from "../lib/access";
import { ideUrl } from "../lib/format";
import type { Project } from "../types";
import { Modal } from "../ui/controls";
import Palette from "./Palette";
import { narrow } from "./Sidebar";
import type { Menu } from "./menus";

type Run = (() => unknown) | false | null | undefined;
type Shortcut = [keys: string[], label: string, run?: Run];
type ShortcutGroup = [title: string, list: Shortcut[]];

/** The branch and the file on screen, for the Web IDE. The names with a slash are only known for the default branch. */
const ideFile = (project: Project): [branch: string, path?: string] => {
  const main = project.default_branch || "main";
  const rest = decodeURIComponent(/\/-\/(?:blob|tree|blame|edit)\/(.+)$/.exec(window.location.pathname)?.[1] || "");
  if (!rest || rest === main) return [main];
  const file = /\/-\/tree\//.test(window.location.pathname) ? undefined : rest;
  if (rest.startsWith(`${main}/`)) return [main, file?.slice(main.length + 1)];
  const [first, ...path] = rest.split("/");
  return [first, file && path.join("/")];
};

/** The shortcuts, with the keys of GitLab: [title, [[keys, label, what to do]]]. Without the last one, the page handles it itself. */
const shortcuts = ({ navigate, menu, project, user }: { navigate: NavigateFunction; menu?: Menu; project?: Project; user: Me }): ShortcutGroup[] => {
  const at = project ? `/${project.path_with_namespace}` : "";
  const pages = new Set((project && menu ? menu.menus : []).filter((m) => !m.hidden).flatMap((m) => (m.items || []).filter((i) => !!i).map((i) => i[1])));
  const page = (keys: string[], label: string, to: string): Shortcut => [keys, label, () => navigate(to)];
  const branch = encodeURIComponent(project?.default_branch || "main").replaceAll("%2F", "/");
  // A page that the project doesn't have is in the list, and its keys do nothing.
  const inside = (keys: string[], label: string, path: string): Shortcut => [keys, label, pages.has(at + path) && (() => navigate(at + path))];
  const mine = (keys: string[], label: string, to: string): Shortcut => [keys, label, user && (() => navigate(to))];
  return [
    [t("Everywhere"), [
      [["?"], t("Keyboard shortcuts"), () => opened.set("keys")],
      [["s", "/"], t("Search or go to…"), () => opened.set("")],
      [["mod+k"], t("Pages and actions"), () => opened.set(">")],
      [["f"], t("Go to the filter of the list"), () => document.querySelector<HTMLInputElement>('.content input[type="search"]')?.focus()],
      [["mod+\\"], t("Collapse sidebar"), () => narrow.set((x) => !x)],
    ]],
    [t("Your work"), [
      page(["shift+h"], t("Home page"), "/"),
      mine(["shift+p"], t("Projects"), "/dashboard/projects"),
      mine(["shift+g"], t("Groups"), "/dashboard/groups"),
      mine(["shift+i"], t("Issues"), "/dashboard/issues"),
      mine(["shift+m"], t("Merge requests"), "/dashboard/merge_requests"),
      mine(["shift+r"], t("Review requests"), "/dashboard/merge_requests?who=reviewer_id"),
      mine(["shift+t"], t("To-Do List"), "/dashboard/todos"),
      mine(["shift+a"], t("Activity"), "/dashboard/activity"),
    ]],
    [t("Project"), [
      [["g o"], t("Overview"), project && (() => navigate(at))],
      inside(["g v"], t("Activity"), "/activity"),
      inside(["g f"], t("Repository"), `/-/tree/${branch}`),
      [["t"], t("Find a file"), project && (() => opened.set("~"))],
      [["."], t("Web IDE"), project && projectLevel(project, user) >= DEVELOPER && (() => navigate(ideUrl(project.path_with_namespace, ...ideFile(project))))],
      inside(["g c"], t("Commits"), `/-/commits/${branch}`),
      inside(["g n"], t("Repository graph"), "/-/network"),
      inside(["shift+c"], t("Compare revisions"), "/-/compare"),
      inside(["g i"], t("Issues"), "/-/issues"),
      [["i"], t("New issue"), user && pages.has(`${at}/-/issues`) && (() => navigate(`${at}/-/issues/new`))],
      inside(["g b"], t("Issue boards"), "/-/boards"),
      inside(["g m"], t("Merge requests"), "/-/merge_requests"),
      inside(["g p"], t("Pipelines"), "/-/pipelines"),
      inside(["g j"], t("Jobs"), "/-/jobs"),
      inside(["g r"], t("Releases"), "/-/releases"),
      inside(["g e"], t("Environments"), "/-/environments"),
      inside(["g w"], t("Wiki"), "/-/wikis"),
    ]],
    [t("Text editor"), [[["mod+enter"], t("Send the comment")]]],
  ];
};

const Keys = ({ keys }: { keys: string[] }) => keys.map((one, i) => (
  <span key={one}>
    {i > 0 && <small className="muted"> {t("or")} </small>}
    {one.split(" ").map((key, j) => <span key={j}>{j > 0 && <small className="muted"> {t("then")} </small>}{key.split("+").map((k) => <kbd key={k}>{keyName(k)}</kbd>)}</span>)}
  </span>
));

function Help({ groups }: { groups: ShortcutGroup[] }) {
  const [text, setText] = useState("");
  const on = enabled.use();
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current!.focus(), []); // the dialog gives the focus to its first button
  const wanted = text.trim().toLowerCase();
  const found = groups.map(([title, list]): ShortcutGroup => [title, title.toLowerCase().includes(wanted) ? list : list.filter(([keys, label]) => label.toLowerCase().includes(wanted) || keys.includes(wanted))]).filter(([, list]) => list.length);
  return (
    <Modal wide title={t("Keyboard shortcuts")} onClose={() => opened.set(null)}>
      <input ref={input} type="search" value={text} placeholder={t("Search a shortcut")} aria-label={t("Search a shortcut")} onChange={(e) => setText(e.target.value)} />
      <label className="check"><input type="checkbox" checked={on} onChange={(e) => enabled.set(e.target.checked)} /> <span>{t("Use the shortcuts of one key in this browser")}</span></label>
      {!found.length && <p className="muted" role="status">{t("Nothing found")}</p>}
      <div className="shortcuts">
        {found.map(([title, list]) => (
          <section key={title}>
            <h3>{title}</h3>
            <dl>{list.map(([keys, label]) => <div key={keys[0]}><dt><Keys keys={keys} /></dt><dd>{label}</dd></div>)}</dl>
          </section>
        ))}
      </div>
    </Modal>
  );
}

/** Outside of the layout: the search stays open, with its text, while the page behind it loads. */
export default function Shortcuts() {
  const here = place.use();
  const { menu, project, group } = here || {};
  const { user } = session.use();
  const navigate = useNavigate();
  const open = opened.use();
  const groups = shortcuts({ navigate, menu, project, user });
  const actions = useRef<Record<string, Run>>({});
  actions.current = here ? Object.fromEntries(groups.flatMap(([, list]) => list).filter((x) => x[2]).flatMap(([keys, , run]) => keys.map((k) => [k, run]))) : {};
  useEffect(() => {
    const press = (e: KeyboardEvent) => act(e, actions.current);
    document.addEventListener("keydown", press);
    return () => document.removeEventListener("keydown", press);
  }, []);
  if (open === null) return null;
  return open === "keys" ? <Help groups={groups} /> : <Palette key={open} first={open} menu={menu} project={project} group={group} />;
}
