import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { t, tn } from "../i18n";
import { MAINTAINER, OWNER } from "../lib/access";
import { api, enc } from "../lib/api";
import { usePage } from "../lib/page";
import type { Crumb } from "../lib/page";
import { useApi, usePaged } from "../lib/useApi";
import type { GroupPage, ProjectPage } from "../routes";
import type { AccessLevel, Conversion, DeployKey, Group, Namespace, Project, ProtectedBranch, ProtectedTag, Webhook } from "../types";
import { AiDev } from "../ui/ai-switch";
import { Alert, Avatar, Badge, Card, Empty, Failure, Loaded, PageHead, Pager, Time } from "../ui/bits";
import { Action, Button, Modal, PickFile } from "../ui/controls";
import { BumpRules } from "../ui/bump-rules";
import { MirrorRules } from "../ui/mirror-rules";
import { Form, repositoryOptions, visibilityOptions } from "../ui/form";
import { ScionStorage } from "../ui/scion-storage";
import { RefPicker } from "../ui/pickers";
import { Tokens } from "../ui/tokens";
import { attempt, toast } from "../ui/toast";

export const Denied = () => <Failure error={{ status: 403, message: t("Only the maintainers can see this page.") }} />;
const crumbs = (title: string): Crumb[] => [[t("Settings")], [title]];

const MAX_LOGO = 200 << 10;

/** The logo of a project or of a group. */
function Logo({ of, label, scope, reload }: { of: Project | Group; label: string; scope: string; reload: () => void }) {
  const save = async (avatar: File | "") => {
    const form = new FormData();
    form.append("avatar", avatar);
    await api.put(scope, form);
    reload();
  };
  const send = (file: File) => attempt(async () => {
    if (file.size > MAX_LOGO) throw new Error(t("This picture is too big: 200 KiB at most."));
    await save(file);
  }, t("Changes successfully saved"));
  return (
    <div className="logo-field">
      <Avatar of={of} square size={64} />
      <div className="grow">
        <div className="row-title">{label}</div>
        <p className="muted">{t("192 × 192 pixels is the best size, and 200 KiB the largest. A WebP picture is saved as PNG.")}</p>
        <div className="actions">
          <PickFile accept=".png,.jpg,.jpeg,.gif,.webp,.bmp,.ico" label={label} onPick={send} />
          {of.avatar_url && <Action small done={t("Changes successfully saved")} title={t("Remove the logo")} confirm={t("The first letter of the name takes its place.")} confirmLabel={t("Remove")} run={() => save("")}>{t("Remove")}</Action>}
        </div>
      </div>
    </div>
  );
}

interface DangerousProps {
  title: string;
  children: ReactNode;
  name: string;
  submit: string;
  onSubmit: () => Promise<void>;
}
/** Asks for the name before what can't be undone. */
function Dangerous({ title, children, name, submit, onSubmit }: DangerousProps) {
  const [open, setOpen] = useState(false);
  return (
    <div className="danger-line">
      <div><strong>{title}</strong><p className="muted">{children}</p></div>
      <Button kind="danger" onClick={() => setOpen(true)}>{submit}</Button>
      {open && (
        <Modal title={title} onClose={() => setOpen(false)}>
          <p>{children}</p>
          <Form<{ name: string }> danger submit={submit} onCancel={() => setOpen(false)} fields={[{ name: "name", label: t("Type {name} to confirm", { name }), required: true, autoFocus: true, autoComplete: "off" }]}
            onSubmit={async (form) => {
              if (form.name !== name) throw new Error(t("It isn't the same name."));
              await onSubmit();
            }} />
        </Modal>
      )}
    </div>
  );
}

