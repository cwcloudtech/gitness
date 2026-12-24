import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { FiChevronDown, FiExternalLink } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { localPath } from "../lib/format";
import { byNeeds, groups } from "../lib/graph";
import { stored } from "../lib/store";
import { CiIcon, statusOf } from "./ci";
import { byStage, JobAction, stageStatus } from "./pipelines";

const grouping = stored("pipeline.graph", "stage");

/** The lines between the jobs, measured on the page. */
function Links({ links, picked }) {
  const svg = useRef(null);
  const [paths, setPaths] = useState([]);
  useLayoutEffect(() => {
    const el = svg.current.parentElement;
    const draw = () => {
      const at = new Map([...el.querySelectorAll("[data-job]")].map((pill) => [pill.dataset.job, pill]));
      const origin = el.getBoundingClientRect();
      const x = (r) => r - origin.left + el.scrollLeft;
      const y = (r) => r.top + r.height / 2 - origin.top + el.scrollTop;
      setPaths(links.map(([from, to]) => {
        const a = at.get(from).getBoundingClientRect();
        const b = at.get(to).getBoundingClientRect();
        const middle = (x(b.left) - x(a.right)) / 2;
        return { from, to, d: `M${x(a.right)} ${y(a)}C${x(a.right) + middle} ${y(a)} ${x(b.left) - middle} ${y(b)} ${x(b.left)} ${y(b)}` };
      }));
    };
    draw();
    const observer = new ResizeObserver(draw);
    observer.observe(el);
    return () => observer.disconnect();
  }, [links]);
  return <svg ref={svg} className="graph-links" aria-hidden>{paths.map((p) => <path key={`${p.from}\n${p.to}`} d={p.d} className={picked && (p.from === picked || p.to === picked) ? "picked" : ""} />)}</svg>;
}

function Job({ job: j, label = j.name, at, scope, can, reload, title, pick }) {
  return (
    <li className="job-pill" data-job={j.name} title={title} onMouseEnter={() => pick(j.name)} onMouseLeave={() => pick(null)}>
      <CiIcon status={statusOf(j)} />
      {j.downstream_pipeline !== undefined ? (j.downstream_pipeline ? <Link className="ellipsis" to={localPath(j.downstream_pipeline.web_url)} title={j.name}>{label} <FiExternalLink aria-hidden /></Link> : <span className="ellipsis" title={j.name}>{label}</span>)
        : <Link className="ellipsis" to={`${at}/jobs/${j.id}`} title={j.name}>{label}</Link>}
      {can && j.downstream_pipeline === undefined && <JobAction job={j} scope={scope} reload={reload} />}
    </li>
  );
}

/** The jobs of a pipeline, by stage or by dependency (the `needs` of the jobs, when they have some). */
export function Graph({ jobs, at, scope, can, reload }) {
  const mode = grouping.use();
  const [picked, setPicked] = useState(null);
  const stages = useMemo(() => byStage(jobs), [jobs]);
  const hasNeeds = jobs.some((j) => j.needs);
  const linked = hasNeeds && mode === "needs";
  const { columns, links } = useMemo(() => (linked ? byNeeds(stages) : { columns: stages.map((s) => s.jobs), links: [] }), [linked, stages]);
  const [open, setOpen] = useState(() => new Set());
  const toggle = (key) => setOpen((old) => { const next = new Set(old); if (!next.delete(key)) next.add(key); return next; });
  // The line of a job which its closed group hides goes to the group.
  const shown = useMemo(() => {
    const at = new Map(columns.flatMap((list) => groups(list).flatMap((g) => g.jobs.map((j) => [j.name, g.jobs.length > 1 && !open.has(g.key) ? g.key : j.name]))));
    return [...new Map(links.map(([a, b]) => [at.get(a), at.get(b)]).map((l) => [l.join("\n"), l])).values()];
  }, [columns, links, open]);
  const of = (job) => ({ job, at, scope, can, reload, pick: setPicked, title: linked && job.needs?.length ? t("Needs {jobs}", { jobs: job.needs.join(", ") }) : undefined });
  return (
    <>
      {hasNeeds && (
        <div className="toolbar"><span className="muted">{t("Group jobs by")}</span>
          <div className="segmented" role="group" aria-label={t("Group jobs by")}>{[["stage", t("Stage")], ["needs", t("Job dependencies")]].map(([k, label]) => <button key={k} type="button" aria-pressed={mode === k} onClick={() => grouping.set(k)}>{label}</button>)}</div>
        </div>
      )}
      <div className={`graph${linked ? " by-needs" : ""}`}>
        {linked && <Links links={shown} picked={picked} />}
        {columns.map((list, i) => (
          <section key={linked ? i : stages[i].name} className="stage" aria-label={linked ? t("Step {n}", { n: i + 1 }) : undefined}>
            {!linked && <h2><CiIcon status={stageStatus(list)} size={16} /> {stages[i].name}</h2>}
            <ul>
              {groups(list).map((g) => (g.jobs.length === 1 ? <Job key={g.key} {...of(g.jobs[0])} /> : (
                <li key={g.key} className="job-group">
                  <button type="button" className="job-pill" data-job={g.key} aria-expanded={open.has(g.key)} title={g.name} onClick={() => toggle(g.key)} onMouseEnter={() => setPicked(g.key)} onMouseLeave={() => setPicked(null)}>
                    <CiIcon status={stageStatus(g.jobs)} />
                    <span className="ellipsis">{g.name}</span>
                    <span className="count" title={tn(g.jobs.length, "{n} job", "{n} jobs")}>{g.jobs.length}</span>
                    <FiChevronDown aria-hidden />
                  </button>
                  {open.has(g.key) && <ul>{g.jobs.map((j) => <Job key={j.id} {...of(j)} label={j.name.slice(g.name.length).replace(/^[\s:]+/, "")} />)}</ul>}
                </li>
              )))}
            </ul>
          </section>
        ))}
      </div>
    </>
  );
}
