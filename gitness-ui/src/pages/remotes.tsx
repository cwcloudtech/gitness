import { useEffect, useRef, useState } from "react";
import { FiDownloadCloud, FiGitMerge, FiPlus } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { Remote as ApiRemote, RemoteConflict, RemoteImport, RemoteSide, With } from "../types";
import { Alert, Badge, Card, Empty, Loaded, PageHead, Time } from "../ui/bits";
import { Action, Button, Modal } from "../ui/controls";
import { Form } from "../ui/form";
import { toast } from "../ui/toast";

const base = "/v1/admin/remotes";
/** How far the copy of a kind of things is. */
interface Tally {
  total: number;
  done: number;
  created: number;
  updated: number;
  failed: number;
}
type Copy = With<RemoteImport, { steps: Record<string, Tally> }>;
type Instance = With<ApiRemote, { last_import: Copy | null }>;
type Conflict = With<RemoteConflict, {
  project: { id: number; path_with_namespace: string; web_url: string };
  merge_request: { iid: number; web_url: string } | null;
}>;
interface RemoteForm {
  url: string;
  token?: string;
  group?: string;
  name?: string;
  send_mails?: boolean;
  verify_tls?: boolean;
}

const kinds = (): [string, string][] => [["users", t("Users")], ["groups", t("Groups")], ["projects", t("Projects")], ["issues", t("Issues")], ["merge_requests", t("Merge requests")], ["boards", t("Issue boards")], ["releases", t("Releases")]];
const states = (): Record<string, [kind: string, label: string]> => ({ running: ["info", t("Running")], success: ["success", t("Finished")], failed: ["danger", t("Failed")], stopped: ["neutral", t("Stopped")] });

function Step({ name, step, running }: { name: string; step: Tally; running: boolean }) {
  const pct = step.total ? Math.min(100, Math.floor((step.done * 100) / step.total)) : running ? 0 : 100;
  return (
    <li>
      <div className="remote-step"><strong>{name}</strong><span className="muted">{step.done} / {Math.max(step.total, step.done)}</span></div>
      <div className="progress"><div role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={name}><span style={{ width: `${pct}%` }} /></div></div>
      <p className="muted">
        {[step.created > 0 && t("{n} created", { n: step.created }), step.updated > 0 && t("{n} already here", { n: step.updated }), step.failed > 0 && t("{n} failed", { n: step.failed })].filter(Boolean).join(" · ")}
      </p>
    </li>
  );
}

function Import({ of: i }: { of: Copy }) {
  const running = i.status === "running";
  const what = Object.fromEntries(kinds())[i.current] || i.current;
  const steps = kinds().filter(([k]) => i.steps[k]?.total > 0 || i.steps[k]?.done > 0);
  return (
    <>
      {i.status === "failed" && <Alert kind="danger">{i.error}</Alert>}
      {running && <p className="muted" aria-live="polite">{i.current ? t("In progress: {what}", { what }) : t("The import begins…")}</p>}
      {steps.length > 0 && <ul className="remote-steps">{steps.map(([k, name]) => <Step key={k} name={name} step={i.steps[k]} running={running} />)}</ul>}
      {i.problems.length > 0 && (
        <details>
          <summary>{tn(i.problems.length, "{n} thing to know", "{n} things to know")}</summary>
          <ul className="remote-problems">{i.problems.map((p, n) => <li key={n}>{p}</li>)}</ul>
        </details>
      )}
    </>
  );
}

const Side = ({ name, side, recent }: { name: string; side: RemoteSide; recent: boolean }) => (
  <div>
    <p><strong>{name}</strong> {recent && <Badge kind="info">{t("The most recent")}</Badge>}</p>
    <p className="muted">{tn(side.commits, "{n} commit of its own", "{n} commits of its own")} · <code>{side.sha.slice(0, 8)}</code></p>
    {side.title && <p>{side.title}</p>}
    {side.author_name && <p className="muted">{side.author_name} · <Time at={side.committed_date} /></p>}
  </div>
);

function Conflicts({ remote, reload }: { remote: Instance; reload: () => void }) {
  const list = useApi<Conflict[]>(`${base}/${remote.id}/conflicts`);
  const resolve = (x: Conflict, resolution: "merge_request" | "here" | "there") => async () => {
    const answer = await api.post(`${base}/${remote.id}/conflicts/${x.id}`, { resolution });
    list.reload();
    reload();
    return answer;
  };
  if (!list.data?.length) return null;
  return (
    <section className="remote-conflicts">
      <h3>{t("Conflicts to resolve")}</h3>
      <p className="muted">{t("These branches were changed on both sides. Nothing is overwritten until you decide.")}</p>
      <ul>
        {list.data.map((x) => (
          <li key={x.id}>
            <p>
              <Link to={`/${x.project.path_with_namespace}`}>{x.project.path_with_namespace}</Link> <code>{x.name}</code>
              {x.kind !== "branch" && <> <Badge>{x.kind === "wiki" ? t("Wiki") : t("Tag")}</Badge></>}
            </p>
            <div className="remote-sides">
              <Side name={t("Here")} side={x.here} recent={x.most_recent === "here"} />
              <Side name={remote.name} side={x.there} recent={x.most_recent === "there"} />
            </div>
            <div className="actions">
              {x.merge_request
                ? <Button small kind="confirm" icon={FiGitMerge} to={`/${x.project.path_with_namespace}/-/merge_requests/${x.merge_request.iid}`}>{t("See the merge request !{iid}", { iid: x.merge_request.iid })}</Button>
                : x.kind === "branch" && <Action small kind="confirm" icon={FiGitMerge} done={t("Merge request successfully opened")} run={resolve(x, "merge_request")}>{t("Open a merge request")}</Action>}
              <Action small confirm={t("The version of {remote} replaces {name}: the commits which are only here leave the branch.", { remote: remote.name, name: x.name })} done={t("Version successfully replaced")} run={resolve(x, "there")}>{t("Take the version of the other instance")}</Action>
              <Action small confirm={t("{name} stays as it is here. You are asked again if it changes on {remote}.", { remote: remote.name, name: x.name })} done={t("Version successfully kept")} run={resolve(x, "here")}>{t("Keep the version from here")}</Action>
            </div>
          </li>
        ))}
      </ul>
    </section>
  );
}

