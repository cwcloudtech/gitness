import { lazy } from "react";
import type { ComponentType, LazyExoticComponent } from "react";
import { matchPath } from "react-router-dom";
import type { Loading } from "./lib/useApi";
import type { Group, Project, User } from "./types";

// Each area is a file of its own, loaded when it's first visited.
const from = <M extends object>(load: () => Promise<M>) => <K extends keyof M>(name: K) =>
  lazy(() => load().then((m) => ({ default: m[name] as M[K] & ComponentType<any> }))) as LazyExoticComponent<M[K] & ComponentType<any>>;

/** The variables of the addresses. A page only has those of its own ones: `rest` is what matched the *. */
export interface AddressParams {
  rest: string;
  id: string;
  iid: string;
  sha: string;
  tab: string;
  username: string;
}
/** What the pages of a project are given. */
export interface ProjectPage extends AddressParams {
  project: Project;
  /** Its route in the API, its address and its path. */
  scope: string;
  at: string;
  name: string;
  /** The role of who looks at it. */
  level: number;
  user: User | null;
  reloadProject: () => void;
  setProject: Loading<Project>["setData"];
}
/** What the pages of a group are given. */
export interface GroupPage extends AddressParams {
  group: Group;
  scope: string;
  at: string;
  name: string;
  level: number;
  user: User | null;
  reloadGroup: () => void;
}
/** What the other pages are given. Without `open`, there is an account. */
export interface OpenPage extends AddressParams {
  user: User | null;
}
export interface SignedPage extends AddressParams {
  user: User;
}
type MenuName = "work" | "explore" | "settings" | "admin";
export interface RouteOptions {
  menu?: MenuName;
  open?: boolean;
  bare?: boolean;
}
type Route<Props> = [path: string, page: ComponentType<Props>, options?: RouteOptions];
type RootRoute = [path: string, page: ComponentType<OpenPage>, options: RouteOptions & { open: true }] | [path: string, page: ComponentType<SignedPage>, options: RouteOptions & { open?: false }];

const auth = from(() => import("./pages/auth"));
const home = from(() => import("./pages/home"));
const create = from(() => import("./pages/create"));
const project = from(() => import("./pages/project"));
const files = from(() => import("./pages/files"));
const editor = from(() => import("./pages/editor"));
const ide = from(() => import("./pages/ide"));
const commits = from(() => import("./pages/commits"));
const graphs = from(() => import("./pages/graphs"));
const skills = from(() => import("./pages/skills"));
const refs = from(() => import("./pages/refs"));
const issues = from(() => import("./pages/issues"));
const board = from(() => import("./pages/board"));
const planning = from(() => import("./pages/planning"));
const epics = from(() => import("./pages/epics"));
const merges = from(() => import("./pages/merges"));
const scion = from(() => import("./pages/scion"));
const pipelines = from(() => import("./pages/pipelines"));
const job = from(() => import("./pages/job"));
const deploy = from(() => import("./pages/deploy"));
const artifacts = from(() => import("./pages/artifacts"));
const site = from(() => import("./pages/site"));
const members = from(() => import("./pages/members"));
const settings = from(() => import("./pages/settings"));
const runner = from(() => import("./pages/runner"));
const ci = from(() => import("./pages/ci-settings"));
const remotes = from(() => import("./pages/remotes"));
const integrations = from(() => import("./pages/integrations"));
const wiki = from(() => import("./pages/wiki"));
const group = from(() => import("./pages/group"));
const account = from(() => import("./pages/account"));
const mail = from(() => import("./pages/mail"));
const applications = from(() => import("./pages/applications"));
const authorize = from(() => import("./pages/authorize"));
const vault = from(() => import("./pages/vault"));
const infrastructure = from(() => import("./pages/infrastructure"));
const notifications = from(() => import("./pages/notifications"));
const admin = from(() => import("./pages/admin"));
const appearance = from(() => import("./pages/appearance"));
const audit = from(() => import("./pages/audit"));
const subscriptions = from(() => import("./pages/ai-subscriptions"));
const assistant = from(() => import("./pages/assistant"));
const search = from(() => import("./pages/search"));