/** Git or scion, and the conversion from one to the other: a task of the server, which locks the repository. */
function RepositoryType({ project, scope, reloadProject }: Pick<ProjectPage, "project" | "scope" | "reloadProject">) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [running, setRunning] = useState(!!project.repository_converting);
  const { data: c, setData, error } = useApi<Conversion>(`${scope}/conversion`, undefined, { poll: running && 2000 });
  const status = c?.status;
  const was = useRef(status);
  useEffect(() => {
    if (!status) return;
    if (was.current === "running" && status !== "running") {
      if (status === "success") toast.ok(t("Repository successfully converted"));
      reloadProject();
    }
    was.current = status;
    setRunning(status === "running");
  }, [status, reloadProject]);
  if (error) return <Failure error={error} />;
  if (!c) return null;
  const scion = c.target === "scion";
  const names = { git: "Git", scion: "Scion" };
  const start = async () => {
    setBusy(true);
    await attempt(async () => setData(await api.post<Conversion>(`${scope}/conversion`, { repository_type: c.target })), t("Conversion successfully started"));
    setBusy(false);
    setAsking(false);
  };
  const frozen = c.read_only_branches;
  const risks: (string | false)[] = scion ? [
    t("Git still clones, fetches and pushes. But only a scion client, such as the gitness CLI, corrects a change without losing its history, and lets the server do the rebase."),
    frozen.length > 0 && t("These branches have a name that scion doesn't have, and can only be read: {names}. Rename them before.", { names: frozen.slice(0, 10).join(", ") + (frozen.length > 10 ? "…" : "") }),
  ] : [
    t("The scion clients stop working on this project: the contributors must clone it again with git, and what they haven't sent yet must be sent before."),
    t("The identity of the changes, their revisions and the history of the branches in scion are lost. Converting the project back doesn't bring them back."),
    c.waiting_changes > 0 && tn(c.waiting_changes, "{n} change which is on no branch gets its own.", "{n} changes which are on no branch get their own."),
  ];
  return (
    <div className="field">
      <strong>{t("Repository type")}</strong>
      <div className="danger-line">
        <div><Badge kind="info">{names[c.repository_type]}</Badge><p className="muted">{running ? t("The conversion to {type} is running. The repository is read-only until the end.", { type: names[c.target] }) : repositoryOptions().find(([k]) => k === c.repository_type)![2]}</p></div>
        <Button busy={running} disabled={!!c.blocked || project.archived} onClick={() => setAsking(true)}>{scion ? t("Convert to Scion") : t("Convert to Git")}</Button>
      </div>
      {running && c.total > 0 && <div className="progress"><div role="progressbar" aria-valuenow={c.done} aria-valuemin={0} aria-valuemax={c.total} aria-label={t("Repository type")}><span style={{ width: `${(100 * c.done) / c.total}%` }} /></div></div>}
      {c.blocked && <Alert kind="warning">{c.blocked}</Alert>}
      {status === "failed" && <Alert kind="danger">{t("The conversion to {type} failed: {error}", { type: names[c.target], error: c.error! })}</Alert>}
      {asking && (
        <Modal title={scion ? t("Convert to Scion") : t("Convert to Git")} onClose={() => setAsking(false)}
          footer={<><Button onClick={() => setAsking(false)}>{t("Cancel")}</Button><Button kind="danger" busy={busy} onClick={start}>{scion ? t("Convert to Scion") : t("Convert to Git")}</Button></>}>
          <Alert kind="warning">{t("This is risky for the contributors of the project: warn them first.")}</Alert>
          <ul>
            {risks.filter((x): x is string => !!x).map((x) => <li key={x}>{x}</li>)}
            <li>{t("Nobody can change the branches nor the tags during the conversion, which may take several minutes for a long history.")}</li>
          </ul>
          <p>{t("The commits, the issues, the merge requests, the comments and the pipelines stay.")}</p>
        </Modal>
      )}
    </div>
  );
}

type Feature = "issues" | "repository" | "merge_requests" | "builds" | "releases" | "environments" | "wiki" | "snippets" | "pages";
const features = (): [Feature, string][] => [
  ["issues", t("Issues")], ["repository", t("Repository")], ["merge_requests", t("Merge requests")], ["builds", t("CI/CD")], ["releases", t("Releases")], ["environments", t("Environments")], ["wiki", t("Wiki")], ["snippets", t("Snippets")], ["pages", "Pages"],
];

/** The topics are typed as a text. */
interface ProjectForm extends Partial<Pick<Project, "name" | "description" | "default_branch" | "path">> {
  topics?: string;
}