function Remote({ of: r, reload, onEdit }: { of: Instance; reload: () => void; onEdit: (remote: Instance) => void }) {
  const last = r.last_import;
  const running = last?.status === "running";
  const [kind, label] = (last && states()[last.status]) || [];
  return (
    <Card title={r.name} sub={<><a href={r.url} target="_blank" rel="noreferrer">{r.url}</a>{r.group && <> · {t("Group")} <code>{r.group}</code></>}</>}
      actions={
        <>
          {running
            ? <Action small confirm={t("What was already copied stays. The next import goes on from there.")} done={t("Import successfully stopped")} run={async () => { await api.post(`${base}/${r.id}/stop`); reload(); }}>{t("Stop")}</Action>
            : <Action small kind="confirm" icon={FiDownloadCloud} done={t("Import successfully started")} run={async () => { await api.post(`${base}/${r.id}/import`); reload(); }}>{last ? t("Synchronize again") : t("Synchronize")}</Action>}
          <Button small disabled={running} onClick={() => onEdit(r)}>{t("Edit")}</Button>
          <Action small disabled={running} confirm={t("{name} and its token are forgotten. The projects which were copied stay.", { name: r.name })} done={t("Instance successfully removed")} run={async () => { await api.del(`${base}/${r.id}`); reload(); }}>{t("Remove")}</Action>
        </>
      }>
      <div className="remote">
        {last ? (
          <>
            <p><Badge kind={kind}>{label}</Badge> <span className="muted"><Time at={last.finished_at || last.created_at} /></span></p>
            <Import of={last} />
          </>
        ) : <p className="muted">{t("Nothing was copied yet.")}</p>}
        {!running && r.conflicts > 0 && <Conflicts remote={r} reload={reload} />}
      </div>
    </Card>
  );
}

export function Remotes() {
  usePage([t("Synchronization"), t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [t("Synchronization")]] });
  const [poll, setPoll] = useState(0);
  const list = useApi<Instance[]>(base, undefined, { poll });
  const [editing, setEditing] = useState<Partial<Instance> | null>(null);
  const running = !!list.data?.some((r) => r.last_import?.status === "running");
  useEffect(() => setPoll(running ? 1000 : 0), [running]);
  // Tells how an import which was followed here ends.
  const was = useRef<Record<number, Copy["status"] | undefined>>({});
  useEffect(() => {
    for (const r of list.data || []) {
      const status = r.last_import?.status;
      if (was.current[r.id] === "running" && status === "success") toast.ok(t("{name} successfully synchronized", { name: r.name }));
      was.current[r.id] = status;
    }
  }, [list.data]);
  const old = editing?.id;
  const save = async ({ token, ...form }: RemoteForm) => {
    const body = { ...form, ...(token && { token }) };
    await (old ? api.put(`${base}/${old}`, body) : api.post(base, body));
    setEditing(null);
    list.reload();
  };
  const add = <Button kind="confirm" icon={FiPlus} onClick={() => setEditing({ verify_tls: true, send_mails: true })}>{t("Add an instance")}</Button>;
  return (
    <>
      <PageHead title={t("Synchronization")} sub={t("Copy the groups, the projects, the issues and the accounts of other GitLab or gitness instances, then bring their changes as often as you want.")}>{!!list.data?.length && add}</PageHead>
      <Loaded from={list} empty={<Empty title={t("No instance yet")} action={add}>{t("Add the address of a GitLab or a gitness and an access token.")}</Empty>}>
        {(all) => <div className="remotes">{all.map((r) => <Remote key={r.id} of={r} reload={list.reload} onEdit={setEditing} />)}</div>}
      </Loaded>
      {editing && (
        <Modal title={old ? editing.name! : t("Add an instance")} onClose={() => setEditing(null)}>
          <Form submit={old ? t("Save changes") : t("Add")} done={old ? t("Changes successfully saved") : t("Instance successfully added")} onCancel={() => setEditing(null)} onSubmit={save}
            values={{ url: editing.url, name: editing.name, group: editing.group, verify_tls: editing.verify_tls, send_mails: editing.send_mails }}
            fields={(form) => [
              { name: "url", label: t("Address"), type: "url", required: true, autoFocus: true, placeholder: "https://gitlab.example.com" },
              { name: "token", label: t("Access token"), type: "password", required: !old || form.url !== editing.url, autoComplete: "off",
                hint: old && form.url === editing.url ? t("It's a secret, so it isn't shown. Leave it empty to keep it.") : t("A personal access token with the scopes read_api and read_repository. An administrator's one also gives the accounts and all the projects.") },
              { name: "group", label: t("Group"), placeholder: "acme/tools", hint: t("Only this group, with its subgroups. Leave it empty for everything the token sees.") },
              { name: "name", label: t("Name"), hint: t("Its address by default.") },
              { name: "send_mails", label: t("Send the new accounts a link to choose their password"), type: "checkbox" },
              { name: "verify_tls", label: t("Check the certificate"), type: "checkbox" },
            ]} />
        </Modal>
      )}
    </>
  );
}
