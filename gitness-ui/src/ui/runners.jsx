import { useState } from "react";
import { FiPause, FiPlay } from "react-icons/fi";
import { t } from "../i18n";
import { api } from "../lib/api";
import { usePaged, useQuery } from "../lib/useApi";
import { Alert, Badge, Card, Empty, Loaded, Pager, Time } from "./bits";
import { Action, Button, CopyField, Modal } from "./controls";
import { Form } from "./form";

const kinds = () => ({ instance_type: t("Instance"), group_type: t("Group"), project_type: t("Project") });
const state = (r) => (r.status === "online" ? ["success", t("Online")] : r.status === "never_contacted" ? ["warning", t("Never contacted")] : r.status === "stale" ? ["danger", t("Stale")] : ["neutral", t("Offline")]);

/** The runners of a project, a group or everywhere. `owner`: what a new one belongs to. */
export function Runners({ path, owner, admin }) {
  const [query, setQuery] = useQuery();
  const list = usePaged(path, admin ? { type: query.get("type"), status: query.get("status") } : {}, { poll: 30000 });
  const [creating, setCreating] = useState(false);
  const [made, setMade] = useState(null);
  const [editing, setEditing] = useState(null);
  const create = async (form) => {
    setMade(await api.post("/user/runners", { ...owner, ...form, tag_list: (form.tag_list || "").split(",").map((x) => x.trim()).filter(Boolean), maximum_timeout: form.maximum_timeout ? Number(form.maximum_timeout) : undefined }));
    setCreating(false);
    list.reload();
  };
  const own = (r) => admin || r.runner_type === owner.runner_type;
  const save = async (r, body) => {
    await api.put(`/runners/${r.id}`, body);
    list.reload();
  };
  const fields = [
    { name: "description", label: t("Runner description"), autoFocus: true },
    { name: "tag_list", label: t("Tags"), placeholder: "docker, linux", hint: t("Separated by commas. The runner only takes the jobs which have the same tags.") },
    { name: "run_untagged", label: t("Run untagged jobs"), type: "checkbox" },
    { name: "locked", label: t("Lock to current projects"), type: "checkbox" },
    { name: "maximum_timeout", label: t("Maximum job timeout"), type: "number", min: 600, hint: t("In seconds, at least 600.") },
  ];
  return (
    <Card title={t("Runners")} sub={t("They run the jobs. An official gitlab-runner works as well as gitness-runner.")} count={list.page?.total} flush actions={<Button small kind="confirm" onClick={() => setCreating(true)}>{t("New runner")}</Button>}>
      {admin && <div className="filters pad">
        <select aria-label={t("Type")} value={query.get("type") || ""} onChange={(e) => setQuery({ type: e.target.value })}><option value="">{t("Every type")}</option>{Object.entries(kinds()).map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        <select aria-label={t("Status")} value={query.get("status") || ""} onChange={(e) => setQuery({ status: e.target.value })}><option value="">{t("Every status")}</option>{["online", "offline", "stale", "never_contacted"].map((s) => <option key={s} value={s}>{state({ status: s })[1]}</option>)}</select>
      </div>}
      <Loaded from={list} lines={3} empty={<Empty title={t("No runner here")}>{t("Without a runner, the jobs stay pending.")}</Empty>}>
        {(rows) => (
          <ul className="rows">
            {rows.map((r) => {
              const [kind, text] = state(r);
              return (
                <li className="row" key={r.id}>
                  <Badge kind={kind}>{text}</Badge>
                  <div className="grow"><div className="row-title"><strong>#{r.id}</strong> {r.description || r.name}<Badge>{kinds()[r.runner_type] || r.runner_type}</Badge>{r.paused && <Badge kind="warning">{t("Paused")}</Badge>}{r.tag_list?.map((x) => <Badge kind="info" key={x}>{x}</Badge>)}</div><div className="row-sub muted">{r.version && <span>{r.version}</span>}{r.ip_address && <span>{r.ip_address}</span>}{r.contacted_at && <span>{t("last contact")} <Time at={r.contacted_at} /></span>}</div></div>
                  {own(r) && <div className="actions"><Action small icon={r.paused ? FiPlay : FiPause} title={r.paused ? t("Resume") : t("Pause")} aria-label={`${r.paused ? t("Resume") : t("Pause")} #${r.id}`} run={() => save(r, { paused: !r.paused })} /><Button small onClick={async () => setEditing(await api.get(`/runners/${r.id}`).catch(() => r))}>{t("Edit")}</Button><Action small confirm={t("The runner #{id} can't take any job anymore.", { id: r.id })} run={async () => { await api.del(`/runners/${r.id}`); list.reload(); }}>{t("Delete")}</Action></div>}
                </li>
              );
            })}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {creating && <Modal title={t("New runner")} onClose={() => setCreating(false)}><Form submit={t("Create runner")} onCancel={() => setCreating(false)} onSubmit={create} fields={fields.filter((f) => f.name !== "locked" || owner.runner_type === "project_type")} /></Modal>}
      {editing && <Modal title={t("Edit runner #{id}", { id: editing.id })} onClose={() => setEditing(null)}><Form values={{ description: editing.description || "", tag_list: (editing.tag_list || []).join(", "), run_untagged: editing.run_untagged, locked: editing.locked, maximum_timeout: editing.maximum_timeout || "" }} onCancel={() => setEditing(null)} fields={fields}
        onSubmit={async (form) => { await save(editing, { ...form, tag_list: form.tag_list.split(",").map((x) => x.trim()).filter(Boolean), maximum_timeout: form.maximum_timeout ? Number(form.maximum_timeout) : null }); setEditing(null); }} /></Modal>}
      {made && (
        <Modal wide title={t("Register the runner")} onClose={() => setMade(null)}>
          <Alert kind="warning">{t("Copy the token now: it isn't shown again.")}</Alert>
          <CopyField label={t("Runner authentication token")} value={made.token} />
          <CopyField label={t("With gitlab-runner")} value={`gitlab-runner register --non-interactive --url ${window.location.origin} --token ${made.token} --executor docker --docker-image alpine:latest`} />
        </Modal>
      )}
    </Card>
  );
}