export function General({ project, scope, name, level, reloadProject }: ProjectPage) {
  usePage([t("General settings"), name], { crumbs: crumbs(t("General")) });
  const navigate = useNavigate();
  const spaces = useApi<Namespace[]>(level >= OWNER && "/namespaces", { per_page: 100 }).data || [];
  if (level < MAINTAINER) return <Denied />;
  const save = async ({ topics, ...form }: ProjectForm) => {
    const p = await api.put<Project>(scope, { ...form, ...(topics !== undefined && { topics: topics.split(",").map((x) => x.trim()).filter(Boolean) }) });
    toast.ok(t("Changes successfully saved"));
    if (p.path_with_namespace !== name) navigate(`/${p.path_with_namespace}/edit`);
    else reloadProject();
  };
  const access: [string, string][] = [["enabled", t("Everyone with access")], ["private", t("Only project members")], ["disabled", t("Disabled")]];
  const anyone: typeof access = [["public", t("Everyone, even without an account")]];
  return (
    <>
      <PageHead title={t("General settings")} />
      <Card title={t("Naming, logo, description, topics")}>
        <Logo of={project} label={t("Project logo")} scope={scope} reload={reloadProject} />
        <Form onSubmit={save} values={{ name: project.name, description: project.description || "", topics: (project.topics || []).join(", "), default_branch: project.default_branch }}
          fields={[{ name: "name", label: t("Project name"), required: true }, { name: "description", label: t("Project description"), type: "textarea", rows: 3, hint: t("Markdown is supported.") }, { name: "topics", label: t("Topics"), hint: t("Separated by commas.") }]} />
      </Card>
      <Card title={t("Visibility, project features, permissions")}>
        <Form onSubmit={save} values={Object.fromEntries([["visibility", project.visibility], ["lfs_enabled", project.lfs_enabled], ["request_access_enabled", project.request_access_enabled], ...features().map(([k]) => [`${k}_access_level`, project[`${k}_access_level` as const]])])}
          fields={[
            { name: "visibility", label: t("Project visibility"), type: "radio", options: visibilityOptions() },
            level >= OWNER && { name: "repository_type", render: () => <RepositoryType project={project} scope={scope} reloadProject={reloadProject} /> },
            ...features().map(([k, label]) => ({ name: `${k}_access_level`, label, type: "select", options: k === "pages" ? anyone.concat(access) : access })),
            { name: "lfs_enabled", label: t("Git Large File Storage (LFS)"), type: "checkbox" },
            { name: "request_access_enabled", label: t("Users can request access"), type: "checkbox" },
          ]} />
      </Card>
      {level >= OWNER && <AiDev scope={scope} />}
      {level >= OWNER && project.repository_type === "scion" && <ScionStorage project scope={scope} reload={reloadProject} />}
      {level >= OWNER && (
        <Card title={t("Advanced")}>
          <Form submit={t("Change path")} onSubmit={save} values={{ path: project.path }} fields={[{ name: "path", label: t("Change path"), required: true, hint: t("The addresses of the project change: update the remotes of the clones.") }]} />
          <hr />
          <Form<{ namespace: string }> submit={t("Transfer project")} onSubmit={async (form) => navigate(`/${(await api.put<Project>(`${scope}/transfer`, { namespace: Number(form.namespace) })).path_with_namespace}/edit`)}
            fields={[{ name: "namespace", label: t("Transfer project"), type: "select", required: true, options: [["", t("Select a namespace")], ...spaces.filter((n) => n.id !== project.namespace.id).map((n): [number, string] => [n.id, n.full_path])] }]} />
          <hr />
          <div className="danger-line">
            <div><strong>{project.archived ? t("Unarchive project") : t("Archive project")}</strong><p className="muted">{project.archived ? t("The project can be changed again.") : t("The project becomes read-only, and leaves the lists.")}</p></div>
            <Action confirm={project.archived ? t("The project can be changed again.") : t("The project becomes read-only, and leaves the lists.")} run={async () => { await api.post(`${scope}/${project.archived ? "unarchive" : "archive"}`); reloadProject(); }}>{project.archived ? t("Unarchive") : t("Archive")}</Action>
          </div>
          <Dangerous title={t("Delete project")} submit={t("Delete project")} name={name} onSubmit={async () => { await api.del(scope); toast.ok(t("The project is being deleted")); navigate("/dashboard/projects"); }}>{t("The repository, the issues, the merge requests and the pipelines are deleted. This can't be undone.")}</Dangerous>
        </Card>
      )}
    </>
  );
}