// [path, page, options]. The first match wins. Options: menu (the sidebar), open (no account needed).
export const rootRoutes: RootRoute[] = [
  ["/", home("Home"), { open: true }],
  ["/users/sign_in", auth("SignIn"), { open: true, bare: true }],
  ["/login", auth("SignIn"), { open: true, bare: true }],
  ["/users/sign_up", auth("SignUp"), { open: true, bare: true }],
  ["/users/password/new", auth("ForgottenPassword"), { open: true, bare: true }],
  ["/users/password/edit", auth("NewPassword"), { open: true, bare: true }],
  ["/users/confirmation", auth("Confirmation"), { open: true, bare: true }],
  ["/users/confirmation/new", auth("NewConfirmation"), { open: true, bare: true }],
  ["/oauth/authorize", authorize("Authorize"), { open: true, bare: true }],
  ["/explore", home("ExploreProjects"), { open: true, menu: "explore" }],
  ["/explore/projects/*", home("ExploreProjects"), { open: true, menu: "explore" }],
  ["/explore/groups", home("ExploreGroups"), { open: true, menu: "explore" }],
  ["/dashboard", home("MyProjects"), { menu: "work" }],
  ["/dashboard/projects/*", home("MyProjects"), { menu: "work" }],
  ["/dashboard/groups", home("MyGroups"), { menu: "work" }],
  ["/dashboard/issues", home("MyIssues"), { menu: "work" }],
  ["/dashboard/merge_requests/*", home("MyMergeRequests"), { menu: "work" }],
  ["/dashboard/todos", home("Todos"), { menu: "work" }],
  ["/dashboard/activity", home("Activity"), { menu: "work" }],
  ["/search", search("Search"), { open: true, menu: "work" }],
  ["/projects/new", create("NewProject"), { menu: "work" }],
  ["/projects/:id", project("ById"), { open: true, menu: "work" }],
  ["/groups/new", create("NewGroup"), { menu: "work" }],
  ["/groups", home("ExploreGroups"), { open: true, menu: "explore" }],
  ["/-/assistant", assistant("Assistant"), { menu: "work" }],
  ["/-/ai_prompt", assistant("ExternalPrompt"), { menu: "work" }],
  ["/-/ide/project/*", ide("Ide"), { bare: true }],
  ["/-/scion/device", scion("Device"), { menu: "work" }],
  ["/-/profile", account("Profile"), { menu: "settings" }],
  ["/-/user_settings/profile", account("Profile"), { menu: "settings" }],
  ["/-/profile/account", account("Account"), { menu: "settings" }],
  ["/-/profile/two_factor_auth", account("Account"), { menu: "settings" }],
  ["/-/profile/preferences", account("Preferences"), { menu: "settings" }],
  ["/-/profile/notifications", notifications("Notifications"), { menu: "settings" }],
  ["/-/user_settings/password/edit", account("Password"), { menu: "settings" }],
  ["/-/profile/password/edit", account("Password"), { menu: "settings" }],
  ["/-/user_settings/personal_access_tokens", account("AccessTokens"), { menu: "settings" }],
  ["/-/profile/personal_access_tokens", account("AccessTokens"), { menu: "settings" }],
  ["/-/user_settings/applications", applications("Mine"), { menu: "settings" }],
  ["/-/profile/applications", applications("Mine"), { menu: "settings" }],
  ["/-/user_settings/ssh_keys/*", account("SshKeys"), { menu: "settings" }],
  ["/-/profile/keys/*", account("SshKeys"), { menu: "settings" }],
  ["/-/user_settings/active_sessions", account("Sessions"), { menu: "settings" }],
  ["/-/profile/active_sessions", account("Sessions"), { menu: "settings" }],
  ["/-/user_settings/ai_subscriptions", subscriptions("AiSubscriptions"), { menu: "settings" }],
  ["/admin", admin("Overview"), { menu: "admin" }],
  ["/admin/users", admin("Users"), { menu: "admin" }],
  ["/admin/users/:username", admin("UserPage"), { menu: "admin" }],
  ["/admin/projects", admin("Projects"), { menu: "admin" }],
  ["/admin/groups", admin("Groups"), { menu: "admin" }],
  ["/admin/runners", admin("Runners"), { menu: "admin" }],
  ["/admin/runners/new", admin("Runners"), { menu: "admin" }],
  ["/admin/runners/:id/*", runner("Runner"), { menu: "admin" }],
  ["/admin/ips", audit("Ips"), { menu: "admin" }],
  ["/admin/audit", audit("Audit"), { menu: "admin" }],
  ["/admin/synchronization", remotes("Remotes"), { menu: "admin" }],
  ["/admin/mail", mail("Mail"), { menu: "admin" }],
  ["/admin/applications/*", applications("OfInstance"), { menu: "admin" }],
  ["/admin/vault", vault("Vault"), { menu: "admin" }],
  ["/admin/infrastructure", infrastructure("Infrastructure"), { menu: "admin" }],
  ["/admin/application_settings/integrations/*", integrations("InstanceIntegrations"), { menu: "admin" }],
  ["/admin/application_settings/appearance", appearance("Appearance"), { menu: "admin" }],
  ["/admin/application_settings/general", admin("SignUps"), { menu: "admin" }],
  ["/admin/application_settings/*", admin("InstanceCi"), { menu: "admin" }],
];

