import { Fragment, useState } from "react";
import type { IconType } from "react-icons";
import { FiBox, FiFolder, FiRefreshCw, FiServer, FiUsers, FiX } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { locale, t, tn } from "../i18n";
import { DEVELOPER, roleName, roleOptions } from "../lib/access";
import { api } from "../lib/api";
import type { Params } from "../lib/api";
import { bytes, day } from "../lib/format";
import { usePage } from "../lib/page";
import { loadSession, session, useUser } from "../lib/session";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { SignedPage } from "../routes";
import type { ApplicationSettings, Group, Membership, Metric, MetricLabel, Project, User, With } from "../types";
import { Alert, Avatar, Badge, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, Modal, Select, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import type { FormField } from "../ui/form";
import { FilterBox, Picker } from "../ui/pickers";
import { Runners as RunnerList } from "../ui/runners";
import { attempt, toast } from "../ui/toast";
import { Variables } from "../ui/variables";
import { UserIps } from "./audit";
import { GroupList, ProjectList } from "./home";

const useTitle = (title: string) => usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });

const useCount = (path: string, params?: Params) => useApi(path, { per_page: 1, ...params }).page?.total;

const amount = (name: string, n?: number | null) => (n == null ? "—" : /_bytes(_total)?$/.test(name) ? bytes(n) : /_seconds(_total)?$/.test(name) && n < 1e6 ? `${n.toLocaleString(locale, { maximumSignificantDigits: 4 })} s` : n.toLocaleString(locale, { maximumFractionDigits: 3 }));

