import { Fragment, useState } from "react";
import { FiBox, FiFolder, FiRefreshCw, FiServer, FiUsers, FiX } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { locale, t, tn } from "../i18n";
import { api } from "../lib/api";
import { bytes, day } from "../lib/format";
import { usePage } from "../lib/page";
import { session, useUser } from "../lib/session";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import { Alert, Avatar, Badge, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, Modal, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import { FilterBox, Picker } from "../ui/pickers";
import { Runners as RunnerList } from "../ui/runners";
import { Variables } from "../ui/variables";
import { UserIps } from "./audit";
import { GroupList, ProjectList } from "./home";

const useTitle = (title) => usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });

const useCount = (path, params) => useApi(path, { per_page: 1, ...params }).page?.total;

const amount = (name, n) => (n == null ? "—" : /_bytes(_total)?$/.test(name) ? bytes(n) : /_seconds(_total)?$/.test(name) && n < 1e6 ? `${n.toLocaleString(locale, { maximumSignificantDigits: 4 })} s` : n.toLocaleString(locale, { maximumFractionDigits: 3 }));

/** The metrics which Prometheus reads, with a filter by label. */
function Metrics() {
  const [query, setQuery] = useQuery();
  const labels = query.getAll("labels");
  const search = query.get("search") || "";
  const list = usePaged("/v1/admin/metrics", { search, labels });
  const toggle = (label) => setQuery({ labels: labels.includes(label) ? labels.filter((x) => x !== label) : [...labels, label] });
  return (
    <Card title={t("Prometheus metrics")} sub={t("Those of the server which answers, since it started.")} count={list.page?.total} flush actions={<Button small icon={FiRefreshCw} onClick={list.reload}>{t("Refresh")}</Button>}>
      <div className="filters pad">
        <FilterBox value={search} onChange={(text) => setQuery({ search: text })} placeholder={t("Name or description")} />
        <Picker align="right" path="/v1/admin/metrics/labels" label={t("Labels")} many keyOf={(x) => `${x.name}=${x.value}`} value={labels} render={(x) => <><span className="mono pre">{x.name}={x.value}</span> <span className="count">{x.series}</span></>} onPick={(x) => toggle(`${x.name}=${x.value}`)} />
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
                  <td><div className="badges">{Object.entries(m.labels).map(([k, v]) => <Badge kind={labels.includes(`${k}=${v}`) ? "info" : "neutral"} key={k}><button type="button" className="icon-btn" aria-pressed={labels.includes(`${k}=${v}`)} title={t("Filter by this label")} onClick={() => toggle(`${k}=${v}`)}>{k}={v}</button></Badge>)}</div></td>
                  <td className="muted">{m.type}</td>
                  <td className="nowrap">{m.count == null ? amount(m.name, m.value) : <>{tn(m.count, "{n} measure", "{n} measures")}{m.count > 0 && <small className="muted"> · {t("average {value}", { value: amount(m.name, m.sum / m.count) })}</small>}</>}</td>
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
  const tiles = [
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

const stateBadge = (u) => (u.state === "active" ? null : <Badge kind="danger">{{ blocked: t("Blocked"), banned: t("Banned"), deactivated: t("Deactivated"), ldap_blocked: t("Blocked"), blocked_pending_approval: t("Pending approval") }[u.state] || u.state}</Badge>);

const fields = (user, invite) => [
  { name: "name", label: t("Name"), required: true, autoFocus: true },
  { name: "username", label: t("Username"), required: true, autoCapitalize: "none" },
  { name: "email", label: t("Email"), type: "email", required: true },
  invite !== undefined && { name: "reset_password", label: t("Send a link to choose the password"), type: "checkbox" },
  !invite && { name: "password", label: t("Password"), type: "password", required: !user, minLength: 8, autoComplete: "new-password", hint: user && t("Leave blank to keep it.") },
  { name: "admin", label: t("Administrator"), type: "checkbox", hint: t("Can do everything, everywhere.") },
  { name: "external", label: t("External"), type: "checkbox", hint: t("Only sees the projects it's a member of.") },
  { name: "can_create_group", label: t("Can create top level group"), type: "checkbox" },
];

export function Users() {
  useTitle(t("Users"));
  const [query, setQuery] = useQuery();
  const filter = query.get("filter") || "";
  const list = usePaged("/users", { search: query.get("search"), ...(filter && { [filter]: true }) });
  const [creating, setCreating] = useState(false);
  const { mail_enabled: mail } = session.use().config;
  return (
    <>
      <PageHead title={t("Users")}><Button kind="confirm" onClick={() => setCreating(true)}>{t("New user")}</Button></PageHead>
      <Tabs label={t("Users")} items={[["", t("All")], ["active", t("Active")], ["admins", t("Administrators")], ["blocked", t("Blocked")]].map(([k, label]) => ({ label, active: filter === k, count: filter === k ? list.page?.total : undefined, onClick: () => setQuery({ filter: k }) }))} />
      <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Name, username or email")} /></div>
      <Loaded from={list} empty={<Empty title={t("No user matches")} />}>
        {(rows) => (
          <ul className="rows">
            {rows.map((u) => (
              <li className="row" key={u.id}>
                <Avatar of={u} size={32} />
                <div className="grow"><div className="row-title"><Link to={`/admin/users/${u.username}`}>{u.name}</Link>{u.is_admin && <Badge kind="info">{t("Admin")}</Badge>}{u.two_factor_enabled && <Badge kind="success">2FA</Badge>}{u.external && <Badge>{t("External")}</Badge>}{u.bot && <Badge>{t("Bot")}</Badge>}{stateBadge(u)}</div><div className="row-sub muted"><span>@{u.username}</span><span>{u.email}</span></div></div>
                <span className="muted desktop-only">{u.last_activity_on ? `${t("last activity")} ${day(u.last_activity_on)}` : t("Never signed in")}</span>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {creating && <Modal title={t("New user")} onClose={() => setCreating(false)}><Form submit={t("Create user")} values={{ can_create_group: true, reset_password: !!mail }} fields={(form) => fields(null, mail ? form.reset_password : undefined)} onCancel={() => setCreating(false)} onSubmit={async (form) => { await api.post("/users", { ...form, skip_confirmation: true }); setCreating(false); list.reload(); }} /></Modal>}
    </>
  );
}

export function UserPage({ username }) {
  useTitle(username);
  const me = useUser();
  const navigate = useNavigate();
  const found = useApi("/users", { username });
  const id = found.data?.[0]?.id;
  const user = useApi(id && `/users/${id}`);
  const keys = useApi(id && `/users/${id}/keys`).data || [];
  if (found.data && !id) return <Empty title={t("No user matches")} />;
  if (found.error) return <Loaded from={found} />;
  const act = (action) => async () => {
    await api.post(`/users/${id}/${action}`);
    user.reload();
  };
  return (
    <Loaded from={user}>
      {(u) => (
        <>
          <PageHead title={u.name} sub={<>@{u.username} · {u.email} {u.is_admin && <Badge kind="info">{t("Admin")}</Badge>} {stateBadge(u)}</>}>
            <Button to={`/${u.username}`}>{t("Profile")}</Button>
            {u.id !== me.id && (u.state === "active" ? <Action confirm={t("{name} is signed out and can't sign in anymore.", { name: u.name })} run={act("block")}>{t("Block")}</Action> : <Action run={act("unblock")}>{t("Unblock")}</Action>)}
            {u.two_factor_enabled && <Action confirm={t("The password of {name} is enough to sign in again.", { name: u.name })} run={async () => { await api.del(`/v1/admin/users/${id}/mfa`); user.reload(); }}>{t("Turn off two-factor authentication")}</Action>}
            {u.id !== me.id && <Action kind="danger" confirm={t("The account of {name} is deleted. What it wrote is kept, under the name of a ghost user.", { name: u.name })} run={async () => { await api.del(`/users/${id}`); navigate("/admin/users"); }}>{t("Delete user")}</Action>}
          </PageHead>
          <Card title={t("Account")}><dl className="facts"><dt>ID</dt><dd>{u.id}</dd><dt>{t("Created")}</dt><dd><Time at={u.created_at} /></dd><dt>{t("Last sign-in")}</dt><dd>{u.current_sign_in_at ? <Time at={u.current_sign_in_at} /> : t("Never")}</dd><dt>{t("Two-factor authentication")}</dt><dd>{u.two_factor_enabled ? t("On") : t("Off")}</dd><dt>{t("SSH keys")}</dt><dd>{keys.length}</dd></dl></Card>
          <Card title={t("Edit")}><Form key={u.id} values={{ name: u.name, username: u.username, email: u.email, admin: u.is_admin, external: u.external, can_create_group: u.can_create_group }} fields={fields(u)} onSubmit={async ({ password, ...form }) => { const next = await api.put(`/users/${id}`, { ...form, ...(password && { password }) }); if (next.username !== username) navigate(`/admin/users/${next.username}`, { replace: true }); else user.reload(); }} /></Card>
          <UserIps user={u} />
          <Card title={t("Projects")}><ProjectList path={`/users/${id}/projects`} /></Card>
        </>
      )}
    </Loaded>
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