// Below /group/project/-/
export const projectRoutes: Route<ProjectPage>[] = [
  ["/", project("Overview")],
  ["/activity", project("ProjectActivity")],
  ["/edit", settings("General")],
  ["/tree/*", files("Tree")],
  ["/blob/*", files("Blob")],
  ["/blame/*", files("Blame")],
  ["/edit/*", editor("EditFile")],
  ["/new/*", editor("NewFile")],
  ["/commits", commits("Commits")],
  ["/commits/*", commits("Commits")],
  ["/commit/:sha", commits("Commit")],
  ["/branches/new", refs("NewBranch")],
  ["/branches/*", refs("Branches")],
  ["/tags/new", refs("NewTag")],
  ["/tags", refs("Tags")],
  ["/tags/*", refs("Tag")],
  ["/network", graphs("Network")],
  ["/network/*", graphs("Network")],
  ["/graphs", graphs("Contributors")],
  ["/graphs/*", graphs("Contributors")],
  ["/skills/*", skills("ProjectSkills")],
  ["/compare", commits("Compare")],
  ["/compare/*", commits("Compare")],
  ["/issues", issues("Issues")],
  ["/issues/new", issues("NewIssue")],
  ["/issues/:iid/*", issues("Issue")],
  ["/work_items", issues("Issues")],
  ["/work_items/:iid", issues("Issue")],
  ["/boards", board("Board")],
  ["/boards/:id", board("Board")],
  ["/labels", planning("Labels")],
  ["/milestones", planning("Milestones")],
  ["/milestones/:iid", planning("Milestone")],
  ["/wikis/*", wiki("Wiki")],
  ["/changes", scion("Changes")],
  ["/merge_requests", merges("MergeRequests")],
  ["/merge_requests/new", merges("NewMergeRequest")],
  ["/merge_requests/creations/new", merges("NewMergeRequest")],
  ["/merge_requests/:iid", merges("MergeRequest")],
  ["/merge_requests/:iid/:tab", merges("MergeRequest")],
  ["/pipelines", pipelines("Pipelines")],
  ["/pipelines/new", pipelines("NewPipeline")],
  ["/pipelines/:id/*", pipelines("Pipeline")],
  ["/ci/editor", editor("CiEditor")],
  ["/jobs", pipelines("Jobs")],
  ["/jobs/:id", job("Job")],
  ["/runners", ci("ProjectRunners")],
  ["/runners/:id/*", runner("Runner")],
  ["/pipeline_schedules/*", pipelines("Schedules")],
  ["/artifacts", pipelines("Artifacts")],
  ["/environments", deploy("Environments")],
  ["/environments/:id", deploy("Environment")],
  ["/releases", deploy("Releases")],
  ["/releases/new", deploy("NewRelease")],
  ["/releases/*", deploy("Release")],
  ["/packages", artifacts("Packages")],
  ["/packages/:id", artifacts("Package")],
  ["/container_registry", artifacts("Images")],
  ["/container_registry/:id", artifacts("Image")],
  ["/pages", site("Site")],
  ["/project_members", members("ProjectMembers")],
  ["/forks/new", create("Fork")],
  ["/hooks/*", settings("Webhooks")],
  ["/settings/access_tokens", settings("AccessTokens")],
  ["/settings/integrations/*", integrations("Integrations")],
  ["/settings/repository", settings("Repository")],
  ["/settings/merge_requests", settings("MergeRequests")],
  ["/settings/packages_and_registries", artifacts("ArtifactSettings")],
  ["/settings/ci_cd", ci("ProjectCi")],
];

