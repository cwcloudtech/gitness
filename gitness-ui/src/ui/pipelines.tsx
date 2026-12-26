import type { IconType } from "react-icons";
import { FiClock, FiPlay, FiRefreshCw, FiSlash } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER } from "../lib/access";
import { api } from "../lib/api";
import { duration, encPath } from "../lib/format";
import { useApi } from "../lib/useApi";
import type { Job, Pipeline } from "../types";
import { Badge, Time } from "./bits";
import { CiBadge, CiIcon, isActive, statusOf } from "./ci";
import { Action } from "./controls";

/** The jobs by stage, in the order of the stages, each job being its last try. */
export const byStage = (jobs: Job[]) => {
  const stages = new Map<string, Map<string, Job>>();
  for (const j of [...jobs].sort((a, b) => a.id - b.id)) {
    if (!stages.has(j.stage)) stages.set(j.stage, new Map());
    stages.get(j.stage)!.set(j.name, j);
  }
  return [...stages].map(([name, list]) => ({ name, jobs: [...list.values()].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true })) }));
};

const order = ["failed", "running", "pending", "waiting_for_resource", "preparing", "scheduled", "canceled", "canceling", "warning", "created", "manual", "success", "skipped"];
export const stageStatus = (jobs: Job[]) => order.find((s) => jobs.some((j) => statusOf(j) === s)) || "created";

const Stages = ({ id, scope, at, updated }: { id: number; scope: string; at: string; updated: string }) => {
  const jobs = useApi<Job[]>(`${scope}/pipelines/${id}/jobs`, { per_page: 100, _: updated }).data;
  return <span className="stages">{jobs && byStage(jobs).map((s) => <CiIcon key={s.name} status={stageStatus(s.jobs)} to={`${at}/pipelines/${id}`} />)}</span>;
};

export const pipelineActions = (p: Pipeline, scope: string, reload: () => void, small?: boolean) => (
  <>
    {["failed", "canceled"].includes(p.status) && <Action small={small} icon={FiRefreshCw} title={t("Retry")} aria-label={t("Retry pipeline {id}", { id: p.id })} done={t("Pipeline successfully started")} run={async () => { await api.post(`${scope}/pipelines/${p.id}/retry`); reload(); }}>{small ? null : t("Retry")}</Action>}
    {isActive(p.status) && <Action small={small} icon={FiSlash} title={t("Cancel")} aria-label={t("Cancel pipeline {id}", { id: p.id })} done={t("Pipeline successfully canceled")} run={async () => { await api.post(`${scope}/pipelines/${p.id}/cancel`); reload(); }}>{small ? null : t("Cancel pipeline")}</Action>}
  </>
);

interface PipelineTableProps {
  pipelines: Pipeline[];
  at: string;
  scope: string;
  level: number;
  reload: () => void;
}
export const PipelineTable = ({ pipelines, at, scope, level, reload }: PipelineTableProps) => (
  <ul className="rows">
    {pipelines.map((p) => (
      <li className="row" key={p.id}>
        <div className="pipeline-status"><CiBadge status={statusOf(p)} to={`${at}/pipelines/${p.id}`} />{p.duration != null && <span className="muted icon-line"><FiClock aria-hidden /> {duration(p.duration)}</span>}</div>
        <div className="grow">
          <div className="row-title"><Link to={`${at}/pipelines/${p.id}`}>{p.name || `#${p.id}`}</Link></div>
          <div className="row-sub muted"><Link to={`${at}/pipelines/${p.id}`}>#{p.id}</Link><Link className="mono" to={`${at}/commits/${encPath(p.ref || "")}`}>{p.ref?.replace(/^refs\/merge-requests\/(\d+)\/.*/, "!$1")}</Link><Link className="mono" to={`${at}/commit/${p.sha}`}>{p.sha.slice(0, 8)}</Link>{p.source === "schedule" && <Badge>{t("Scheduled")}</Badge>}{p.source === "merge_request_event" && <Badge>{t("merge request")}</Badge>}<Time at={p.created_at} /></div>
        </div>
        <span className="desktop-only"><Stages id={p.id} scope={scope} at={at} updated={p.updated_at} /></span>
        {level >= DEVELOPER && <div className="actions">{pipelineActions(p, scope, reload, true)}</div>}
      </li>
    ))}
  </ul>
);

interface JobActionProps {
  job: Job;
  scope: string;
  /** It is given the job as it is now, or the new one. */
  reload: (job: Job) => void;
  small?: boolean;
  labels?: boolean;
}

/** Plays, retries or cancels a job, according to its state. */
export function JobAction({ job, scope, reload, small = true, labels }: JobActionProps) {
  const act = (action: string, Icon: IconType, label: string, body?: object) => <Action small={small} icon={Icon} title={label} aria-label={`${label}: ${job.name}`} done={action === "cancel" ? t("Job successfully canceled") : t("Job successfully started")} run={async () => reload(await api.post<Job>(`${scope}/jobs/${job.id}/${action}`, body))}>{labels ? label : null}</Action>;
  if (["manual", "scheduled"].includes(job.status)) return act("play", FiPlay, t("Run"));
  if (isActive(job.status)) return act("cancel", FiSlash, t("Cancel"), { force: job.status === "canceling" });
  if (["success", "failed", "canceled"].includes(job.status)) return act("retry", FiRefreshCw, t("Retry"));
  return null;
}
