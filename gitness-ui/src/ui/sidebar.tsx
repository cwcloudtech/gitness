import { useState } from "react";
import type { ReactNode } from "react";
import { FiBell, FiBellOff } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { api } from "../lib/api";
import type { Problem } from "../lib/api";
import { day, localPath } from "../lib/format";
import { useApi } from "../lib/useApi";
import type { Label as LabelData, MergeRequest, User, UserSummary } from "../types";
import { Label, UserLink } from "./bits";
import { Action, Button, CopyButton } from "./controls";
import { labelName } from "./lists";
import type { Item, ItemKind } from "./lists";
import { LabelPicker, MilestonePicker, UserPicker } from "./pickers";
import { attempt } from "./toast";

export const Block = ({ title, edit, children }: { title: string; edit?: ReactNode; children: ReactNode }) => <section className="side-block"><header><h2>{title}</h2>{edit}</header><div>{children}</div></section>;

/** The e-mails about this discussion, whatever the notification level. */
function Follow({ item, path }: { item: Item; path: string }) {
  const [on, setOn] = useState(item.subscribed);
  return (
    <Block title={t("Notifications")} edit={<Action small icon={on ? FiBellOff : FiBell} run={async () => { await api.post(`${path}/${on ? "unsubscribe" : "subscribe"}`).catch((e: Problem) => { if (e.status !== 304) throw e; }); setOn(!on); }}>{on ? t("Unfollow") : t("Follow")}</Action>}>
      <span className="muted">{on ? t("You follow this discussion.") : t("You don't follow this discussion.")}</span>
    </Block>
  );
}

export const None = () => <span className="muted">{t("None")}</span>;

interface PeopleProps {
  title: string;
  list: UserSummary[];
  scope: string;
  onSave: (ids: (number | null)[]) => void;
  can?: boolean;
  me?: User | null;
}

/** Several people picked one by one; the change is sent as soon as it's done. */
function People({ title, list, scope, onSave, can, me }: PeopleProps) {
  const ids: (number | null)[] = list.map((u) => u.id);
  const toggle = (u: { id: number | null }) => onSave(ids.includes(u.id) ? ids.filter((id) => id !== u.id) : [...ids, u.id]);
  return (
    <Block title={title} edit={can && <UserPicker scope={scope} label={t("Edit")} small align="right" value={ids} onPick={toggle} many extra={ids.length ? [[{ id: null }, t("Unassigned")]] : undefined} />}>
      {list.length ? <ul className="plain">{list.map((u) => <li key={u.id}><UserLink user={u} size={24} /></li>)}</ul> : <None />}
      {can && me && !ids.includes(me.id) && <> <button type="button" className="link" onClick={() => toggle(me)}>{t("Assign yourself")}</button></>}
    </Block>
  );
}

export interface ItemSidebarProps {
  item: Item & Partial<Pick<MergeRequest, "reviewers">>;
  kind: ItemKind;
  scope: string;
  at: string;
  user: User | null;
  can?: boolean;
  /** The labels are for the developers. */
  canLabel: boolean;
  save: (changes: Record<string, unknown>) => unknown;
  children?: ReactNode;
}

/**
 * The column on the right of an issue or a merge request. `save(changes)` sends them.
 */
export function ItemSidebar({ item, kind, scope, at, user, can, canLabel, save, children }: ItemSidebarProps) {
  const [date, setDate] = useState(false);
  const { data: labels = [], reload } = useApi<LabelData[]>(`${scope}/labels`, { per_page: 100 });
  const participants = useApi<UserSummary[]>(`${scope}/${kind}/${item.iid}/participants`).data || [];
  const names = item.labels.map(labelName);
  const label = (name: string) => labels.find((l) => l.name === name) || name;
  const change = (body: Record<string, unknown>) => attempt(() => save(body));
  const pickLabel = async ({ name }: { name: string }) => {
    await change(names.includes(name) ? { remove_labels: name } : { add_labels: name });
    if (!labels.some((l) => l.name === name)) reload(); // it was created
  };
  const setPeople = (key: string) => (ids: (number | null)[]) => change({ [key]: ids.includes(null) || !ids.length ? [0] : ids });
  return (
    <aside className="side" aria-label={t("Details")}>
      <People title={t("Assignees")} list={item.assignees || []} scope={scope} can={can} me={user} onSave={setPeople("assignee_ids")} />
      {kind === "merge_requests" && <People title={t("Reviewers")} list={item.reviewers || []} scope={scope} can={can} onSave={setPeople("reviewer_ids")} />}
      <Block title={t("Labels")} edit={canLabel && <LabelPicker creates scope={scope} label={t("Edit")} small align="right" value={names} onPick={pickLabel} />}>
        {names.length ? <div className="badges">{names.map((n) => <Label key={n} label={label(n)} to={`${at}/${kind}?label_name[]=${encodeURIComponent(n)}`} onRemove={canLabel ? () => change({ remove_labels: n }) : undefined} />)}</div> : <None />}
      </Block>
      <Block title={t("Milestone")} edit={can && <MilestonePicker scope={scope} label={t("Edit")} small align="right" value={[item.milestone?.id]} extra={item.milestone ? [[{ id: 0 }, t("No milestone")]] : undefined} onPick={(m) => change({ milestone_id: m.id })} />}>
        {item.milestone ? <Link to={localPath(item.milestone.web_url)}>{item.milestone.title}</Link> : <None />}
      </Block>
      {kind === "issues" && (
        <Block title={t("Due date")} edit={can && <Button small onClick={() => setDate(!date)}>{t("Edit")}</Button>}>
          {date ? <input type="date" aria-label={t("Due date")} defaultValue={item.due_date || ""} autoFocus onChange={(e) => (/^2\d{3}|^$/.test(e.target.value)) && change({ due_date: e.target.value || null })} onBlur={() => setDate(false)} /> : item.due_date ? day(item.due_date) : <None />}
        </Block>
      )}
      {item.time_stats?.human_time_estimate || item.time_stats?.human_total_time_spent ? <Block title={t("Time tracking")}>{t("Spent: {spent}", { spent: item.time_stats.human_total_time_spent || "0" })} · {t("Estimated: {estimate}", { estimate: item.time_stats.human_time_estimate || "—" })}</Block> : null}
      {children}
      {user && <Follow key={String(item.subscribed)} item={item} path={`${scope}/${kind}/${item.iid}`} />}
      {participants.length > 0 && <Block title={t("Participants")}><ul className="plain">{participants.slice(0, 10).map((u) => <li key={u.id}><UserLink user={u} /></li>)}</ul></Block>}
      <Block title={t("Reference")}><span className="mono">{item.references?.full}</span> <CopyButton text={item.references?.full || ""} /></Block>
    </aside>
  );
}