export function MergeRequests({ project, scope, name, level, reloadProject }: ProjectPage) {
  usePage([t("Merge requests"), t("Settings"), name], { crumbs: crumbs(t("Merge requests")) });
  if (level < MAINTAINER) return <Denied />;
  const keys: (keyof Project)[] = ["merge_method", "squash_option", "remove_source_branch_after_merge", "only_allow_merge_if_pipeline_succeeds", "only_allow_merge_if_all_discussions_are_resolved", "merge_commit_template", "squash_commit_template"];
  return (
    <>
      <PageHead title={t("Merge requests")} />
      <Card>
        <Form values={Object.fromEntries(keys.map((k) => [k, project[k]]))} onSubmit={async (form) => { await api.put(scope, form); toast.ok(t("Changes successfully saved")); reloadProject(); }}
          fields={[
            { name: "merge_method", label: t("Merge method"), type: "radio", options: [["merge", t("Merge commit"), t("Every merge creates a merge commit.")], ["rebase_merge", t("Merge commit with semi-linear history"), t("A merge commit, only when the source branch is up to date.")], ["ff", t("Fast-forward merge"), t("No merge commit: the history stays linear.")]] },
            { name: "squash_option", label: t("Squash commits when merging"), type: "radio", options: [["never", t("Do not allow")], ["default_off", t("Allow")], ["default_on", t("Encourage")], ["always", t("Require")]] },
            { name: "remove_source_branch_after_merge", label: t("Enable \"Delete source branch\" option by default"), type: "checkbox" },
            { name: "only_allow_merge_if_pipeline_succeeds", label: t("Pipelines must succeed"), type: "checkbox" },
            { name: "only_allow_merge_if_all_discussions_are_resolved", label: t("All threads must be resolved"), type: "checkbox" },
            { name: "merge_commit_template", label: t("Merge commit message template"), type: "textarea", placeholder: "Merge branch '%{source_branch}' into '%{target_branch}'\n\n%{title}" },
            { name: "squash_commit_template", label: t("Squash commit message template"), type: "textarea", placeholder: "%{title}" },
          ]} />
      </Card>
    </>
  );
}

const whoOptions = (): [number, string][] => [[40, t("Maintainers")], [30, t("Developers + Maintainers")], [0, t("No one")]];
const allowed = (rules?: AccessLevel[]) => (rules || []).map((r) => r.access_level_description).join(", ") || t("No one");

/** A branch has the two first lists, a tag the last one. */
type ProtectedRef = Pick<ProtectedBranch, "name"> & Partial<Pick<ProtectedBranch, "allow_force_push" | "merge_access_levels" | "push_access_levels"> & Pick<ProtectedTag, "create_access_levels">>;

interface ProtectForm {
  name?: string;
  merge_access_level?: number;
  push_access_level?: number;
  create_access_level?: number;
  allow_force_push?: boolean;
}

