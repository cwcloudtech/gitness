import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { FiArrowDown, FiArrowUp, FiChevronDown, FiChevronRight, FiDownload, FiFileText, FiTrash2 } from "react-icons/fi";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, OWNER } from "../lib/access";
import { AnsiLog, partClass } from "../lib/ansi";
import type { LogLine, Section } from "../lib/ansi";
import { api, apiUrl, send } from "../lib/api";
import type { Problem } from "../lib/api";
import { bytes, dateTime, duration, encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Job as JobData } from "../types";
import { Alert, Loaded, PageHead, Skeleton, Time, UserLink } from "../ui/bits";
import { useErrorToast } from "../ui/toast";
import { CiBadge, CiIcon, isActive, RunnerTag, statusOf } from "../ui/ci";
import { Action, Button } from "../ui/controls";
import { JobAction } from "../ui/pipelines";
import { VariableRows } from "./pipelines";
import type { JobRow, VariableRow } from "./pipelines";

const reasons = (): Record<string, string> => ({
  script_failure: t("The script failed."), runner_system_failure: t("The runner had a system failure."), stuck_or_timeout_failure: t("The job was stuck, or took too long."), job_execution_timeout: t("The job took too long."),
  stale_schedule: t("The delayed job could not run."), missing_dependency_failure: t("The artifacts of a previous job are missing."), api_failure: t("The API failed."), runner_unsupported: t("The runner is too old for this job."),
  unmet_prerequisites: t("The job could not be prepared."), scheduler_failure: t("The job could not be given to a runner."), data_integrity_failure: t("The job has incorrect data."), secrets_provider_not_found: t("A secret can't be read in Vault."), archived_failure: t("The job is archived: it can't run anymore."), upstream_bridge_project_not_found: t("The downstream project can't be found."),
});

interface LogState {
  parser: AnsiLog | null;
  /** The parser stays the same object: this one changes when it has read more. */
  version: number;
  error?: Problem;
}
interface Reading {
  parser: AnsiLog;
  decoder: TextDecoder;
  offset: number;
}

/**
 * The log, read as it grows: only the end which isn't there yet is asked (Range). An API which ignores the
 * ranges gives everything again, and the log starts over.
 */
