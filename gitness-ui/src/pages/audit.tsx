import { useState } from "react";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";
import { FiActivity, FiCopy, FiEye, FiMapPin, FiShield, FiSlash, FiSunrise, FiUnlock } from "react-icons/fi";
import { Link } from "react-router-dom";
import { locale, t, tn } from "../i18n";
import { api, enc } from "../lib/api";
import { dateTime } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { AuditEvent, IP, IPGeo, IPStats, Someone, User } from "../types";
import { Avatar, Badge, Card, Empty, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, Modal, Select, Tabs, copy } from "../ui/controls";
import { Form } from "../ui/form";
import { FilterBox } from "../ui/pickers";

const useTitle = (title: string) => usePage([title, t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [title]] });

const known = (code?: string) => /^[A-Z]{2}$/i.test(code || "");
const flag = (code: string) => (known(code) ? String.fromCodePoint(...[...code.toUpperCase()].map((c) => 0x1f1a5 + c.charCodeAt(0))) : "");
const country = (geo: IPGeo) => (known(geo.country_code) ? new Intl.DisplayNames([locale], { type: "region" }).of(geo.country_code.toUpperCase()) : geo.country);
const placeOf = (geo?: IPGeo | null) => (geo ? [geo.city, country(geo)].filter(Boolean).join(", ") : "");

const Place = ({ geo, short }: { geo?: IPGeo | null; short?: boolean }) => {
  if (!geo) return <span className="muted">—</span>;
  const more = [geo.region, geo.org || geo.isp, geo.asn, geo.timezone].filter(Boolean).join(" · ");
  return <span title={[placeOf(geo), more].filter(Boolean).join("\n")}><span aria-hidden>{flag(geo.country_code)}</span> {short ? geo.country_code : placeOf(geo)}</span>;
};

const Person = ({ user, name, title }: { user?: (Someone & { name: string }) | null; name?: string; title?: string }) =>
  user ? <Link className="user-link" to={`/admin/users/${user.username}`} title={title || user.name}><Avatar of={user} size={20} /><span>@{user.username}</span></Link>
    : name ? <span title={t("Ghost User")}>@{name}</span> : <span className="muted">{t("Anonymous")}</span>;

/** Bans an address: the one of a row, or one typed by hand. */
const BanModal = ({ ip, onClose, onDone }: { ip: string; onClose: () => void; onDone: () => void }) => (
  <Modal title={t("Ban an IP address")} onClose={onClose}>
    <p className="muted">{t("It can't reach the interface, the API nor the repositories anymore.")}</p>
    <Form<{ ip: string; reason: string }> danger submit={t("Ban")} done={t("Address successfully banned")} values={{ ip, reason: "" }} onCancel={onClose}
      fields={[{ name: "ip", label: t("IP address"), required: true, readOnly: !!ip, autoFocus: !ip, autoCapitalize: "none", spellCheck: false }, { name: "reason", label: t("Reason"), maxLength: 500, autoFocus: !!ip }]}
      onSubmit={async (form) => { await api.post(`/v1/admin/ips/${enc(form.ip.trim())}/ban`, { reason: form.reason }); onDone(); onClose(); }} />
  </Modal>
);

