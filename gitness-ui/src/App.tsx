import { Component, Suspense, useEffect, useMemo } from "react";
import type { ReactNode } from "react";
import { Navigate, useLocation, useNavigationType } from "react-router-dom";
import { t } from "./i18n";
import Layout from "./layout/Layout";
import { admin, explore, groupMenu, projectMenu, userSettings, yourWork } from "./layout/menus";
import Shortcuts from "./layout/Shortcuts";
import { groupLevel, projectLevel } from "./lib/access";
import { enc, whenSignedOut } from "./lib/api";
import type { Problem } from "./lib/api";
import { project as onScreen, usePage } from "./lib/page";
import type { Crumb } from "./lib/page";
import { language } from "./lib/preferences";
import { session, setUser, useUser } from "./lib/session";
import { useApi } from "./lib/useApi";
import { UserPage, cloned, find, groupRoutes, legacy, parse, projectRoutes, rootRoutes } from "./routes";
import type { Found } from "./routes";
import type { Menu } from "./layout/menus";
import type { Group, Member, Project, User } from "./types";
import { Empty, Failure, Skeleton } from "./ui/bits";
import { Button } from "./ui/controls";
import { ChatButton } from "./ui/ChatButton";
import { CookieBanner } from "./ui/cookies";
import { Toasts, toast } from "./ui/toast";

whenSignedOut(() => setUser(null));

const outdated = (error: Error) => /dynamically imported module|importing a module/i.test(error.message);

/** A page which breaks doesn't take the others down. A missing file means that a new version is out. */
class Boundary extends Component<{ at: string; children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {};
  static getDerivedStateFromError = (error: Error) => ({ error });
  componentDidCatch(error: Error) {
    if (!outdated(error)) toast.error(error);
  }
  componentDidUpdate(old: { at: string }) {
    if (this.state.error && old.at !== this.props.at) this.setState({ error: undefined });
  }
  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    return (
      <div className="empty" role="alert">
        <h2>{outdated(error) ? t("A new version is available") : t("This page has a problem")}</h2>
        <Button kind="confirm" onClick={() => window.location.reload()}>{t("Reload the page")}</Button>
      </div>
    );
  }
}

const SignInFirst = () => {
  const { pathname, search, hash } = useLocation();
  return <Navigate to="/users/sign_in" replace state={{ from: pathname + search + hash }} />;
};

function Missing({ error }: { error?: Problem }) {
  usePage(t("Page not found"));
  return <Failure error={error || { status: 404 }} />;
}

/** What doesn't exist may only be hidden: signing in may show it. */
const Unknown = ({ error, menu }: { error?: Problem; menu?: Menu }) => {
  const user = useUser();
  if (!user && (!error || error.status === 404 || error.status === 401)) return <SignInFirst />;
  return <Layout menu={menu || yourWork()}><Missing error={error} /></Layout>;
};

// The routes check that each page takes what it is given: ProjectPage, GroupPage, SignedPage or OpenPage.
const Show = ({ found, ...props }: { found: Found | null; [prop: string]: unknown }) => {
  const { pathname } = useLocation();
  if (!found) return <Missing />;
  return (
    <Boundary at={pathname}>
      <Suspense fallback={<Skeleton />}><found.Page {...found.params} {...found.options} {...props} /></Suspense>
    </Boundary>
  );
};

const trail = (path: string, last?: string) => {
  const parts = path.split("/");
  return parts.map((name, i): Crumb => [i === parts.length - 1 && last ? last : name, `/groups/${parts.slice(0, i + 1).join("/")}`]);
};

const Loading = () => <Layout menu={yourWork()}><Skeleton /></Layout>;

interface Area {
  full: string;
  rest: string;
}