function Protected({ project, scope, kind }: Pick<ProjectPage, "project" | "scope"> & { kind: "branches" | "tags" }) {
  const branches = kind === "branches";
  const path = `${scope}/protected_${kind}`;
  const list = usePaged<ProtectedRef[]>(path, { per_page: 100 });
  const [adding, setAdding] = useState(false);
  const [picked, setPicked] = useState("");
  const add = async ({ name, ...form }: ProtectForm) => {
    await api.post(path, { name: name || picked, ...Object.fromEntries(Object.entries(form).map(([k, v]) => [k, typeof v === "boolean" ? v : Number(v)])) });
    setAdding(false);
    setPicked("");
    list.reload();
  };
  return (
    <Card title={branches ? t("Protected branches") : t("Protected tags")} sub={branches ? t("They can't be deleted, and only the chosen people can push to them.") : t("Only the chosen people can create, change or delete them.")} flush actions={<Button small onClick={() => setAdding(!adding)}>{branches ? t("Add protected branch") : t("Add protected tag")}</Button>}>
      {adding && (
        <div className="card-body">
          <Form submit={t("Protect")} done={branches ? t("Branch successfully protected") : t("Tag successfully protected")} onCancel={() => setAdding(false)} onSubmit={add} values={branches ? { merge_access_level: 40, push_access_level: 40, allow_force_push: false } : { create_access_level: 40 }}
            fields={[
              { name: "name", label: branches ? t("Branch") : t("Tag"), placeholder: picked || (branches ? "release/*" : "v*"), hint: t("A name, or a pattern with *."), required: !picked },
              ...(branches ? [{ name: "merge_access_level", label: t("Allowed to merge"), type: "select", options: whoOptions() }, { name: "push_access_level", label: t("Allowed to push and merge"), type: "select", options: whoOptions() }, { name: "allow_force_push", label: t("Allowed to force push"), type: "checkbox" }]
                : [{ name: "create_access_level", label: t("Allowed to create"), type: "select", options: whoOptions() }]),
            ]}>
            {branches && <div className="field"><span className="legend">{t("Or pick a branch")}</span><RefPicker project={project} value={picked || t("Select a branch")} tags={false} onPick={setPicked} /></div>}
          </Form>
        </div>
      )}
      <Loaded from={list} lines={2} empty={<p className="muted pad">{branches ? t("No protected branch.") : t("No protected tag.")}</p>}>
        {(rows) => (
          <div className="table-scroll"><table className="table">
            <thead><tr><th>{branches ? t("Branch") : t("Tag")}</th>{branches ? <><th>{t("Allowed to merge")}</th><th>{t("Allowed to push and merge")}</th><th>{t("Allowed to force push")}</th></> : <th>{t("Allowed to create")}</th>}<th /></tr></thead>
            <tbody>
              {rows.map((b) => (
                <tr key={b.name}>
                  <td className="mono">{b.name} {branches && b.name === project.default_branch && <Badge kind="info">{t("default")}</Badge>}</td>
                  {branches ? <><td>{allowed(b.merge_access_levels)}</td><td>{allowed(b.push_access_levels)}</td><td><input type="checkbox" checked={b.allow_force_push} aria-label={t("Allowed to force push to {name}", { name: b.name })} onChange={async (e) => { await attempt(() => api.patch(`${path}/${enc(b.name)}`, { allow_force_push: e.target.checked })); list.reload(); }} /></td></> : <td>{allowed(b.create_access_levels)}</td>}
                  <td><Action small done={t("Protection successfully removed")} confirm={t("{name} isn't protected anymore.", { name: b.name })} run={async () => { await api.del(`${path}/${enc(b.name)}`); list.reload(); }}>{t("Unprotect")}</Action></td>
                </tr>
              ))}
            </tbody>
          </table></div>
        )}
      </Loaded>
    </Card>
  );
}

function DeployKeys({ scope }: { scope: string }) {
  const list = usePaged<DeployKey[]>(`${scope}/deploy_keys`, { per_page: 100 });
  const [adding, setAdding] = useState(false);
  return (
    <Card title={t("Deploy keys")} sub={t("An SSH key which reads this repository, or also writes to it, without any account.")} flush actions={<Button small onClick={() => setAdding(!adding)}>{t("Add new key")}</Button>}>
      {adding && <div className="card-body"><Form submit={t("Add key")} onCancel={() => setAdding(false)} onSubmit={async (form) => { await api.post(`${scope}/deploy_keys`, form); setAdding(false); list.reload(); }}
        fields={[{ name: "title", label: t("Title"), required: true, autoFocus: true }, { name: "key", label: t("Key"), type: "textarea", required: true, className: "mono", placeholder: "ssh-ed25519 …" }, { name: "can_push", label: t("Grant write permissions to this key"), type: "checkbox" }, { name: "expires_at", label: t("Expiration date (optional)"), type: "date" }]} /></div>}
      <Loaded from={list} lines={2} empty={<p className="muted pad">{t("No deploy key.")}</p>}>
        {(rows) => <ul className="rows">{rows.map((k) => <li className="row" key={k.id}><div className="grow"><strong>{k.title}</strong> {k.can_push && <Badge kind="warning">{t("Write access")}</Badge>}<p className="muted mono ellipsis">{k.fingerprint_sha256 || k.key}</p></div><span className="muted desktop-only"><Time at={k.created_at} /></span><Action small confirm={t("What uses this key loses its access.")} done={t("Key successfully deleted")} run={async () => { await api.del(`${scope}/deploy_keys/${k.id}`); list.reload(); }}>{t("Remove")}</Action></li>)}</ul>}
      </Loaded>
    </Card>
  );
}

