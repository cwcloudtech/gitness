import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { usePaged } from "../lib/useApi";
import { Avatar, Empty, Loaded, Pager, Time } from "./bits";

const actions = () => ({
  opened: t("opened"), created: t("created"), closed: t("closed"), reopened: t("reopened"), merged: t("merged"), accepted: t("merged"), approved: t("approved"), "commented on": t("commented on"),
  "pushed to": t("pushed to"), "pushed new": t("pushed new"), deleted: t("deleted"), joined: t("joined the project"), left: t("left the project"), updated: t("updated"), imported: t("imported"),
});
const pages = { Issue: "issues", WorkItem: "issues", MergeRequest: "merge_requests", Milestone: "milestones" };

/** What happened. `project`: the path, for the links; the events of everywhere only have an id. */
export function Events({ path, params, project }) {
  const list = usePaged(path, params);
  const base = (e) => (project ? `/${project}` : `/projects/${e.project_id}`);
  const link = (e) => {
    const kind = pages[e.note?.noteable_type || e.target_type];
    const iid = e.note?.noteable_iid || e.target_iid;
    return project && kind && iid ? `${base(e)}/-/${kind}/${iid}${e.note ? `#note_${e.note.id}` : ""}` : null;
  };
  return (
    <>
      <Loaded from={list} empty={<Empty title={t("Nothing happened yet")} />}>
        {(events) => (
          <ul className="rows">
            {events.map((e) => (
              <li className="row" key={e.id ?? `${e.created_at}${e.target_id}`}>
                <Avatar of={e.author} size={32} />
                <div className="grow">
                  <div>
                    <Link to={`/${e.author_username}`}><strong>{e.author?.name || e.author_username}</strong></Link> {actions()[e.action_name] || e.action_name}{" "}
                    {e.push_data && (project && e.push_data.action !== "removed" ? <Link className="mono" to={`${base(e)}/-/commits/${e.push_data.ref}`}>{e.push_data.ref}</Link> : <span className="mono">{e.push_data.ref}</span>)}
                    {e.target_title && (link(e) ? <Link to={link(e)}>{e.target_title}</Link> : e.target_title)}
                    {!project && <> · <Link to={base(e)}>{t("project")}</Link></>}
                  </div>
                  {e.push_data?.commit_title && <p className="muted ellipsis">{e.push_data.commit_count > 1 && `${tn(e.push_data.commit_count, "{n} commit", "{n} commits")} · `}<span className="mono">{e.push_data.commit_to?.slice(0, 8)}</span> {e.push_data.commit_title}</p>}
                  {e.note && <p className="muted ellipsis">{e.note.body}</p>}
                </div>
                <span className="muted"><Time at={e.created_at} /></span>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}