// Below /groups/group/-/
export const groupRoutes: Route<GroupPage>[] = [
  ["/", group("Overview")],
  ["/issues", group("Issues")],
  ["/epics", epics("Epics")],
  ["/epics/:iid", epics("Epic")],
  ["/roadmap", epics("Roadmap")],
  ["/merge_requests", group("MergeRequests")],
  ["/skills/*", skills("GroupSkills")],
  ["/labels", planning("Labels")],
  ["/milestones", planning("Milestones")],
  ["/milestones/:iid", planning("Milestone")],
  ["/group_members", members("GroupMembers")],
  ["/edit", settings("GroupGeneral")],
  ["/settings/access_tokens", settings("AccessTokens")],
  ["/settings/applications/*", applications("OfGroup")],
  ["/packages", artifacts("Packages")],
  ["/container_registries", artifacts("Images")],
  ["/settings/packages_and_registries", artifacts("ArtifactSettings")],
  ["/settings/ci_cd", ci("GroupCi")],
  ["/runners", ci("GroupRunners")],
  ["/runners/new", ci("GroupRunners")],
  ["/runners/:id/*", runner("Runner")],
];

export const UserPage = home("UserPage");

const decode = (text: string) => {
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
};

export interface Found {
  Page: ComponentType<any>;
  params: Partial<AddressParams>;
  options: RouteOptions;
}
/** Finds the page of a path: {Page, params, options}. params.rest is what matched the *. */
export const find = (routes: readonly (Route<any> | RootRoute)[], path: string): Found | null => {
  for (const [pattern, Page, options = {}] of routes) {
    const match = matchPath(pattern, path);
    if (!match) continue;
    const { "*": rest, ...params } = match.params as Record<string, string | undefined>;
    if (rest !== undefined) params.rest = rest;
    for (const k in params) params[k] = decode(params[k] || "");
    return { Page, params, options };
  }
  return null;
};

export interface Place {
  kind: "root" | "project" | "group" | "namespace";
  full: string;
  rest: string;
}
/**
 * What a path is about. The namespaces nest without a limit, so the project or the group is
 * everything before "/-/".
 */
export const parse = (pathname: string): Place => {
  const path = pathname.replace(/\/+$/, "") || "/";
  if (!path.startsWith("/-/")) {
    const cut = `${path}/`.indexOf("/-/");
    const full = cut < 0 ? path : path.slice(0, cut);
    const rest = cut < 0 ? "/" : path.slice(cut + 2) || "/";
    if (path.startsWith("/groups/") && path !== "/groups/new") return { kind: "group", full: decode(full.slice(8)), rest };
    if (cut > 0) return { kind: "project", full: decode(full.slice(1)), rest };
  }
  if (find(rootRoutes, path)) return { kind: "root", full: "", rest: path };
  const sub = /^\/(.+\/.+)\/(edit|activity)$/.exec(path);
  if (sub) return { kind: "project", full: decode(sub[1]), rest: `/${sub[2]}` };
  return { kind: "namespace", full: decode(path.slice(1)), rest: "/" };
};

/** The address to clone, opened in a browser: the page of the project, or of its wiki. */
export const cloned = (pathname: string) => {
  const m = /^(\/(?!-\/).+?)(\.wiki)?\.git\/?$/.exec(pathname);
  return m && !m[1].includes("/-/") ? m[1] + (m[2] ? "/-/wikis" : "") : null;
};

/** The old addresses of GitLab didn't have the /-/. */
export const legacy = (pathname: string) => {
  const m = /^(\/.+?\/.+?)\/((?:tree|blob|blame|commits?|branches|tags|compare|issues|merge_requests|pipelines|jobs|milestones|labels|environments|settings|boards|wikis)(?:\/.*)?)$/.exec(pathname);
  return m && `${m[1]}/-/${m[2]}`;
};