export function Repository({ project, scope, name, level, reloadProject }: ProjectPage) {
  usePage([t("Repository settings"), name], { crumbs: crumbs(t("Repository")) });
  const [branch, setBranch] = useState(project.default_branch);
  if (level < MAINTAINER) return <Denied />;
  return (
    <>
      <PageHead title={t("Repository settings")} />
      {!project.empty_repo && <Card title={t("Default branch")} sub={t("The branch shown first, and the target of the merge requests.")}><div className="toolbar"><RefPicker project={project} value={branch} tags={false} onPick={setBranch} /><Action kind="confirm" done={t("Changes successfully saved")} run={async () => { await api.put(scope, { default_branch: branch }); reloadProject(); }}>{t("Save changes")}</Action></div></Card>}
      <Protected project={project} scope={scope} kind="branches" />
      <Protected project={project} scope={scope} kind="tags" />
      <BumpRules project={project} scope={scope} />
      <MirrorRules project={project} scope={scope} />
      <DeployKeys scope={scope} />
    </>
  );
}

type HookEvent = Extract<keyof Webhook, `${string}_events`>;
const events = (): [HookEvent, string][] => [
  ["push_events", t("Push events")], ["tag_push_events", t("Tag push events")], ["note_events", t("Comments")], ["issues_events", t("Issue events")], ["confidential_issues_events", t("Confidential issue events")], ["merge_requests_events", t("Merge request events")],
  ["job_events", t("Job events")], ["pipeline_events", t("Pipeline events")], ["deployment_events", t("Deployment events")], ["releases_events", t("Release events")], ["wiki_page_events", t("Wiki page events")],
];

interface WebhookForm {
  url: string;
  name: string;
  token?: string;
  triggers: HookEvent[];
  push_events_branch_filter: string;
  enable_ssl_verification?: boolean;
}

