import { useState } from "react";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { MAINTAINER, OWNER, roleName, roleOptions } from "../lib/access";
import { api } from "../lib/api";
import { day } from "../lib/format";
import { usePage } from "../lib/page";
import { usePaged, useQuery } from "../lib/useApi";
import type { GroupPage, ProjectPage } from "../routes";
import type { Group, Member, SharedGroup, User } from "../types";
import { Avatar, Badge, Card, Empty, Loaded, PageHead, Pager } from "../ui/bits";
import { Action, Button, Modal, Select, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import { FilterBox, Picker, UserPicker } from "../ui/pickers";
import { attempt } from "../ui/toast";

/** Who is invited: people, or a group. */
interface Invited {
  id: number;
  name: string;
  full_path?: string;
}
interface InviteProps {
  scope: string;
  level: number;
  group: boolean;
  onClose: () => void;
  done: () => void;
}

function Invite({ scope, level, group, onClose, done }: InviteProps) {
  const [who, setWho] = useState<Invited[]>([]);
  const pick = (x: Invited) => setWho(who.some((w) => w.id === x.id) ? who.filter((w) => w.id !== x.id) : group ? [x] : [...who, x]);
  const send = async ({ access_level, expires_at }: { access_level: number; expires_at?: string }) => {
    if (!who.length) throw new Error(group ? t("Pick a group.") : t("Pick at least one person."));
    if (group) await api.post(`${scope}/share`, { group_id: who[0].id, group_access: Number(access_level), expires_at });
    else await api.post(`${scope}/members`, { user_id: who.map((w) => w.id).join(","), access_level: Number(access_level), expires_at });
    done();
  };
  return (
    <Modal title={group ? t("Invite a group") : t("Invite members")} onClose={onClose}>
      <Form submit={t("Invite")} onSubmit={send} onCancel={onClose} values={{ access_level: 30 }}
        fields={[{ name: "access_level", label: group ? t("Highest role") : t("Role"), type: "select", options: roleOptions(Math.min(level, OWNER)) }, { name: "expires_at", label: t("Access expiration date (optional)"), type: "date" }]}>
        <div className="field">
          <span className="legend">{group ? t("Group") : t("People")}</span>
          <div className="badges">{who.map((w) => <Badge key={w.id}>{w.full_path || w.name} <button type="button" className="icon-btn" onClick={() => pick(w)} aria-label={t("Remove {name}", { name: w.name })}>×</button></Badge>)}</div>
          {group ? <Picker label={t("Select a group")} path="/groups" render={(g: Group) => g.full_path} onPick={pick} value={who.map((w) => w.id)} /> : <UserPicker label={t("Select people")} many onPick={pick} value={who.map((w) => w.id)} />}
        </div>
      </Form>
    </Modal>
  );
}

interface MembersProps {
  scope: string;
  level: number;
  user: User | null;
  title: string;
  groups?: SharedGroup[];
  reload: () => void;
  /** The id of the project or of the group. */
  source: number;
}

function Members({ scope, level, user, title, groups, reload, source }: MembersProps) {
  const [query, setQuery] = useQuery();
  const [inviting, setInviting] = useState("");
  const tab = query.get("tab") || "members";
  const list = usePaged<Member[]>(`${scope}/members/all`, { query: query.get("search") });
  const can = level >= MAINTAINER;
  const save = (m: Member, body: { access_level: number; expires_at: string | null }) => attempt(async () => { await api.put(`${scope}/members/${m.id}`, body); list.reload(); }, t("Changes successfully saved"));
  const own = (m: Member) => m.source_id == null || m.source_id === source;
  return (
    <>
      <PageHead title={title}>{can && <><Button onClick={() => setInviting("group")}>{t("Invite a group")}</Button><Button kind="confirm" onClick={() => setInviting("people")}>{t("Invite members")}</Button></>}</PageHead>
      <Tabs label={title} items={([["members", t("Members"), list.page?.total], ["groups", t("Groups"), groups?.length || undefined]] as [string, string, number | null | undefined][]).map(([k, label, count]) => ({ label, count, active: tab === k, onClick: () => setQuery({ tab: k }) }))} />
      {tab === "groups" ? (
        groups?.length ? <ul className="rows">{groups.map((g) => <li className="row" key={g.group_id}><div className="grow"><Link to={`/groups/${g.group_full_path}`}>{g.group_full_path}</Link></div><Badge>{roleName(g.group_access_level)}</Badge>{g.expires_at && <span className="muted">{t("until {date}", { date: day(g.expires_at) })}</span>}{can && <Action small confirm={t("The members of {name} lose the access which this gave them.", { name: g.group_name })} done={t("Group successfully removed")} run={async () => { await api.del(`${scope}/share/${g.group_id}`); reload(); }}>{t("Remove")}</Action>}</li>)}</ul>
          : <Empty title={t("No group is invited")} />
      ) : (
        <>
          <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Filter members")} /></div>
          <Loaded from={list} empty={<Empty title={t("No member matches")} />}>
            {(rows) => (
              <Card flush>
                <div className="table-scroll"><table className="table">
                  <thead><tr><th>{t("Account")}</th><th className="desktop-only">{t("Source")}</th><th>{t("Role")}</th><th>{t("Expiration")}</th><th /></tr></thead>
                  <tbody>
                    {rows.map((m) => (
                      <tr key={m.id}>
                        <td><Link to={`/${m.username}`} className="user-link"><Avatar of={m} size={32} /><span><strong>{m.name}</strong><br /><span className="muted">@{m.username}</span></span></Link>{m.id === user?.id && <Badge kind="success">{t("It's you")}</Badge>}</td>
                        <td className="desktop-only">{own(m) ? t("Direct member") : t("Inherited")}</td>
                        <td>{can && own(m) && m.access_level <= level ? <Select aria-label={t("Role of {name}", { name: m.name })} value={m.access_level} onChange={(role) => save(m, { access_level: Number(role), expires_at: m.expires_at })} options={roleOptions(level)} /> : roleName(m.access_level)}</td>
                        <td>{can && own(m) ? <input type="date" aria-label={t("Expiration of {name}", { name: m.name })} defaultValue={m.expires_at || ""} onBlur={(e) => e.target.value !== (m.expires_at || "") && save(m, { access_level: m.access_level, expires_at: e.target.value })} /> : m.expires_at ? day(m.expires_at) : "—"}</td>
                        <td className="nowrap">{own(m) && (can || m.id === user?.id) && <Action small confirm={m.id === user?.id ? t("You lose your access.") : t("{name} loses the access given here.", { name: m.name })} done={t("Member successfully removed")} run={async () => { await api.del(`${scope}/members/${m.id}`); list.reload(); }}>{m.id === user?.id ? t("Leave") : t("Remove")}</Action>}</td>
                      </tr>
                    ))}
                  </tbody>
                </table></div>
              </Card>
            )}
          </Loaded>
          <Pager page={list.page} />
        </>
      )}
      {inviting && <Invite scope={scope} level={level} group={inviting === "group"} onClose={() => setInviting("")} done={() => { setInviting(""); list.reload(); reload(); }} />}
    </>
  );
}

export function ProjectMembers({ project, reloadProject, name, ...props }: ProjectPage) {
  usePage([t("Members"), name], { crumbs: [[t("Members")]] });
  return <Members {...props} title={t("Project members")} groups={project.shared_with_groups} reload={reloadProject} source={project.id} />;
}

export function GroupMembers({ group, reloadGroup, name, ...props }: GroupPage) {
  usePage([t("Members"), name], { crumbs: [[t("Members")]] });
  return <Members {...props} title={t("Group members")} groups={group.shared_with_groups} reload={reloadGroup} source={group.id} />;
}
