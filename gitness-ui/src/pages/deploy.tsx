import { useState } from "react";
import { FiDownload, FiExternalLink, FiRefreshCw, FiSquare, FiTag } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { api, enc } from "../lib/api";
import { dateTime, encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Commit, Deployment, Environment as EnvironmentData, Milestone, Release as ReleaseData, ReleaseLink, UserSummary, With } from "../types";
import { Avatar, Badge, Card, Empty, Loaded, PageHead, Pager, Time, UserLink } from "../ui/bits";
import { CiBadge } from "../ui/ci";
import { Action, Button, Modal, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import MarkdownEditor from "../ui/MarkdownEditor";
import { FilterBox } from "../ui/pickers";

type ReleaseNotes = With<ReleaseData, {
  assets?: { count: number; links: ReleaseLink[]; sources: { format: string; url: string }[] };
  milestones?: Milestone[];
  commit?: Commit;
  author: UserSummary | null;
}>;

const isWeb = (url?: string | null): url is string => /^https?:\/\//i.test(url || "");
const Open = ({ env }: { env: EnvironmentData }) => isWeb(env.external_url) && <Button small icon={FiExternalLink} href={env.external_url} target="_blank" rel="noopener noreferrer">{t("Open the site")}</Button>;

const State = ({ of: { state } }: { of: EnvironmentData }) => <Badge kind={state === "available" ? "success" : state === "stopping" ? "warning" : "neutral"}>{state === "available" ? t("Active") : state === "stopping" ? t("Stopping") : t("Stopped")}</Badge>;
const Stop = ({ env, scope, reload }: { env: EnvironmentData; scope: string; reload: () => void }) => <Action small icon={FiSquare} confirm={t("The environment {name} is stopped: its on_stop job runs.", { name: env.name })} done={t("Environment successfully stopped")} run={async () => { await api.post(`${scope}/environments/${env.id}/stop`); reload(); }}>{t("Stop")}</Action>;

const tiers = ["production", "staging", "testing", "development", "other"];

interface EditorProps {
  scope: string;
  /** Without an id, a new one. */
  env: Partial<EnvironmentData>;
  onClose: () => void;
  done: () => void;
}

function Editor({ scope, env, onClose, done }: EditorProps) {
  return (
    <Modal title={env.id ? t("Edit environment") : t("New environment")} onClose={onClose}>
      <Form values={{ name: env.name, external_url: env.external_url, tier: env.tier || "other" }} submit={env.id ? t("Save changes") : t("Create environment")} onCancel={onClose}
        onSubmit={async ({ name, ...form }: Partial<Pick<EnvironmentData, "name" | "external_url" | "tier">>) => { await (env.id ? api.put(`${scope}/environments/${env.id}`, form) : api.post(`${scope}/environments`, { name, ...form })); done(); }}
        fields={[!env.id && { name: "name", label: t("Name"), required: true, autoFocus: true, placeholder: "production" }, { name: "external_url", label: t("External URL"), type: "url", placeholder: "https://" }, { name: "tier", label: t("Deployment tier"), type: "select", options: tiers.map((x) => [x, x]) }]} />
    </Modal>
  );
}

export function Environments({ scope, at, name, level }: ProjectPage) {
  usePage([t("Environments"), name], { crumbs: [[t("Environments")]] });
  const [query, setQuery] = useQuery();
  const stopped = query.get("scope") === "stopped";
  const list = usePaged<EnvironmentData[]>(`${scope}/environments`, { states: stopped ? "stopped" : "available,stopping", search: query.get("search") });
  const [editing, setEditing] = useState<Partial<EnvironmentData> | null>(null);
  const done = () => {
    setEditing(null);
    list.reload();
  };
  const can = level >= DEVELOPER;
  const create = can && <Button kind="confirm" onClick={() => setEditing({})}>{t("New environment")}</Button>;
  return (
    <>
      <PageHead title={t("Environments")}>{create}</PageHead>
      <Tabs label={t("State")} items={([["available", t("Active")], ["stopped", t("Stopped")]] satisfies [string, string][]).map(([k, label]) => ({ label, active: stopped === (k === "stopped"), onClick: () => setQuery({ scope: k }) }))} />
      <div className="filters"><FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} /></div>
      <Loaded from={list} empty={<Empty title={t("No environment here")} action={!stopped && create}>{t("An environment is a place where the code is deployed. A job with environment: in the CI/CD configuration file creates it.")}</Empty>}>
        {(rows) => (
          <ul className="rows">
            {rows.map((e) => (
              <li className="row" key={e.id}>
                <div className="grow"><div className="row-title"><Link to={`${at}/environments/${e.id}`}>{e.name}</Link>{e.tier && <Badge kind={e.tier === "production" ? "success" : "neutral"}>{e.tier}</Badge>}{e.state === "stopping" && <State of={e} />}</div>
                  <div className="row-sub muted">{e.last_deployment ? <><span>#{e.last_deployment.iid}</span><span className="mono">{e.last_deployment.ref}</span><Link className="mono" to={`${at}/commit/${e.last_deployment.sha}`}>{e.last_deployment.sha?.slice(0, 8)}</Link><Time at={e.last_deployment.created_at} /></> : <span>{t("Never deployed")}</span>}</div></div>
                <div className="actions"><Open env={e} />{can && <Button small onClick={() => setEditing(e)}>{t("Edit")}</Button>}{can && e.state !== "stopped" && <Stop env={e} scope={scope} reload={list.reload} />}{can && e.state === "stopped" && <Action small confirm={t("The environment is deleted.")} done={t("Environment successfully deleted")} run={async () => { await api.del(`${scope}/environments/${e.id}`); list.reload(); }}>{t("Delete")}</Action>}</div>
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {editing && <Editor scope={scope} env={editing} onClose={() => setEditing(null)} done={done} />}
    </>
  );
}

export function Environment({ scope, at, name, id, level }: ProjectPage) {
  const env = useApi<EnvironmentData>(`${scope}/environments/${id}`, {}, { poll: 20000 });
  usePage([env.data?.name, t("Environments"), name], { crumbs: [[t("Environments"), `${at}/environments`], [env.data?.name || id]] });
  const list = usePaged<Deployment[]>(env.data && `${scope}/deployments`, { environment: env.data?.name, order_by: "created_at", sort: "desc" }, { poll: 20000 });
  return (
    <Loaded from={env}>
      {(e) => (
        <>
          <PageHead title={e.name} sub={<State of={e} />}><Open env={e} />{level >= DEVELOPER && e.state !== "stopped" && <Stop env={e} scope={scope} reload={env.reload} />}</PageHead>
          <Card title={t("Deployment history")} flush>
            <Loaded from={list} empty={<Empty title={t("Never deployed")} />}>
              {(rows) => (
                <ul className="rows">
                  {rows.map((d) => (
                    <li className="row" key={d.id}>
                      <CiBadge status={d.status} />
                      <div className="grow"><div className="row-title">#{d.iid} {d.deployable && <Link to={`${at}/jobs/${d.deployable.id}`}>{d.deployable.name}</Link>}</div><div className="row-sub muted"><Link className="mono" to={`${at}/tree/${encPath(d.ref)}`}>{d.ref}</Link><Link className="mono" to={`${at}/commit/${d.sha}`}>{d.sha.slice(0, 8)}</Link><span className="ellipsis">{d.deployable?.commit?.title}</span><Time at={d.created_at} /></div></div>
                      {d.user && <Avatar of={d.user} title={d.user.name} />}
                      {level >= DEVELOPER && d.deployable && d.status !== "running" && <Action small icon={FiRefreshCw} title={t("Deploy this version again")} aria-label={t("Deploy this version again")} confirm={t("The job which deployed {sha} runs again.", { sha: d.sha.slice(0, 8) })} confirmLabel={t("Deploy")} run={async () => { await api.post(`${scope}/jobs/${d.deployable!.id}/retry`); list.reload(); }} />}
                    </li>
                  ))}
                </ul>
              )}
            </Loaded>
          </Card>
          <Pager page={list.page} />
        </>
      )}
    </Loaded>
  );
}

function ReleaseCard({ release: r, at, name, level }: { release: ReleaseNotes } & Pick<ProjectPage, "at" | "name" | "level">) {
  const [open, setOpen] = useState(false);
  return (
    <article className="card release" id={r.tag_name}>
      <header><div><h2><Link to={`${at}/releases/${encPath(r.tag_name)}`}>{r.name || r.tag_name}</Link></h2><p className="row-sub muted"><Link className="mono" to={`${at}/tags/${encPath(r.tag_name)}`}><FiTag aria-hidden /> {r.tag_name}</Link>{r.commit && <Link className="mono" to={`${at}/commit/${r.commit.id}`}>{r.commit.short_id}</Link>}{r.upcoming_release && <Badge kind="warning">{t("Upcoming release")}</Badge>}<span title={r.released_at ? dateTime(r.released_at) : undefined}>{t("released")} <Time at={r.released_at} /></span>{r.author && <UserLink user={r.author} />}</p></div>{level >= DEVELOPER && <Button small to={`${at}/releases/new?tag_name=${enc(r.tag_name)}&edit=1`}>{t("Edit")}</Button>}</header>
      <div className="card-body">
        {r.description && <Markdown text={r.description} context={{ project: name }} />}
        {r.assets && (
          <details open={open || r.assets.links?.length > 0} onToggle={(e) => setOpen((e.target as HTMLDetailsElement).open)}>
            <summary>{t("Assets")} <span className="count">{(r.assets.links?.length || 0) + (r.assets.sources?.length || 0)}</span></summary>
            <ul className="plain">
              {r.assets.links?.map((l) => <li key={l.id}><a className="icon-line" href={isWeb(l.direct_asset_url || l.url) ? l.direct_asset_url || l.url : undefined} rel="noopener noreferrer"><FiDownload aria-hidden /> {l.name}</a></li>)}
              {r.assets.sources?.map((s) => <li key={s.format}><a className="icon-line" href={s.url}><FiDownload aria-hidden /> {t("Source code")} ({s.format})</a></li>)}
            </ul>
          </details>
        )}
      </div>
    </article>
  );
}

export function Releases({ project, scope, at, name, level }: ProjectPage) {
  usePage([t("Releases"), name], { crumbs: [[t("Releases")]], index: project.visibility === "public" });
  const list = usePaged<ReleaseNotes[]>(`${scope}/releases`);
  const create = level >= DEVELOPER && <Button kind="confirm" to={`${at}/releases/new`}>{t("New release")}</Button>;
  return (
    <>
      <PageHead title={t("Releases")}>{create}</PageHead>
      <Loaded from={list} empty={<Empty title={t("No release yet")} action={create}>{t("A release gives a version of the project with its notes and its files.")}</Empty>}>{(rows) => rows.map((r) => <ReleaseCard key={r.tag_name} release={r} at={at} name={name} level={level} />)}</Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function Release({ project, scope, at, name, rest, level }: ProjectPage) {
  const release = useApi<ReleaseNotes>(`${scope}/releases/${enc(rest)}`);
  usePage([release.data?.name || rest, t("Releases"), name], { crumbs: [[t("Releases"), `${at}/releases`], [rest]], index: project.visibility === "public", description: release.data?.description });
  return <Loaded from={release}>{(r) => <ReleaseCard release={r} at={at} name={name} level={level} />}</Loaded>;
}

const parseLinks = (text: string) => text.split("\n").map((l) => l.trim()).filter(Boolean).map((l) => {
  const at = l.search(/https?:\/\//);
  if (at < 0) throw new Error(t("Each line needs an address: {line}", { line: l }));
  return { name: l.slice(0, at).trim() || l.slice(at).split("/").pop(), url: l.slice(at) };
});

interface ReleaseValues {
  tag_name: string;
  ref: string;
  tag_message?: string;
  links?: string;
  name: string;
  milestones: string[];
}

export function NewRelease({ project, scope, at, name, level }: ProjectPage) {
  const [query] = useSearchParams();
  const tag = query.get("tag_name") || "";
  const editing = query.get("edit") === "1";
  const title = editing ? t("Edit release") : t("New release");
  usePage([title, name], { crumbs: [[t("Releases"), `${at}/releases`], [title]] });
  const navigate = useNavigate();
  const old = useApi<ReleaseNotes>(editing && `${scope}/releases/${enc(tag)}`);
  const milestones = useApi<Milestone[]>(`${scope}/milestones`, { per_page: 100 }).data || [];
  const [text, setText] = useState<string | null>(null);
  if (editing && !old.data) return <Loaded from={old} />;
  const description = text ?? old.data?.description ?? "";
  const save = async ({ tag_name, ref, links, tag_message, ...form }: ReleaseValues) => {
    const body = { ...form, description };
    if (editing) await api.put(`${scope}/releases/${enc(tag)}`, body);
    else await api.post(`${scope}/releases`, { ...body, tag_name, ref, tag_message, assets: { links: parseLinks(links || "") } });
    navigate(`${at}/releases/${encPath(tag_name)}`);
  };
  return (
    <>
      <PageHead title={title}>{editing && level >= MAINTAINER && <Action confirm={t("The release is deleted. Its tag stays.")} done={t("Release successfully deleted")} run={async () => { await api.del(`${scope}/releases/${enc(tag)}`); navigate(`${at}/releases`); }}>{t("Delete")}</Action>}</PageHead>
      <Card>
        <Form submit={editing ? t("Save changes") : t("Create release")} onSubmit={save} onCancel={() => navigate(-1)} values={{ tag_name: tag, name: old.data?.name || "", ref: project.default_branch, milestones: old.data?.milestones?.map((m) => m.title) || [] }}
          fields={[
            { name: "tag_name", label: t("Tag name"), required: true, readOnly: editing, autoFocus: !tag, hint: !editing && t("An existing tag, or the name of the one to create.") },
            !editing && { name: "ref", label: t("Create the tag from"), hint: t("Only used when the tag doesn't exist.") },
            { name: "name", label: t("Release title") },
            milestones.length > 0 && { name: "milestones", label: t("Milestones"), type: "check-list", options: milestones.map((m) => [m.title, m.title]) },
            !editing && { name: "links", label: t("Links"), type: "textarea", rows: 3, placeholder: "linux-amd64 https://example.com/app.tar.gz", hint: t("One file per line: its name, then its address.") },
          ]}>
          <div className="field"><span className="legend">{t("Release notes")}</span><MarkdownEditor value={description} onChange={setText} project={project} label={t("Release notes")} rows={10} placeholder="" /></div>
        </Form>
      </Card>
    </>
  );
}