/** The metrics which Prometheus reads, with a filter by label. */
function Metrics() {
  const [query, setQuery] = useQuery();
  const labels = query.getAll("labels");
  const search = query.get("search") || "";
  const list = usePaged<Metric[]>("/v1/admin/metrics", { search, labels });
  const toggle = (label: string) => setQuery({ labels: labels.includes(label) ? labels.filter((x) => x !== label) : [...labels, label] });
  return (
    <Card title={t("Prometheus metrics")} sub={t("Those of the server which answers, since it started.")} count={list.page?.total} flush actions={<Button small icon={FiRefreshCw} onClick={list.reload}>{t("Refresh")}</Button>}>
      <div className="filters pad">
        <FilterBox value={search} onChange={(text) => setQuery({ search: text })} placeholder={t("Name or description")} />
        <Picker<MetricLabel> align="right" path="/v1/admin/metrics/labels" label={t("Labels")} many keyOf={(x) => `${x.name}=${x.value}`} value={labels} render={(x) => <><span className="mono pre">{x.name}={x.value}</span> <span className="count">{x.series}</span></>} onPick={(x) => toggle(`${x.name}=${x.value}`)} />
      </div>
      {labels.length > 0 && <div className="badges picked-filters pad">
        {labels.map((x) => <Badge kind="info" key={x}>{x} <button type="button" className="icon-btn" onClick={() => toggle(x)} aria-label={t("Remove {name}", { name: x })}><FiX /></button></Badge>)}
        <Button small kind="ghost" onClick={() => setQuery({ labels: [] })}>{t("Clear")}</Button>
      </div>}
      <Loaded from={list} empty={<Empty title={t("Nothing found")} />}>
        {(rows) => (
          <div className="table-scroll"><table className="table">
            <thead><tr><th>{t("Metric")}</th><th>{t("Labels")}</th><th>{t("Type")}</th><th>{t("Value")}</th></tr></thead>
            <tbody>
              {rows.map((m) => (
                <tr key={m.name + JSON.stringify(m.labels)}>
                  <td className="metric-name"><span className="mono">{m.name.split("_").map((x, i) => <Fragment key={i}>{i > 0 && <>_<wbr /></>}{x}</Fragment>)}</span><small>{m.help}</small></td>
                  <td><div className="badges">{Object.entries(m.labels).map(([k, v]) => <Badge kind={labels.includes(`${k}=${v}`) ? "info" : "neutral"} key={k}><button type="button" className="icon-btn" aria-pressed={labels.includes(`${k}=${v}`)} title={t("Filter by this label")} onClick={() => toggle(`${k}=${v}`)}>{k}={String(v)}</button></Badge>)}</div></td>
                  <td className="muted">{m.type}</td>
                  <td className="nowrap">{m.count == null ? amount(m.name, m.value) : <>{tn(m.count, "{n} measure", "{n} measures")}{m.count > 0 && <small className="muted"> · {t("average {value}", { value: amount(m.name, m.sum! / m.count) })}</small>}</>}</td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </Loaded>
      <Pager page={list.page} />
    </Card>
  );
}

export function Overview() {
  useTitle(t("Overview"));
  const { config } = session.use();
  const tiles: [string, IconType, string, number | null | undefined][] = [
    [t("Projects"), FiBox, "/admin/projects", useCount("/projects")],
    [t("Users"), FiUsers, "/admin/users", useCount("/users")],
    [t("Groups"), FiFolder, "/admin/groups", useCount("/groups", { all_available: true })],
    [t("Runners"), FiServer, "/admin/runners", useCount("/runners/all")],
  ];
  return (
    <>
      <PageHead title={t("Admin area")} sub={config.version && `gitness ${config.version}`} />
      <div className="tiles">{tiles.map(([label, Icon, to, n]) => <Link key={to} to={to} className="tile"><Icon aria-hidden /><span>{label}</span><strong>{n?.toLocaleString(locale) ?? "—"}</strong></Link>)}</div>
      <Metrics />
    </>
  );
}

/** An account, for an administrator: GitLab has more states than the two of the API of gitness. */
type Account = With<User, { state: string }>;

const stateBadge = (u: Account) => (u.state === "active" ? null : <Badge kind="danger">{({ blocked: t("Blocked"), banned: t("Banned"), deactivated: t("Deactivated"), ldap_blocked: t("Blocked"), blocked_pending_approval: t("Pending approval") } as Record<string, string>)[u.state] || u.state}</Badge>);

type Role = "external_reporter" | "external" | "regular" | "admin";
const accountRoles = (): [Role, string, string][] => [
  ["external_reporter", t("External reporter"), t("Only opens issues and comments on them, on the public projects. No project, fork or group of its own.")],
  ["external", t("External"), t("Only sees the public projects and the ones it's a member of.")],
  ["regular", t("Regular"), t("Creates projects and groups, and sees the internal projects.")],
  ["admin", t("Administrator"), t("Can do everything, everywhere.")],
];
const accountRole = (u: Account): Role => (u.is_admin ? "admin" : u.instance_role === "external_reporter" ? "external_reporter" : u.external ? "external" : "regular");
interface UserForm {
  name: string;
  username: string;
  email: string;
  role: Role;
  can_create_group: boolean;
  password?: string;
  reset_password?: boolean;
}
const withRole = ({ role, can_create_group, ...form }: UserForm) => ({ ...form, admin: role === "admin", external: role === "external", instance_role: role === "external_reporter" ? role : "default", ...(role !== "external_reporter" && { can_create_group }) });

const fields = (user: Account | null, invite?: boolean) => (form: UserForm): (FormField<UserForm> | false)[] => [
  { name: "name", label: t("Name"), required: true, autoFocus: true },
  { name: "username", label: t("Username"), required: true, autoCapitalize: "none" },
  { name: "email", label: t("Email"), type: "email", required: true },
  invite !== undefined && { name: "reset_password", label: t("Send a link to choose the password"), type: "checkbox" },
  !invite && { name: "password", label: t("Password"), type: "password", required: !user, minLength: 8, autoComplete: "new-password", hint: user && t("Leave blank to keep it.") },
  { name: "role", label: t("Role in the instance"), type: "radio", options: accountRoles(), onChange: (role, set) => form.role === "external_reporter" && set("can_create_group", true) },
  form.role !== "external_reporter" && { name: "can_create_group", label: t("Can create top level group"), type: "checkbox" },
];

export function Users() {
  useTitle(t("Users"));
  const [query, setQuery] = useQuery();
  const filter = query.get("filter") || "";
  const list = usePaged<Account[]>("/users", { search: query.get("search"), ...(filter && { [filter]: true }) });
  const [creating, setCreating] = useState(false);
  const { mail_enabled: mail } = session.use().config;
  return (
    <>
      <PageHead title={t("Users")}><Button kind="confirm" onClick={() => setCreating(true)}>{t("New user")}</Button></PageHead>
      <Tabs label={t("Users")} items={[["", t("All")], ["active", t("Active")], ["admins", t("Administrators")], ["external", t("External")], ["blocked", t("Blocked")]].map(([k, label]) => ({ label, active: filter === k, count: filter === k ? list.page?.total : undefined, onClick: () => setQuery({ filter: k }) }))} />
      <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Name, username or email")} /></div>
      <Loaded from={list} empty={<Empty title={t("No user matches")} />}>
        {(rows) => (
          <ul className="rows">
            {rows.map((u) => (
              <li className="row" key={u.id}>
                <Avatar of={u} size={32} />
                <div className="grow"><div className="row-title"><Link to={`/admin/users/${u.username}`}>{u.name}</Link>{u.is_admin && <Badge kind="info">{t("Admin")}</Badge>}{u.two_factor_enabled && <Badge kind="success">2FA</Badge>}{u.external && <Badge>{u.instance_role === "external_reporter" ? t("External reporter") : t("External")}</Badge>}{u.bot && <Badge>{t("Bot")}</Badge>}{stateBadge(u)}</div><div className="row-sub muted"><span>@{u.username}</span><span>{u.email}</span></div></div>
                <span className="muted desktop-only">{u.last_activity_on ? `${t("last activity")} ${day(u.last_activity_on)}` : t("Never signed in")}</span>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {creating && <Modal title={t("New user")} onClose={() => setCreating(false)}><Form<UserForm> submit={t("Create user")} values={{ role: "regular", can_create_group: true, reset_password: !!mail }} fields={(form) => fields(null, mail ? form.reset_password : undefined)(form)} onCancel={() => setCreating(false)} onSubmit={async (form) => { await api.post("/users", { ...withRole(form), skip_confirmation: true }); setCreating(false); list.reload(); }} /></Modal>}
    </>
  );
}

type Source = "Project" | "Namespace";
type Place = Pick<Project, "id"> & Partial<Pick<Project, "path_with_namespace"> & Pick<Group, "full_path">>;

/** The roles of a user in the groups and the projects: from here, anyone becomes a developer somewhere. */
function Memberships({ user }: { user: Account }) {
  const list = useApi<Membership[]>(`/users/${user.id}/memberships`);
  const [adding, setAdding] = useState<Source | "">("");
  const [where, setWhere] = useState<Place>();
  const scope = (kind: string, id: number) => `/${kind === "Project" ? "projects" : "groups"}/${id}/members`;
  const open = (kind: Source) => { setWhere(undefined); setAdding(kind); };
  const add = async ({ access_level, expires_at }: { access_level: number; expires_at?: string }) => {
    if (!where) throw new Error(adding === "Project" ? t("Pick a project.") : t("Pick a group."));
    await api.post(scope(adding, where.id), { user_id: String(user.id), access_level: Number(access_level), expires_at });
    setAdding("");
    list.reload();
  };
  const change = (m: Membership, access_level: number) => attempt(async () => { await api.put(`${scope(m.source_type, m.source_id)}/${user.id}`, { access_level: Number(access_level), expires_at: m.expires_at }); list.reload(); }, t("Changes successfully saved"));
  return (
    <Card title={t("Roles in the groups and the projects")} sub={t("There, this role wins over the one in the instance.")} count={list.data?.length} flush actions={<><Button small onClick={() => open("Namespace")}>{t("Add to a group")}</Button><Button small onClick={() => open("Project")}>{t("Add to a project")}</Button></>}>
      <Loaded from={list} empty={<Empty title={t("Member of nothing yet")} />}>
        {(rows) => (
          <div className="table-scroll"><table className="table">
            <thead><tr><th>{t("Name")}</th><th>{t("Type")}</th><th>{t("Role")}</th><th>{t("Expiration")}</th><th /></tr></thead>
            <tbody>
              {rows.map((m) => (
                <tr key={m.source_type + m.source_id}>
                  <td><Link to={m.source_type === "Project" ? `/${m.source_full_path}` : `/groups/${m.source_full_path}`}>{m.source_full_path}</Link></td>
                  <td className="muted">{m.source_type === "Project" ? t("Project") : t("Group")}</td>
                  <td><Select aria-label={t("Role of {name}", { name: m.source_full_path })} value={m.access_level} onChange={(role) => change(m, role)} options={roleOptions().some(([l]) => l === m.access_level) ? roleOptions() : [[m.access_level, roleName(m.access_level)], ...roleOptions()]} /></td>
                  <td>{m.expires_at ? day(m.expires_at) : "—"}</td>
                  <td className="nowrap"><Action small confirm={t("{name} loses the access given here.", { name: user.name })} done={t("Member successfully removed")} run={async () => { await api.del(`${scope(m.source_type, m.source_id)}/${user.id}`); list.reload(); }}>{t("Remove")}</Action></td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </Loaded>
      {adding && (
        <Modal title={adding === "Project" ? t("Add to a project") : t("Add to a group")} onClose={() => setAdding("")}>
          <Form submit={t("Add")} onSubmit={add} onCancel={() => setAdding("")} values={{ access_level: DEVELOPER }}
            fields={[{ name: "access_level", label: t("Role"), type: "select", options: roleOptions() }, { name: "expires_at", label: t("Access expiration date (optional)"), type: "date" }]}>
            <div className="field">
              <span className="legend">{adding === "Project" ? t("Project") : t("Group")}</span>
              {adding === "Project"
                ? <Picker<Project> label={where?.path_with_namespace || t("Select a project")} path="/projects" params={{ simple: true }} render={(p) => p.path_with_namespace} onPick={setWhere} value={[where?.id]} />
                : <Picker<Group> label={where?.full_path || t("Select a group")} path="/groups" params={{ all_available: true }} render={(g) => g.full_path} onPick={setWhere} value={[where?.id]} />}
            </div>
          </Form>
        </Modal>
      )}
    </Card>
  );
}

export function UserPage({ username }: SignedPage) {
  useTitle(username);
  const me = useUser()!;
  const navigate = useNavigate();
  const found = useApi<Account[]>("/users", { username });
  const id = found.data?.[0]?.id;
  const user = useApi<Account>(id && `/users/${id}`);
  const keys = useApi<unknown[]>(id && `/users/${id}/keys`).data || [];
  if (found.data && !id) return <Empty title={t("No user matches")} />;
  if (found.error) return <Loaded from={found} />;
  const act = (action: string) => async () => {
    await api.post(`/users/${id}/${action}`);
    user.reload();
  };
  return (
    <Loaded from={user}>
      {(u) => (
        <>
          <PageHead title={u.name} sub={<>@{u.username} · {u.email} {u.is_admin && <Badge kind="info">{t("Admin")}</Badge>} {stateBadge(u)}</>}>
            <Button to={`/${u.username}`}>{t("Profile")}</Button>
            {u.id !== me.id && (u.state === "active" ? <Action confirm={t("{name} is signed out and can't sign in anymore.", { name: u.name })} run={act("block")}>{t("Block")}</Action> : <Action run={act("unblock")}>{u.state === "blocked_pending_approval" ? t("Approve") : t("Unblock")}</Action>)}
            {u.two_factor_enabled && <Action confirm={t("The password of {name} is enough to sign in again.", { name: u.name })} run={async () => { await api.del(`/v1/admin/users/${id}/mfa`); user.reload(); }}>{t("Turn off two-factor authentication")}</Action>}
            {u.id !== me.id && <Action kind="danger" confirm={t("The account of {name} is deleted. What it wrote is kept, under the name of a ghost user.", { name: u.name })} run={async () => { await api.del(`/users/${id}`); navigate("/admin/users"); }}>{t("Delete user")}</Action>}
          </PageHead>
          <Card title={t("Account")}><dl className="facts"><dt>ID</dt><dd>{u.id}</dd><dt>{t("Created")}</dt><dd><Time at={u.created_at} /></dd><dt>{t("Last sign-in")}</dt><dd>{u.current_sign_in_at ? <Time at={u.current_sign_in_at} /> : t("Never")}</dd><dt>{t("Two-factor authentication")}</dt><dd>{u.two_factor_enabled ? t("On") : t("Off")}</dd><dt>{t("SSH keys")}</dt><dd>{keys.length}</dd></dl></Card>
          <Card title={t("Edit")}><Form<UserForm> key={u.id} values={{ name: u.name, username: u.username, email: u.email, role: accountRole(u), can_create_group: u.can_create_group }} fields={fields(u)} onSubmit={async ({ password, ...form }) => { const next = await api.put<Account>(`/users/${id}`, { ...withRole(form), ...(password && { password }) }); if (next.username !== username) navigate(`/admin/users/${next.username}`, { replace: true }); else user.reload(); }} /></Card>
          <Memberships user={u} />
          <UserIps user={u} />
          <Card title={t("Projects")}><ProjectList path={`/users/${id}/projects`} /></Card>
        </>
      )}
    </Loaded>
  );
}

const signUpModes = {
  closed: { signup_enabled: false, signup_role: "default" },
  issues: { signup_enabled: true, signup_role: "external_reporter" },
  external: { signup_enabled: true, signup_role: "default", user_default_external: true },
  open: { signup_enabled: true, signup_role: "default", user_default_external: false },
};

interface SignUpForm {
  mode: keyof typeof signUpModes;
  approval: boolean;
  internal: string;
}

/** Who may create an account: the settings of GitLab and the one of gitness, seen as one choice. */
export function SignUps() {
  useTitle(t("Sign-up"));
  const settings = useApi<ApplicationSettings>("/application/settings");
  const { mail_enabled: mail } = session.use().config;
  const save = async ({ mode, approval, internal }: SignUpForm) => {
    const limited = mode === "issues" || mode === "external";
    settings.setData(await api.put<ApplicationSettings>("/application/settings", { ...signUpModes[mode], require_admin_approval_after_user_signup: approval, ...(limited && { user_default_internal_regex: internal }) }));
    toast.ok(t("Changes successfully saved"));
    loadSession();
  };
  const modeOf = (x: ApplicationSettings) => (!x.signup_enabled ? "closed" : x.signup_role === "external_reporter" ? "issues" : x.user_default_external ? "external" : "open");
  return (
    <>
      <PageHead title={t("Sign-up")} sub={t("Who can create an account on this instance.")} />
      <Loaded from={settings}>
        {(x) => (
          <Card>
            {x.signup_set_by_environment && <Alert kind="warning">{t("GITNESS_SIGNUP_ENABLED is set on the server: it opens or closes the sign-up, whatever is chosen here.")}</Alert>}
            {!x.password_authentication_enabled_for_web && <Alert kind="warning">{t("The sign-in with a password is turned off: nobody can register.")}</Alert>}
            <Form quiet onSubmit={save} values={{ mode: modeOf(x), approval: x.require_admin_approval_after_user_signup, internal: x.user_default_internal_regex }}
              fields={(form) => [
                { name: "mode", type: "radio", label: t("Who can register"), options: [
                  ["closed", t("Nobody"), t("An administrator creates the accounts.")],
                  ["issues", t("Everyone, as an external reporter"), accountRoles()[0][2]],
                  ["external", t("Everyone, as an external user"), accountRoles()[1][2]],
                  ["open", t("Everyone, as a regular user"), accountRoles()[2][2]],
                ] },
                (form.mode === "issues" || form.mode === "external") && { name: "internal", label: t("Addresses of the regular users"), placeholder: "@example\\.com$", autoCapitalize: "none", hint: t("A regular expression, for the addresses of your organization. Leave blank for none.") },
                form.mode === "issues" && { name: "confirm", render: () => mail
                  ? <Alert>{t("Each address is confirmed by e-mail before the first sign-in, but for the accounts added by an administrator.")}</Alert>
                  : <Alert kind="warning">{t("Each address is confirmed by e-mail: nobody can register until an e-mail provider is set.")} <Link to="/admin/mail">{t("E-mails")}</Link></Alert> },
                form.mode !== "closed" && { name: "approval", label: t("An administrator approves each new account"), type: "checkbox", hint: t("It waits in the list of the users until then.") },
              ]} />
            <p className="muted">{t("The accounts created by a sign-in provider get the same role. You can change the role of each user later, on their page.")}</p>
          </Card>
        )}
      </Loaded>
    </>
  );
}

export function Projects() {
  useTitle(t("Projects"));
  return <><PageHead title={t("Projects")}><Button kind="confirm" to="/projects/new">{t("New project")}</Button></PageHead><ProjectList /></>;
}

export function Groups() {
  useTitle(t("Groups"));
  return <><PageHead title={t("Groups")}><Button kind="confirm" to="/groups/new">{t("New group")}</Button></PageHead><GroupList params={{ all_available: true }} /></>;
}

export function Runners() {
  useTitle(t("Runners"));
  return <><PageHead title={t("Runners")} /><RunnerList admin to="/admin/runners" path="/runners/all" owner={{ runner_type: "instance_type" }} /></>;
}

export function InstanceCi() {
  useTitle(t("CI/CD variables"));
  return <><PageHead title={t("Instance CI/CD variables")} /><Alert>{t("Every job of every project gets these variables: a protected one only goes to the protected branches.")}</Alert><Variables path="/admin/ci/variables" /></>;
}