function useLog(path: string, live: boolean) {
  const [log, setLog] = useState<LogState>({ parser: null, version: 0 });
  const state = useRef<Reading>(null);
  const reset = () => (state.current = { parser: new AnsiLog(), decoder: new TextDecoder(), offset: 0 });
  const read = useCallback(async (signal: AbortSignal) => {
    const s = state.current!;
    const res = await send("GET", apiUrl(path), undefined, { signal, headers: s.offset ? { Range: `bytes=${s.offset}-` } : {}, accept: [416] });
    if (res.status === 416) return;
    const data = new Uint8Array(await res.arrayBuffer());
    if (res.status === 200 && s.offset) {
      if (data.length === s.offset) return;
      reset();
    } else if (!data.length && s.offset) return;
    const now = state.current!;
    now.offset += data.length;
    now.parser.push(now.decoder.decode(data, { stream: true }));
    setLog((l) => ({ parser: now.parser, version: l.version + 1 }));
  }, [path]);
  useEffect(() => {
    reset();
    setLog({ parser: null, version: 0 });
  }, [path]);
  // Whether the job is running comes later than the first read, and must not interrupt it.
  const running = useRef(live);
  const wake = useRef<() => void>(null);
  useEffect(() => {
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined, busy = false, again = false;
    const tick = async () => {
      clearTimeout(timer);
      busy = true;
      again = false;
      if (document.visibilityState === "visible" || !running.current) {
        try {
          await read(abort.signal);
        } catch (error) {
          if (!abort.signal.aborted) setLog((l) => (l.parser ? l : { ...l, error: error as Problem }));
        }
      }
      busy = false;
      if (abort.signal.aborted) return;
      if (again) tick();
      else if (running.current) timer = setTimeout(tick, 2500);
    };
    // A job which has just finished may have written more than what is being read.
    wake.current = () => (busy ? (again = !running.current) : tick());
    tick();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [read]);
  useEffect(() => {
    if (running.current === live) return;
    running.current = live;
    wake.current!();
  }, [live]);
  return log;
}

interface RowProps {
  line: LogLine;
  /** The length of its text: a line may grow. */
  count: number;
  section?: Section;
  open?: boolean;
  toggle: (name: string) => void;
  picked: boolean;
}
const Row = memo(function Row({ line, section, open, toggle, picked }: RowProps) {
  const inside = line.parts.map((p, i) => {
    const cls = partClass(p.style);
    const style = p.style.fgRgb || p.style.bgRgb ? { color: p.style.fgRgb!, background: p.style.bgRgb! } : undefined;
    return cls || style ? <span key={i} className={cls} style={style}>{p.text}</span> : p.text;
  });
  const took = section?.end ? section.end - section.start : null;
  return (
    <div className={`log-line${section ? " log-section" : ""}${picked ? " picked" : ""}`} id={`L${line.n}`}>
      <a className="log-number" href={`#L${line.n}`}>{line.n}</a>
      {section ? <button type="button" aria-expanded={open} onClick={() => toggle(line.section!)}>{open ? <FiChevronDown aria-hidden /> : <FiChevronRight aria-hidden />}<span>{inside}</span>{took != null && <span className="took">{duration(took)}</span>}</button> : <span className="log-text">{inside}</span>}
    </div>
  );
}, (a, b) => a.line === b.line && a.count === b.count && a.open === b.open && a.picked === b.picked && a.section?.end === b.section?.end);

function Log({ log, live }: { log: LogState; live: boolean }) {
  const { hash } = useLocation();
  const [toggled, setToggled] = useState<Record<string, boolean>>({});
  const [chosen, setFollow] = useState<boolean | null>(null);
  const follow = chosen ?? live;
  const box = useRef<HTMLDivElement>(null);
  const { parser, version } = log;
  const toggle = useCallback((name: string) => setToggled((o) => ({ ...o, [name]: !(o[name] ?? !parser!.sections[name]?.collapsed) })), [parser]);
  useErrorToast(log.error?.status === 404 ? null : log.error);
  const isOpen = (name: string) => toggled[name] ?? !parser!.sections[name]?.collapsed;
  const shown = useMemo(() => parser?.lines.filter((l, i, all) => l.in.every(isOpen) && (l.parts.length || i < all.length - 1)) || [], [parser, version, toggled]);
  const picked = /^#L(\d+)$/.exec(hash)?.[1];
  const loaded = !!parser;
  useEffect(() => {
    if (loaded && picked) document.getElementById(`L${picked}`)?.scrollIntoView({ block: "center" });
  }, [loaded, picked]);
  useEffect(() => {
    if (follow && live && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [version, follow, live]);
  if (log.error) return <Alert>{log.error.status === 404 ? t("This job has no log.") : t("This can't be shown")}</Alert>;
  if (!parser) return <Skeleton lines={10} />;
  return (
    <div className="log-wrap">
      <div className="log-tools">
        <button type="button" className="icon-btn" title={t("Scroll to top")} aria-label={t("Scroll to top")} onClick={() => { setFollow(false); box.current!.scrollTop = 0; }}><FiArrowUp /></button>
        <button type="button" className="icon-btn" title={t("Scroll to bottom")} aria-label={t("Scroll to bottom")} onClick={() => { setFollow(true); box.current!.scrollTop = box.current!.scrollHeight; }}><FiArrowDown /></button>
      </div>
      <div className="log" ref={box} tabIndex={0} role="log" aria-label={t("Job log")} aria-live="off" onScroll={({ target }) => live && setFollow((target as HTMLElement).scrollHeight - (target as HTMLElement).scrollTop - (target as HTMLElement).clientHeight < 40)}>
        {shown.map((l) => <Row key={l.n} line={l} count={l.parts.reduce((n, p) => n + p.text.length, 0)} section={l.section ? parser.sections[l.section] : undefined} open={l.section ? isOpen(l.section) : undefined} toggle={toggle} picked={picked === String(l.n)} />)}
        {live && <div className="log-live" aria-hidden><i /><i /><i /></div>}
      </div>
    </div>
  );
}

function Manual({ job, scope, onPlayed }: { job: JobData; scope: string; onPlayed: (job: JobData) => void }) {
  const [variables, setVariables] = useState<VariableRow[]>([]);
  return (
    <div className="empty">
      <CiIcon status="manual" size={48} />
      <h2>{t("This job requires manual action")}</h2>
      <p>{t("Its variables override the ones of the project.")}</p>
      <VariableRows value={variables} onChange={setVariables} />
      <Action kind="confirm" run={async () => onPlayed(await api.post<JobData>(`${scope}/jobs/${job.id}/play`, { job_variables_attributes: variables.filter((v) => v.key) }))}>{t("Run job")}</Action>
    </div>
  );
}

export function Job({ scope, at, name, id, level }: ProjectPage) {
  const job = useApi<JobRow>(`${scope}/jobs/${id}`, {}, { poll: 4000 });
  const j = job.data;
  const user = useUser();
  const runners = level >= OWNER ? `${at}/runners` : undefined;
  usePage([j && `${j.name} (#${id})`, t("Jobs"), name], { crumbs: [[t("Jobs"), `${at}/jobs`], [`#${id}`]] });
  const siblings = useApi<JobData[]>(j && `${scope}/pipelines/${j.pipeline.id}/jobs`, { per_page: 100 }, { poll: 10000 }).data || [];
  const live = !!j && isActive(j.status);
  const log = useLog(`${scope}/jobs/${id}/trace`, live);
  const navigate = useNavigate();
  const waiting = !log.parser?.lines.some((l) => l.parts.length);
  if (!j) {
    if (job.error || waiting) return job.error ? <Loaded from={job} /> : <Skeleton />;
    // Same places as below, so that the log stays as it is once the job is there.
    return <><PageHead title={`#${id}`} />{null}{null}<div className="with-side job"><div><Log key={id} log={log} live={false} /></div><aside className="side"><Skeleton /></aside></div></>;
  }
  const can = level >= DEVELOPER;
  const reload = (next?: JobData) => (next?.id && next.id !== j.id ? navigate(`${at}/jobs/${next.id}`) : job.reload());
  const files = (j.artifacts || []).filter((a) => a.file_type !== "trace" && a.file_type !== "metadata");
  return (
    <>
      <PageHead title={j.name} sub={<><CiBadge status={statusOf(j)} /> {t("Started")} {j.started_at ? <Time at={j.started_at} /> : "—"} {j.user && <>{t("by")} <UserLink user={j.user} /></>}</>}>
        {can && <JobAction job={j} scope={scope} reload={reload} small={false} labels />}
        <Button icon={FiFileText} href={`${at}/jobs/${id}/raw`} title={t("Show complete raw")} aria-label={t("Show complete raw")} />
        {can && !live && <Action icon={FiTrash2} title={t("Erase job log and artifacts")} aria-label={t("Erase job log and artifacts")} confirm={t("The log and the artifacts of this job are deleted.")} confirmLabel={t("Erase")} run={async () => { await api.post(`${scope}/jobs/${id}/erase`); navigate(0); }} />}
      </PageHead>
      {j.status === "failed" && j.failure_reason && <Alert kind="danger">{reasons()[j.failure_reason] || j.failure_reason}</Alert>}
      {j.erased_at && <Alert>{t("The log was erased")} <Time at={j.erased_at} /></Alert>}
      <div className="with-side job">
        <div>
          {["manual", "scheduled"].includes(j.status) && waiting ? (can ? <Manual job={j} scope={scope} onPlayed={reload} /> : <Alert>{t("This job requires manual action")}</Alert>)
            : j.status === "pending" && waiting ? <Alert kind="warning">{t("This job is waiting for a runner.")} {j.tag_list?.length > 0 && <>{t("It needs one with these tags:")} {j.tag_list.map((x) => <RunnerTag key={x} tag={x} to={runners} />)}</>}</Alert>
            : j.status === "created" ? <Alert>{t("This job starts once the previous ones are done.")}</Alert>
            : <Log key={id} log={log} live={live} />}
        </div>
        <aside className="side" aria-label={t("Details")}>
          <dl className="facts">
            <dt>{t("Duration")}</dt><dd>{duration(j.duration) || "—"}</dd>
            <dt>{t("Queued")}</dt><dd>{duration(j.queued_duration) || "—"}</dd>
            {j.finished_at && <><dt>{t("Finished")}</dt><dd>{dateTime(j.finished_at)}</dd></>}
            {j.coverage != null && <><dt>{t("Coverage")}</dt><dd>{j.coverage}%</dd></>}
            <dt>{t("Runner")}</dt><dd>{!j.runner ? "—" : j.runner.user_is_owner ? <Link to={`${user?.is_admin ? "/admin" : at}/runners/${j.runner.id}`}>#{j.runner.id} {j.runner.description}</Link> : `#${j.runner.id} ${j.runner.description || ""}`}</dd>
            {j.tag_list?.length > 0 && <><dt>{t("Tags")}</dt><dd className="badges">{j.tag_list.map((x) => <RunnerTag key={x} tag={x} to={runners} />)}</dd></>}
            <dt>{t("Commit")}</dt><dd><Link className="mono" to={`${at}/commit/${j.commit?.id}`}>{j.commit?.short_id}</Link> {j.commit?.title}</dd>
            <dt>{t("Pipeline")}</dt><dd><Link to={`${at}/pipelines/${j.pipeline.id}`}>#{j.pipeline.id}</Link> {t("for")} <Link className="mono" to={`${at}/tree/${encPath(j.ref)}`}>{j.ref}</Link></dd>
          </dl>
          {files.length > 0 && (
            <section className="side-block"><header><h2>{t("Job artifacts")}</h2></header>
              <p className="muted">{bytes(files.reduce((n, a) => n + a.size, 0))}{j.artifacts_expire_at && <> · {t("expires")} <Time at={j.artifacts_expire_at} /></>}</p>
              <div className="actions">{j.artifacts_file && <Button small icon={FiDownload} href={`${at}/jobs/${id}/artifacts/download`} download>{t("Download")}</Button>}{can && j.artifacts_expire_at && <Action small done={t("The artifacts are kept")} run={async () => { await api.post(`${scope}/jobs/${id}/artifacts/keep`); job.reload(); }}>{t("Keep")}</Action>}</div>
            </section>
          )}
          <section className="side-block"><header><h2>{j.stage}</h2></header>
            <ul className="plain">{siblings.filter((s) => s.stage === j.stage).map((s) => <li key={s.id}><Link className={`icon-line${s.id === j.id ? " current" : ""}`} aria-current={s.id === j.id ? "page" : undefined} to={`${at}/jobs/${s.id}`}><CiIcon status={statusOf(s)} /> <span className="ellipsis">{s.name}</span></Link></li>)}</ul>
          </section>
        </aside>
      </div>
    </>
  );
}