function ProjectArea({ full, rest, fallback }: Area & { fallback?: ReactNode }) {
  const user = useUser();
  const { pathname, search, hash } = useLocation();
  const { data: project, error, reload, setData } = useApi<Project>(`/projects/${enc(full)}`, { license: true });
  const shown = project?.path_with_namespace || "";
  useEffect(() => {
    onScreen.set(shown);
    return () => onScreen.set("");
  }, [shown]);
  if (error) {
    if (error.status === 404 && fallback) return fallback;
    return <Unknown error={error} />;
  }
  if (!project) return <Loading />;
  if (project.path_with_namespace !== full) {
    // Renamed, or not written with the same case.
    return <Navigate replace to={pathname.replace(encodeURI(full), project.path_with_namespace) + search + hash} />;
  }
  const at = `/${full}/-`;
  return (
    <Layout menu={projectMenu(project, user)} project={project} base={[...(project.namespace.kind === "user" ? ([[project.namespace.name, `/${project.namespace.full_path}`]] as Crumb[]) : trail(project.namespace.full_path, project.namespace.name)), [project.name, `/${full}`]]}>
      <Show found={find(projectRoutes, rest)} project={project} scope={`/projects/${project.id}`} at={at} name={full} level={projectLevel(project, user)} user={user} reloadProject={reload} setProject={setData} />
    </Layout>
  );
}

function GroupArea({ full, rest }: Area) {
  const user = useUser();
  const { data: group, error, reload } = useApi<Group>(`/groups/${enc(full)}`, { with_projects: false });
  const mine = useApi<Member[]>(group && user && !user.is_admin && `/groups/${group.id}/members/all`, { query: user?.username });
  // The space of a person isn't a group: its page is /name.
  const person = useApi<User[]>(error?.status === 404 && !full.includes("/") ? "/users" : null, { username: full });
  if (person.data?.[0]) return <Navigate replace to={`/${person.data[0].username}`} />;
  if (error) return person.loading ? <Loading /> : <Unknown error={error} />;
  if (!group) return <Loading />;
  const member = mine.data?.find((m) => m.id === user?.id);
  return (
    <Layout menu={groupMenu(group, user, member)} group={group} base={trail(full, group.name)}>
      <Show found={find(groupRoutes, rest)} group={group} scope={`/groups/${group.id}`} at={`/groups/${full}/-`} name={full} level={groupLevel(group, user, member)} user={user} reloadGroup={reload} />
    </Layout>
  );
}

/** /name: a user or a group. /a/b: a project or a group. */
function NamespaceArea({ full }: { full: string }) {
  const single = !full.includes("/");
  const { pathname, search, hash } = useLocation();
  const users = useApi<User[]>(single ? "/users" : null, { username: full });
  if (single) {
    if (!users.data && !users.error) return <Loading />;
    return users.data?.[0] ? <Layout menu={yourWork()}><Show found={{ Page: UserPage, params: {}, options: {} }} person={users.data[0]} /></Layout> : <GroupArea full={full} rest="/" />;
  }
  const old = legacy(pathname);
  return <ProjectArea full={full} rest="/" fallback={old ? <Navigate replace to={old + search + hash} /> : <GroupArea full={full} rest="/" />} />;
}

const menus = { work: yourWork, explore, settings: userSettings, admin };

function Root({ rest }: { rest: string }) {
  const user = useUser();
  const found = find(rootRoutes, rest)!; // parse found it already
  const { open, menu, bare } = found.options;
  if (!user && !open) return <SignInFirst />;
  if (menu === "admin" && !user?.is_admin) return <Unknown error={{ status: 403 }} />;
  if (bare) return <Show found={found} />;
  const items = user || menu !== "work" ? menus[menu || "work"]() : explore();
  return <Layout menu={items}><Show found={found} user={user} /></Layout>;
}

export default function App() {
  const { pathname, search, hash } = useLocation();
  const type = useNavigationType();
  const lang = language.use();
  const { kind, full, rest } = useMemo(() => parse(pathname), [pathname]);
  useEffect(() => {
    if (type !== "POP") window.scrollTo(0, 0);
  }, [pathname, type]);
  if (session.use().banned) return <Empty title={t("Access denied")}>{t("Your IP address is banned from this instance. If it's a mistake, tell its administrator.")}</Empty>;
  const page = cloned(pathname);
  if (page) return <Navigate replace to={page + search + hash} />;
  return (
    <>
      <div key={lang}>
        {kind === "root" && <Root rest={rest} />}
        {kind === "project" && <ProjectArea key={full} full={full} rest={rest} />}
        {kind === "group" && <GroupArea key={full} full={full} rest={rest} />}
        {kind === "namespace" && <NamespaceArea key={full} full={full} />}
      </div>
      <Shortcuts />
      <ChatButton />
      <CookieBanner />
      <Toasts />
    </>
  );
}