function IpTable({ rows, reload, accounts = true }: { rows: IP[]; reload: () => void; accounts?: boolean }) {
  const [banning, setBanning] = useState<string | null>(null);
  return (
    <div className="table-scroll">
      <table className="table">
        <thead><tr><th>{t("IP address")}</th><th>{t("Location")}</th>{accounts && <th>{t("Accounts")}</th>}<th>{t("Last visit")}</th><th>{t("Status")}</th><th /></tr></thead>
        <tbody>
          {rows.map((x) => {
            const admin = x.users.some((u) => u.is_admin);
            const at = `/v1/admin/ips/${enc(x.ip)}`;
            return (
              <tr key={x.ip}>
                <td className="nowrap"><code>{x.ip}</code> <Button small kind="ghost" icon={FiCopy} title={t("Copy")} aria-label={t("Copy")} onClick={() => copy(x.ip)} /></td>
                <td><Place geo={x.geo} />{(x.geo?.org || x.geo?.isp) && <div><small className="muted">{x.geo.org || x.geo.isp}</small></div>}</td>
                {accounts && <td><div className="badges">{x.users.length ? x.users.slice(0, 5).map((u) => <span key={u.id} className="icon-line"><Person user={u} title={`${u.name} · ${tn(u.days, "{n} day", "{n} days")}`} />{u.is_admin && <FiShield aria-label={t("Administrator")} title={t("Administrator")} />}</span>) : <Person />}{x.users.length > 5 && <span className="muted">+{x.users.length - 5}</span>}</div></td>}
                <td className="nowrap"><Time at={x.last_seen_at} /></td>
                <td>{x.banned ? <><Badge kind="danger" icon={FiSlash}>{t("Banned")}</Badge><div><small className="muted">{[x.ban?.reason, x.ban?.by && `@${x.ban.by}`].filter(Boolean).join(" · ")}</small></div></> : <Badge kind="success">{t("Allowed")}</Badge>}</td>
                <td><div className="actions">
                  <Button small icon={FiActivity} to={`/admin/audit?ip=${enc(x.ip)}`} title={t("Audit trail")} aria-label={t("Audit trail")} />
                  <Action small icon={FiMapPin} title={t("Update the location")} aria-label={t("Update the location")} run={async () => { await api.post(`${at}/locate`); reload(); }} />
                  {x.banned ? <Action small icon={FiUnlock} done={t("Ban lifted")} run={async () => { await api.del(`${at}/ban`); reload(); }}>{t("Lift the ban")}</Action>
                    : <Button small kind="danger" icon={FiSlash} disabled={admin} title={admin ? t("An administrator uses this address: it can't be banned.") : undefined} onClick={() => setBanning(x.ip)}>{t("Ban")}</Button>}
                </div></td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {banning && <BanModal ip={banning} onClose={() => setBanning(null)} onDone={reload} />}
    </div>
  );
}

export function Ips() {
  useTitle(t("IP addresses"));
  const [query, setQuery] = useQuery();
  const banned = query.get("banned") || "";
  const list = usePaged<IP[]>("/v1/admin/ips", { search: query.get("search"), banned });
  const stats = useApi<IPStats>("/v1/admin/ips/stats");
  const [banning, setBanning] = useState(false);
  const reload = () => { list.reload(); stats.reload(); };
  const tiles: [string, IconType, keyof IPStats][] = [[t("Known addresses"), FiMapPin, "total"], [t("Banned"), FiSlash, "banned"], [t("Seen today"), FiEye, "seen_today"], [t("New today"), FiSunrise, "new_today"]];
  return (
    <>
      <PageHead title={t("IP addresses")} sub={t("Who reaches this instance, and from where. The address of an administrator can't be banned.")}><Button kind="danger" icon={FiSlash} onClick={() => setBanning(true)}>{t("Ban an IP address")}</Button></PageHead>
      <div className="tiles tiles-4">{tiles.map(([label, Icon, key]) => <div key={key} className="tile"><Icon aria-hidden /><span>{label}</span><strong>{stats.data?.[key]?.toLocaleString(locale) ?? "—"}</strong></div>)}</div>
      <Tabs label={t("IP addresses")} items={[["", t("All")], ["true", t("Banned")], ["false", t("Allowed")]].map(([k, label]) => ({ label, active: banned === k, count: banned === k ? list.page?.total : undefined, onClick: () => setQuery({ banned: k }) }))} />
      <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Address, country, city, provider or account")} /></div>
      <Loaded from={list} empty={<Empty title={t("No IP address matches")} />}>{(rows) => <Card flush><IpTable rows={rows} reload={reload} /></Card>}</Loaded>
      <Pager page={list.page} />
      {banning && <BanModal ip="" onClose={() => setBanning(false)} onDone={reload} />}
    </>
  );
}

/** The addresses of an account, on its page. */
export function UserIps({ user }: { user: Pick<User, "id"> }) {
  const list = useApi<IP[]>("/v1/admin/ips", { user_id: user.id, per_page: 20 });
  return (
    <Card title={t("IP addresses")} flush actions={<Button small icon={FiActivity} to={`/admin/audit?user_id=${user.id}`}>{t("Audit trail")}</Button>}>
      <Loaded from={list} lines={2} empty={<p className="muted pad">{t("No IP address matches")}</p>}>{(rows) => <IpTable rows={rows} reload={list.reload} accounts={false} />}</Loaded>
    </Card>
  );
}

const methods: Record<string, string> = { POST: "success", PUT: "info", PATCH: "info", DELETE: "danger" };

const What = ({ event }: { event: AuditEvent }) => {
  const [method, ...route] = event.action.split(" ");
  if (event.action === "git push") return <><Badge kind="warning">GIT</Badge> <code>push</code></>;
  return <><Badge kind={methods[method] || "neutral"}>{method}</Badge> <code>{route.join(" ").replace(/^\/api\/v4\//, "")}</code></>;
};

const Result = ({ status }: { status: number }) => <Badge kind={status >= 500 ? "danger" : status >= 400 ? "warning" : "success"}>{status}</Badge>;

const via = (v: string) => ({ session: t("Interface"), token: t("Access token"), job: t("CI/CD job"), password: t("Password"), ssh: "SSH" } as Record<string, string>)[v] || v;

function Event({ event: e, onClose }: { event: AuditEvent; onClose: () => void }) {
  const lines = ([
    [t("Date"), dateTime(e.created_at)],
    [t("Description"), e.summary && <span lang="en">{e.summary}</span>],
    [t("Account"), <Person key="p" user={e.user} name={e.username} />],
    [t("In the name of"), e.as && `@${e.as}`],
    [t("Signed in with"), e.via && via(e.via)],
    [t("Target"), e.target],
    [t("Path"), <code key="c">{e.path}</code>],
    [t("Parameters sent"), e.fields?.length && <code>{e.fields.join(", ")}</code>],
    ...Object.entries(e.details || {}).map(([k, v]) => [k === "reason" ? t("Reason") : k, String(v)]),
    [t("Status"), <Result key="s" status={e.status} />],
    [t("IP address"), e.ip && <><code>{e.ip}</code> <Place geo={e.geo} /></>],
    ["CID", <code key="i">{e.cid}</code>],
  ] as [string, ReactNode][]).filter(([, v]) => v);
  return <Modal title={<What event={e} />} onClose={onClose}><dl className="facts">{lines.map(([k, v]) => [<dt key={k}>{k}</dt>, <dd key={`${k}-`}>{v}</dd>])}</dl></Modal>;
}

export function Audit() {
  useTitle(t("Audit trail"));
  const [query, setQuery] = useQuery();
  const get = (name: string) => query.get(name) || "";
  const list = usePaged<AuditEvent[]>("/v1/admin/audit", Object.fromEntries(["search", "user_id", "ip", "result", "from", "to"].map((k) => [k, get(k)])));
  const [shown, setShown] = useState<AuditEvent | null>(null);
  const only = ([["ip", get("ip")], ["user_id", get("user_id") && (list.data?.[0]?.user ? `@${list.data[0].user.username}` : `#${get("user_id")}`)]] as [string, string][]).filter(([, v]) => v);
  return (
    <>
      <PageHead title={t("Audit trail")} sub={t("What the users changed, on the interface, with the API and with git. The values they sent aren't kept.")} />
      <div className="filters">
        <FilterBox value={get("search")} onChange={(search) => setQuery({ search })} placeholder={t("Action, account, project, address or CID")} />
        <Select value={get("result")} onChange={(result) => setQuery({ result })} aria-label={t("Status")} options={[["", t("All the results")], ["success", t("Accepted")], ["failure", t("Refused")]]} />
        <label className="inline-date">{t("From")} <input type="date" value={get("from")} max={get("to") || undefined} onChange={(e) => setQuery({ from: e.target.value })} /></label>
        <label className="inline-date">{t("Until")} <input type="date" value={get("to")} min={get("from") || undefined} onChange={(e) => setQuery({ to: e.target.value })} /></label>
      </div>
      {only.length > 0 && <div className="badges">{only.map(([k, v]) => <Badge key={k} kind="info">{v} <button type="button" className="badge-x" onClick={() => setQuery({ [k]: "" })} aria-label={t("Remove {name}", { name: v })}>×</button></Badge>)}</div>}
      <Loaded from={list} empty={<Empty title={t("No action matches")} />}>
        {(rows) => (
          <Card flush>
            <div className="table-scroll">
              <table className="table">
                <thead><tr><th>{t("Date")}</th><th>{t("Account")}</th><th>{t("Action")}</th><th>{t("Target")}</th><th>{t("Status")}</th><th>{t("IP address")}</th><th /></tr></thead>
                <tbody>
                  {rows.map((e) => (
                    <tr key={e.id}>
                      <td className="nowrap"><Time at={e.created_at} /></td>
                      <td><Person user={e.user} name={e.username} />{e.as && <div><small className="muted">→ @{e.as}</small></div>}</td>
                      <td className="nowrap" title={e.summary}><What event={e} /></td>
                      <td className="nowrap">{e.target || <span className="muted">—</span>}</td>
                      <td><Result status={e.status} /></td>
                      <td className="nowrap">{e.ip ? <><Link to={`/admin/ips?search=${enc(e.ip)}`}><code>{e.ip}</code></Link> {e.geo && <Place geo={e.geo} short />}</> : <span className="muted">—</span>}</td>
                      <td><div className="actions"><Button small icon={FiEye} title={t("Details")} aria-label={t("Details")} onClick={() => setShown(e)} /></div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </Card>
        )}
      </Loaded>
      <Pager page={list.page} />
      {shown && <Event event={shown} onClose={() => setShown(null)} />}
    </>
  );
}
