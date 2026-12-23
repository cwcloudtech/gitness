import { useState } from "react";
import { FiDownload, FiExternalLink, FiPlay, FiRefreshCw, FiSlash, FiTrash2 } from "react-icons/fi";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { api } from "../lib/api";
import { bytes, dateTime, duration, encPath, localPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, usePaged, useQuery } from "../lib/useApi";
import { Alert, Avatar, Badge, Card, Empty, Loaded, PageHead, Pager, Skeleton, Time, UserLink } from "../ui/bits";
import { CiBadge, CiIcon, isActive, statusOf } from "../ui/ci";
import { Action, Button, Modal, Tabs } from "../ui/controls";
import { Form } from "../ui/form";
import { byStage, PipelineTable, pipelineActions, stageStatus } from "../ui/pipelines";
import { FilterBox, RefPicker } from "../ui/pickers";

const statusOptions = () => [["", t("Every status")], ["running", t("Running")], ["pending", t("Pending")], ["success", t("Passed")], ["failed", t("Failed")], ["canceled", t("Canceled")], ["skipped", t("Skipped")], ["manual", t("Manual")]];

export function Pipelines({ project, scope, at, name, level }) {
  usePage([t("Pipelines"), name], { crumbs: [[t("Pipelines")]] });
  const [query, setQuery] = useQuery();
  const which = query.get("scope") || "";
  const list = usePaged(`${scope}/pipelines`, { scope: which, status: query.get("status"), ref: query.get("ref") }, { poll: 10000 });
  const run = level >= DEVELOPER && !project.empty_repo && <Button kind="confirm" to={`${at}/pipelines/new`}>{t("New pipeline")}</Button>;
  return (
    <>
      <PageHead title={t("Pipelines")}>{run}</PageHead>
      <Tabs label={t("Pipelines")} items={[["", t("All")], ["finished", t("Finished")], ["branches", t("Branches")], ["tags", t("Tags")]].map(([k, label]) => ({ label, active: which === k, count: which === k ? list.page?.total : undefined, onClick: () => setQuery({ scope: k }) }))} />
      <div className="filters">
        <FilterBox value={query.get("ref") || ""} onChange={(ref) => setQuery({ ref })} placeholder={t("Branch or tag")} />
        <select aria-label={t("Status")} value={query.get("status") || ""} onChange={(e) => setQuery({ status: e.target.value })}>{statusOptions().map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
      </div>
      <Loaded from={list} empty={<Empty title={t("No pipeline here")} action={run}>{t("Add a .gitlab-ci.yml file to build, test and deploy each push.")}</Empty>}>{(rows) => <PipelineTable pipelines={rows} at={at} scope={scope} level={level} reload={list.reload} />}</Loaded>
      <Pager page={list.page} />
    </>
  );
}

/** Rows of variables being written: a new one appears once the last is filled. */
export function VariableRows({ value, onChange }) {
  const rows = [...value, { key: "", value: "" }];
  const set = (i, change) => onChange(rows.map((r, j) => (j === i ? { ...r, ...change } : r)).filter((r) => r.key || r.value));
  return (
    <fieldset className="field"><legend>{t("Variables")}</legend>
      {rows.map((r, i) => <div className="joined" key={i}><input className="mono" value={r.key} placeholder={t("Key")} aria-label={t("Key of the variable {n}", { n: i + 1 })} onChange={(e) => set(i, { key: e.target.value })} /><input className="mono" value={r.value} placeholder={t("Value")} aria-label={t("Value of the variable {n}", { n: i + 1 })} onChange={(e) => set(i, { value: e.target.value })} /></div>)}
    </fieldset>
  );
}

export function NewPipeline({ project, scope, at, name }) {
  usePage([t("New pipeline"), name], { crumbs: [[t("Pipelines"), `${at}/pipelines`], [t("New pipeline")]] });
  const navigate = useNavigate();
  const [query] = useSearchParams();
  const [ref, setRef] = useState(query.get("ref") || project.default_branch);
  const [variables, setVariables] = useState([...query].filter(([k]) => /^var\[/.test(k)).map(([k, value]) => ({ key: k.slice(4, -1), value })));
  return (
    <>
      <PageHead title={t("New pipeline")} />
      <Card>
        <Form fields={[]} submit={t("New pipeline")} onCancel={() => navigate(-1)} onSubmit={async () => navigate(`${at}/pipelines/${(await api.post(`${scope}/pipeline`, { ref, variables: variables.filter((v) => v.key) })).id}`)}>
          <div className="field"><span className="legend">{t("Run for branch name or tag")}</span><RefPicker project={project} value={ref} onPick={setRef} /></div>
          <VariableRows value={variables} onChange={setVariables} />
        </Form>
      </Card>
    </>
  );
}

/** Plays, retries or cancels a job, according to its state. */
export function JobAction({ job, scope, reload, small = true, labels }) {
  const act = (action, Icon, label) => <Action small={small} icon={Icon} title={label} aria-label={`${label}: ${job.name}`} run={async () => reload(await api.post(`${scope}/jobs/${job.id}/${action}`))}>{labels ? label : null}</Action>;
  if (["manual", "scheduled"].includes(job.status)) return act("play", FiPlay, t("Run"));
  if (isActive(job.status)) return act("cancel", FiSlash, t("Cancel"));
  if (["success", "failed", "canceled"].includes(job.status)) return act("retry", FiRefreshCw, t("Retry"));
  return null;
}

export function Pipeline({ scope, at, name, id, level }) {
  const pipeline = useApi(`${scope}/pipelines/${id}`, {}, { poll: 5000 });
  const p = pipeline.data;
  usePage([`${t("Pipeline")} #${id}`, name], { crumbs: [[t("Pipelines"), `${at}/pipelines`], [`#${id}`]] });
  const jobs = useApi(`${scope}/pipelines/${id}/jobs`, { per_page: 100 }, { poll: p && !isActive(p.status) ? 20000 : 5000 });
  const bridges = useApi(`${scope}/pipelines/${id}/bridges`, { per_page: 100 }, { poll: 20000 }).data || [];
  const variables = useApi(level >= MAINTAINER && `${scope}/pipelines/${id}/variables`).data || [];
  const commit = useApi(p && `${scope}/repository/commits/${p.sha}`).data;
  const tests = useApi(p && `${scope}/pipelines/${id}/test_report_summary`).data;
  const [tab, setTab] = useState("graph");
  const navigate = useNavigate();
  if (!p) return pipeline.error ? <Loaded from={pipeline} /> : <Skeleton />;
  const all = [...(jobs.data || []), ...bridges];
  const failed = all.filter((j) => j.status === "failed");
  const reload = () => {
    pipeline.reload();
    jobs.reload();
  };
  const can = level >= DEVELOPER;
  return (
    <>
      <PageHead title={p.name || commit?.title || `${t("Pipeline")} #${p.id}`} sub={<><CiBadge status={statusOf(p)} /> <Link to={`${at}/commit/${p.sha}`} className="mono">{p.sha.slice(0, 8)}</Link> {t("for")} <Link className="ref" to={`${at}/tree/${encPath(p.ref || "")}`}>{p.ref}</Link> {p.user && <>{t("by")} <UserLink user={p.user} /></>} <Time at={p.created_at} /></>}>
        {can && pipelineActions(p, scope, reload)}
        {level >= MAINTAINER && <Action icon={FiTrash2} title={t("Delete pipeline")} aria-label={t("Delete pipeline")} confirm={t("The pipeline is deleted with its jobs, their logs and their artifacts.")} confirmLabel={t("Delete pipeline")} run={async () => { await api.del(`${scope}/pipelines/${p.id}`); navigate(`${at}/pipelines`); }} />}
      </PageHead>
      {p.yaml_errors && <Alert kind="danger"><pre>{p.yaml_errors}</pre></Alert>}
      <p className="muted">{tn(all.length, "{n} job", "{n} jobs")}{p.duration != null && ` · ${t("Duration")} ${duration(p.duration)}`}{p.queued_duration > 0 && ` · ${t("queued for {time}", { time: duration(p.queued_duration) })}`}{p.finished_at && ` · ${t("finished")} ${dateTime(p.finished_at)}`}</p>
      <Tabs label={t("Pipeline")} items={[["graph", t("Pipeline")], ["jobs", t("Jobs"), all.length], failed.length && ["failures", t("Failed jobs"), failed.length], tests?.total?.count > 0 && ["tests", t("Tests"), tests.total.count], variables.length > 0 && ["variables", t("Variables"), variables.length]].filter(Boolean).map(([k, label, count]) => ({ label, count, active: tab === k, onClick: () => setTab(k) }))} />
      {tab === "graph" && (
        <Loaded from={jobs}>
          {() => (
            <div className="graph">
              {byStage(all).map((s) => (
                <section key={s.name} className="stage">
                  <h2><CiIcon status={stageStatus(s.jobs)} size={16} /> {s.name}</h2>
                  <ul>
                    {s.jobs.map((j) => (
                      <li key={j.id} className="job-pill">
                        <CiIcon status={statusOf(j)} />
                        {j.downstream_pipeline !== undefined ? (j.downstream_pipeline ? <Link className="ellipsis" to={localPath(j.downstream_pipeline.web_url)} title={j.name}>{j.name} <FiExternalLink aria-hidden /></Link> : <span className="ellipsis">{j.name}</span>)
                          : <Link className="ellipsis" to={`${at}/jobs/${j.id}`} title={j.name}>{j.name}</Link>}
                        {can && j.downstream_pipeline === undefined && <JobAction job={j} scope={scope} reload={reload} />}
                      </li>
                    ))}
                  </ul>
                </section>
              ))}
            </div>
          )}
        </Loaded>
      )}
      {(tab === "jobs" || tab === "failures") && <JobRows jobs={tab === "jobs" ? all : failed} at={at} scope={scope} can={can} reload={reload} />}
      {tab === "tests" && <TestReport scope={scope} id={id} />}
      {tab === "variables" && <Card flush><table className="table"><thead><tr><th>{t("Key")}</th><th>{t("Value")}</th></tr></thead><tbody>{variables.map((v) => <tr key={v.key}><td className="mono">{v.key}</td><td className="mono">{v.value}</td></tr>)}</tbody></table></Card>}
    </>
  );
}

function TestReport({ scope, id }) {
  const report = useApi(`${scope}/pipelines/${id}/test_report`);
  return (
    <Loaded from={report}>
      {(r) => (
        <>
          <p>{t("{total} tests, {failed} failed, {skipped} skipped", { total: r.total_count, failed: r.failed_count + (r.error_count || 0), skipped: r.skipped_count })} · {duration(r.total_time)}</p>
          {r.test_suites.map((s) => (
            <Card key={s.name} title={s.name} count={s.total_count} flush>
              <ul className="rows tight">
                {[...s.test_cases].sort((a, b) => (a.status === "success") - (b.status === "success")).slice(0, 500).map((c, i) => (
                  <li className="row" key={i}><CiIcon status={{ success: "success", failed: "failed", error: "failed" }[c.status] || "skipped"} /><div className="grow">{c.system_output ? <details><summary>{c.classname} · {c.name}</summary><pre className="commands">{typeof c.system_output === "string" ? c.system_output : JSON.stringify(c.system_output, null, 2)}</pre></details> : <>{c.classname} · {c.name}</>}</div><span className="muted">{c.execution_time?.toFixed(2)} s</span></li>
                ))}
              </ul>
            </Card>
          ))}
        </>
      )}
    </Loaded>
  );
}

const JobRows = ({ jobs, at, scope, can, reload }) => (
  <ul className="rows">
    {jobs.map((j) => (
      <li className="row" key={j.id}>
        <CiBadge status={statusOf(j)} to={j.downstream_pipeline === undefined ? `${at}/jobs/${j.id}` : undefined} />
        <div className="grow">
          <div className="row-title">{j.downstream_pipeline === undefined ? <Link to={`${at}/jobs/${j.id}`}>{j.name}</Link> : j.name}{j.tag_list?.map((x) => <Badge key={x}>{x}</Badge>)}{j.allow_failure && <Badge>{t("allowed to fail")}</Badge>}</div>
          <div className="row-sub muted"><span>#{j.id}</span><span>{j.stage}</span>{j.ref && <Link className="mono" to={`${at}/commits/${encPath(j.ref)}`}>{j.ref}</Link>}{j.pipeline && <Link to={`${at}/pipelines/${j.pipeline.id}`}>{t("Pipeline")} #{j.pipeline.id}</Link>}<Time at={j.created_at} /></div>
        </div>
        <span className="muted desktop-only">{duration(j.duration)}{j.coverage != null && ` · ${j.coverage}%`}</span>
        <div className="actions">{j.artifacts_file && <Button small icon={FiDownload} href={`${at}/jobs/${j.id}/artifacts/download`} title={t("Download artifacts")} aria-label={t("Download the artifacts of {name}", { name: j.name })} download />}{can && j.downstream_pipeline === undefined && <JobAction job={j} scope={scope} reload={reload} />}</div>
      </li>
    ))}
  </ul>
);

export function Jobs({ scope, at, name, level }) {
  usePage([t("Jobs"), name], { crumbs: [[t("Jobs")]] });
  const [query, setQuery] = useQuery();
  const status = query.get("status") || "";
  const list = usePaged(`${scope}/jobs`, { scope: status ? [status] : undefined }, { poll: 10000 });
  return (
    <>
      <PageHead title={t("Jobs")} />
      <div className="filters"><select aria-label={t("Status")} value={status} onChange={(e) => setQuery({ status: e.target.value })}>{statusOptions().map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select></div>
      <Loaded from={list} empty={<Empty title={t("No job here")} />}>{(jobs) => <JobRows jobs={jobs} at={at} scope={scope} can={level >= DEVELOPER} reload={list.reload} />}</Loaded>
      <Pager page={list.page} />
    </>
  );
}

export function Artifacts({ scope, at, name, level }) {
  usePage([t("Artifacts"), name], { crumbs: [[t("Artifacts")]] });
  const list = usePaged(`${scope}/jobs`, { scope: ["success", "failed"], per_page: 50 });
  return (
    <>
      <PageHead title={t("Artifacts")} />
      <Loaded from={list}>
        {(jobs) => {
          const rows = jobs.filter((j) => j.artifacts?.some((a) => a.file_type !== "trace" && a.file_type !== "metadata"));
          return rows.length ? (
            <ul className="rows">
              {rows.map((j) => (
                <li className="row" key={j.id}>
                  <div className="grow"><div className="row-title"><Link to={`${at}/jobs/${j.id}`}>{j.name}</Link></div><div className="row-sub muted"><Link to={`${at}/pipelines/${j.pipeline?.id}`}>#{j.pipeline?.id}</Link><span className="mono">{j.ref}</span><Time at={j.finished_at || j.created_at} />{j.artifacts_expire_at && <span>{t("expires")} <Time at={j.artifacts_expire_at} /></span>}</div></div>
                  <span className="muted">{bytes(j.artifacts.filter((a) => a.file_type !== "trace" && a.file_type !== "metadata").reduce((n, a) => n + a.size, 0))}</span>
                  <div className="actions">{j.artifacts_file && <Button small icon={FiDownload} href={`${at}/jobs/${j.id}/artifacts/download`} download>{t("Download")}</Button>}{level >= MAINTAINER && <Action small icon={FiTrash2} title={t("Delete artifacts")} aria-label={t("Delete the artifacts of {name}", { name: j.name })} confirm={t("The artifacts of this job are deleted.")} confirmLabel={t("Delete artifacts")} run={async () => { await api.del(`${scope}/jobs/${j.id}/artifacts`); list.reload(); }} />}</div>
                </li>
              ))}
            </ul>
          ) : <Empty title={t("No artifacts here")}>{t("A job keeps files with artifacts:paths in .gitlab-ci.yml.")}</Empty>;
        }}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}

const crons = () => [["0 4 * * *", t("Every day (at 4:00am)")], ["0 4 * * 0", t("Every week (Sunday at 4:00am)")], ["0 4 1 * *", t("Every month (Day 1 at 4:00am)")]];

function ScheduleForm({ scope, project, schedule, onClose, done }) {
  const full = useApi(schedule.id && `${scope}/pipeline_schedules/${schedule.id}`);
  if (full.loading) return <Modal title={t("Edit schedule")} onClose={onClose}><Skeleton /></Modal>;
  return <Modal wide title={schedule.id ? t("Edit schedule") : t("New schedule")} onClose={onClose}><ScheduleFields scope={scope} project={project} schedule={full.data || schedule} onClose={onClose} done={done} /></Modal>;
}

function ScheduleFields({ scope, project, schedule, onClose, done }) {
  const before = schedule.variables || [];
  const [ref, setRef] = useState((schedule.ref || project.default_branch).replace(/^refs\/(heads|tags)\//, ""));
  const [variables, setVariables] = useState(before.map(({ key, value }) => ({ key, value })));
  const save = async (form) => {
    const body = { ...form, ref };
    const s = schedule.id ? await api.put(`${scope}/pipeline_schedules/${schedule.id}`, body) : await api.post(`${scope}/pipeline_schedules`, body);
    const url = `${scope}/pipeline_schedules/${s.id}/variables`;
    const now = variables.filter((v) => v.key);
    for (const v of before) if (!now.some((x) => x.key === v.key)) await api.del(`${url}/${encodeURIComponent(v.key)}`);
    for (const v of now) {
      const old = before.find((x) => x.key === v.key);
      if (!old) await api.post(url, v);
      else if (old.value !== v.value) await api.put(`${url}/${encodeURIComponent(v.key)}`, { value: v.value });
    }
    done();
  };
  return (
    <Form values={{ description: schedule.description || "", cron: schedule.cron || "0 4 * * *", cron_timezone: schedule.cron_timezone || "UTC", active: schedule.active ?? true }} submit={schedule.id ? t("Save changes") : t("Create pipeline schedule")} onCancel={onClose} onSubmit={save}
      fields={(form, set) => [
        { name: "description", label: t("Description"), required: true, autoFocus: true },
        { name: "cron", label: t("Interval pattern"), required: true, className: "mono", hint: t("In the cron syntax: minute, hour, day of the month, month, day of the week."), children: (props) => <><input {...props} /><div className="actions">{crons().map(([c, l]) => <Button key={c} small aria-pressed={form.cron === c} onClick={() => set("cron", c)}>{l}</Button>)}</div></> },
        { name: "cron_timezone", label: t("Cron timezone"), type: "select", options: ["UTC", ...(Intl.supportedValuesOf?.("timeZone") || [])].map((z) => [z, z]) },
        { name: "active", label: t("Activated"), type: "checkbox" },
      ]}>
      <div className="field"><span className="legend">{t("Select target branch or tag")}</span><RefPicker project={project} value={ref} onPick={setRef} /></div>
      <VariableRows value={variables} onChange={setVariables} />
    </Form>
  );
}

export function Schedules({ project, scope, at, name, level }) {
  usePage([t("Pipeline schedules"), name], { crumbs: [[t("Pipeline schedules")]] });
  const list = usePaged(`${scope}/pipeline_schedules`);
  const [editing, setEditing] = useState(null);
  const can = level >= DEVELOPER;
  const create = can && <Button kind="confirm" onClick={() => setEditing({})}>{t("New schedule")}</Button>;
  return (
    <>
      <PageHead title={t("Pipeline schedules")}>{create}</PageHead>
      <Loaded from={list} empty={<Empty title={t("No schedule yet")} action={create}>{t("A schedule runs a pipeline at regular times.")}</Empty>}>
        {(rows) => (
          <ul className="rows">
            {rows.map((s) => (
              <li className="row" key={s.id}>
                <div className="grow"><div className="row-title"><strong>{s.description}</strong>{!s.active && <Badge kind="warning">{t("Inactive")}</Badge>}</div><div className="row-sub muted"><span className="mono">{s.ref?.replace(/^refs\/(heads|tags)\//, "")}</span><span className="mono">{s.cron}</span><span>{s.cron_timezone}</span>{s.active && s.next_run_at && <span>{t("next run")} <Time at={s.next_run_at} /></span>}</div></div>
                {s.last_pipeline && <CiIcon status={s.last_pipeline.status} to={`${at}/pipelines/${s.last_pipeline.id}`} />}
                {s.owner && <Avatar of={s.owner} title={s.owner.name} />}
                {can && <div className="actions"><Action small icon={FiPlay} title={t("Run now")} aria-label={t("Run {name} now", { name: s.description })} done={t("The pipeline has started")} run={() => api.post(`${scope}/pipeline_schedules/${s.id}/play`)} /><Button small onClick={() => setEditing(s)}>{t("Edit")}</Button><Action small icon={FiTrash2} title={t("Delete schedule")} aria-label={t("Delete {name}", { name: s.description })} confirm={t("The schedule is deleted. Its pipelines stay.")} confirmLabel={t("Delete schedule")} run={async () => { await api.del(`${scope}/pipeline_schedules/${s.id}`); list.reload(); }} /></div>}
              </li>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
      {editing && <ScheduleForm scope={scope} project={project} schedule={editing} onClose={() => setEditing(null)} done={() => { setEditing(null); list.reload(); }} />}
    </>
  );
}