export function Webhooks({ scope, name, level }: ProjectPage) {
  usePage([t("Webhooks"), name], { crumbs: crumbs(t("Webhooks")) });
  const list = usePaged<Webhook[]>(level >= MAINTAINER && `${scope}/hooks`);
  const [editing, setEditing] = useState<Partial<Webhook> | null>(null);
  if (level < MAINTAINER) return <Denied />;
  const save = async ({ triggers, token, ...form }: WebhookForm) => {
    const body = { ...form, ...(token && { token }), ...Object.fromEntries(events().map(([k]) => [k, triggers.includes(k)])) };
    await (editing!.id ? api.put(`${scope}/hooks/${editing!.id}`, body) : api.post(`${scope}/hooks`, body));
    setEditing(null);
    list.reload();
  };
  return (
    <>
      <PageHead title={t("Webhooks")} sub={t("A webhook sends what happens in the project to an address.")}><Button kind="confirm" onClick={() => setEditing({ push_events: true, enable_ssl_verification: true })}>{t("Add new webhook")}</Button></PageHead>
      <Loaded from={list} empty={<Empty title={t("No webhook yet")} />}>
        {(rows) => (
          <ul className="rows">
            {rows.map((h) => (
              <li className="row" key={h.id}>
                <div className="grow"><div className="row-title"><strong className="mono ellipsis">{h.name || h.url}</strong>{h.alert_status && h.alert_status !== "executable" && <Badge kind="danger">{t("Disabled after failures")}</Badge>}</div>{h.name && <p className="muted mono">{h.url}</p>}<div className="badges">{events().filter(([k]) => h[k]).map(([k, l]) => <Badge key={k}>{l}</Badge>)}{!h.enable_ssl_verification && <Badge kind="warning">{t("SSL verification off")}</Badge>}</div></div>
                <div className="actions"><Action small done={t("The webhook was called")} run={() => api.post(`${scope}/hooks/${h.id}/test/push_events`)}>{t("Test")}</Action><Button small onClick={() => setEditing(h)}>{t("Edit")}</Button><Action small confirm={t("The address isn't called anymore.")} done={t("Webhook successfully deleted")} run={async () => { await api.del(`${scope}/hooks/${h.id}`); list.reload(); }}>{t("Delete")}</Action></div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {editing && (
        <Modal wide title={editing.id ? t("Edit webhook") : t("Add new webhook")} onClose={() => setEditing(null)}>
          <Form submit={editing.id ? t("Save changes") : t("Add webhook")} onCancel={() => setEditing(null)} onSubmit={save}
            values={{ url: editing.url || "", name: editing.name || "", enable_ssl_verification: editing.enable_ssl_verification, push_events_branch_filter: editing.push_events_branch_filter || "", triggers: events().map(([k]) => k).filter((k) => editing[k]) }}
            fields={[
              { name: "url", label: t("URL"), type: "url", required: true, autoFocus: true, placeholder: "https://example.com/hook" },
              { name: "name", label: t("Name (optional)") },
              { name: "token", label: t("Secret token"), type: "password", autoComplete: "new-password", hint: editing.id ? t("Leave blank to keep the stored one.") : t("Sent in the X-Gitlab-Token header.") },
              { name: "triggers", label: t("Trigger"), type: "check-list", options: events() },
              { name: "push_events_branch_filter", label: t("Branches of the push events"), placeholder: "main, release/*", hint: t("Leave blank for all of them.") },
              { name: "enable_ssl_verification", label: t("Enable SSL verification"), type: "checkbox" },
            ]} />
        </Modal>
      )}
    </>
  );
}

/** The tokens of a project or of a group. */
export function AccessTokens({ scope, name, level }: Pick<ProjectPage, "scope" | "name" | "level">) {
  usePage([t("Access tokens"), name], { crumbs: crumbs(t("Access tokens")) });
  if (level < MAINTAINER) return <Denied />;
  return <><PageHead title={t("Access tokens")} sub={t("They give a script its own access, which doesn't depend on anyone's account.")} /><Tokens path={`${scope}/access_tokens`} level={level} /></>;
}

export function GroupGeneral({ group, scope, name, level, reloadGroup }: GroupPage) {
  usePage([t("General settings"), name], { crumbs: crumbs(t("General")) });
  const navigate = useNavigate();
  if (level < OWNER) return <Denied />;
  const save = async (form: object) => {
    const g = await api.put<Group>(scope, form);
    toast.ok(t("Changes successfully saved"));
    if (g.full_path !== name) navigate(`/groups/${g.full_path}/-/edit`);
    else reloadGroup();
  };
  return (
    <>
      <PageHead title={t("General settings")} />
      <Card title={t("Naming, logo, visibility")}><Logo of={group} label={t("Group logo")} scope={scope} reload={reloadGroup} /><Form onSubmit={save} values={{ name: group.name, description: group.description || "", visibility: group.visibility }} fields={[{ name: "name", label: t("Group name"), required: true }, { name: "description", label: t("Group description"), type: "textarea", rows: 3, hint: t("Markdown is supported.") }, { name: "visibility", label: t("Visibility level"), type: "radio", options: visibilityOptions() }]} /></Card>
      <Card title={t("Permissions and group features")}>
        <Form onSubmit={save} values={{ request_access_enabled: group.request_access_enabled, project_creation_level: group.project_creation_level, subgroup_creation_level: group.subgroup_creation_level }}
          fields={[
            { name: "request_access_enabled", label: t("Users can request access"), type: "checkbox" },
            { name: "project_creation_level", label: t("Roles allowed to create projects"), type: "select", options: [["noone", t("No one")], ["owner", t("Owners")], ["maintainer", t("Maintainers")], ["developer", t("Developers + Maintainers")]] },
            { name: "subgroup_creation_level", label: t("Roles allowed to create subgroups"), type: "select", options: [["owner", t("Owners")], ["maintainer", t("Maintainers")]] },
          ]} />
      </Card>
      <AiDev scope={scope} group />
      <ScionStorage scope={scope} />
      <Card title={t("Advanced")}>
        <Alert kind="warning">{t("The addresses of every project of the group change with its URL.")}</Alert>
        <Form submit={t("Change group URL")} onSubmit={save} values={{ path: group.path }} fields={[{ name: "path", label: t("Group URL"), required: true }]} />
        <Dangerous title={t("Delete group")} submit={t("Delete group")} name={name} onSubmit={async () => { await api.del(scope); toast.ok(t("The group is being deleted")); navigate("/dashboard/groups"); }}>{t("The group is deleted with its subgroups and all their projects. This can't be undone.")}</Dangerous>
      </Card>
    </>
  );
}
