import { useMemo, useState } from "react";
import type { CSSProperties } from "react";
import { FiClock, FiGitBranch, FiTag, FiX } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { locale, t, tn } from "../i18n";
import { dayOf, isoOf, scaleOf, valuesOf, within } from "../lib/activity";
import { api } from "../lib/api";
import { day, encPath } from "../lib/format";
import { place } from "../lib/network";
import type { Link as Line } from "../lib/network";
import { usePage } from "../lib/page";
import { useApi, useQuery } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { ContributorGraph, NetworkCommit, NetworkRef } from "../types";
import { Alert, Avatar, Card, Empty, Loaded, PageHead, Time } from "../ui/bits";
import { CommitChart } from "../ui/chart";
import { Button, Select } from "../ui/controls";
import { RefPicker, SearchBox } from "../ui/pickers";
import { CommitAvatar, CommitName } from "../ui/repository";

const titles = () => ({ day: t("Commits per day"), week: t("Commits per week"), month: t("Commits per month") });
const isDay = (text: string | null) => /^\d{4}-\d\d-\d\d$/.test(text || "") && !Number.isNaN(Date.parse(text!));

function Activity({ graph, gitRef }: { graph: ContributorGraph; gitRef: string }) {
  const [query, setQuery] = useQuery();
  const [since, until] = ["since", "until"].map((k) => (isDay(query.get(k)) ? dayOf(query.get(k)!) : undefined));
  const all = useMemo(() => within(graph.days, since, until), [graph, since, until]);
  const people = useMemo(() => graph.contributors.map((c) => ({ ...c, ...within(c.days, since, until) })).filter((c) => c.commits).sort((a, b) => b.commits - a.commits), [graph, since, until]);
  const today = dayOf(new Date().toISOString());
  const [first, last] = [all.days[0]?.[0], all.days.at(-1)?.[0]];
  const scale = all.days.length ? scaleOf(since ?? first!, until ?? (since === undefined ? last! : Math.max(today, last!))) : null;
  const max = useMemo(() => scale && Math.max(...people.map((c) => Math.max(...valuesOf(scale, c.days)))), [people, scale?.name, scale?.size, scale?.startOf(0)]);
  const periods: [string, string][] = [["", t("All time")], ["365", t("Last 12 months")], ["90", t("Last 90 days")], ["30", t("Last 30 days")]];
  const chosen = since === undefined && until === undefined ? "" : periods.find(([n]) => n && until === undefined && since === today - Number(n))?.[0] ?? "own";
  const own = `${since === undefined ? "…" : day(isoOf(since))} – ${until === undefined ? "…" : day(isoOf(until))}`;
  return (
    <>
      <div className="filters">
        <Select aria-label={t("Period")} prefix={t("Period")} value={chosen} onChange={(n) => n !== "own" && setQuery({ since: n && isoOf(today - Number(n)), until: "" })} options={chosen === "own" ? [...periods, ["own", own]] : periods} />
        {chosen !== "" && <Button icon={FiX} onClick={() => setQuery({ since: "", until: "" })}>{t("Show all the history")}</Button>}
      </div>
      {!scale ? <Empty title={t("No commit in this period")} /> : (
        <>
          <Card title={t("Commits to {name}", { name: gitRef })} sub={`${tn(all.commits, "{n} commit", "{n} commits")} · ${t("without the merge commits")}`}>
            <p className="muted small">{titles()[scale.name]}. {t("Drag over the chart to select a period.")}</p>
            <CommitChart label={titles()[scale.name]} scale={scale} days={all.days} height={220} onPick={(a, b) => setQuery({ since: isoOf(scale.startOf(a)), until: isoOf(scale.startOf(b + 1) - 1) })} />
          </Card>
          <div className="contributors">
            {people.map((c) => (
              <section className="card contributor" key={`${c.email} ${c.name}`}>
                <header>
                  <Avatar of={c.author || { name: c.name }} size={32} />
                  <div className="grow"><strong>{c.author ? <Link to={`/${c.author.username}`}>{c.name}</Link> : c.name}</strong><p className="muted ellipsis">{tn(c.commits, "{n} commit", "{n} commits")} ({(c.commits / all.commits).toLocaleString(locale, { style: "percent", maximumFractionDigits: 1 })}) · {c.email}</p></div>
                </header>
                <CommitChart label={`${c.name}: ${titles()[scale.name]}`} scale={scale} days={c.days} max={max!} height={130} />
              </section>
            ))}
          </div>
          {graph.contributors_count > graph.contributors.length && <Alert>{t("Only the {n} biggest contributors of the whole history are shown one by one.", { n: graph.contributors.length })}</Alert>}
        </>
      )}
    </>
  );
}

export function Contributors({ project, scope, at, name, rest = "" }: ProjectPage) {
  const ref = rest || project.default_branch;
  usePage([t("Contributor analytics"), ref, name], { crumbs: [[t("Contributor analytics")]], index: project.visibility === "public" });
  const navigate = useNavigate();
  const graph = useApi<ContributorGraph>(!project.empty_repo && `/v1${scope}/contributors`, { ref });
  if (project.empty_repo) return <Empty title={t("The repository for this project is empty")} />;
  return (
    <>
      <PageHead title={t("Contributor analytics")}>
        <RefPicker project={project} value={ref} onPick={(next) => navigate(`${at}/graphs/${encPath(next)}`)} align="right" />
        <Button icon={FiClock} to={`${at}/commits/${encPath(ref)}`}>{t("History")}</Button>
      </PageHead>
      <Loaded from={graph}>{(data) => <Activity graph={data} gitRef={ref} />}</Loaded>
    </>
  );
}

const ROW = 40;
const LANE = 16;
const laneX = (lane: number) => 14 + lane * LANE;
const rowY = (row: number) => row * ROW + ROW / 2;
const color = (lane: number) => `var(--lane-${lane % 8})`;

/** From a commit to its parent: out to the lane of the link, along it, then into the lane of the parent. */
const pathOf = ({ from, to, lane, start, end }: Line, count: number) => {
  const [a, l, b] = [start, lane, end].map(laneX);
  const [top, bottom] = [rowY(from), to === null ? count * ROW : rowY(to)];
  const bend = (x1: number, y1: number, x2: number, y2: number) => (x1 === x2 ? `V${y2}` : `C${x1} ${y1 + ROW / 2} ${x2} ${y2 - ROW / 2} ${x2} ${y2}`);
  if (to === from + 1) return `M${a} ${top}${bend(a, top, b, bottom)}`;
  const leave = Math.min(top + ROW, bottom);
  return `M${a} ${top}${bend(a, top, l, leave)}${to === null ? `V${bottom}` : `V${bottom - ROW}${bend(l, bottom - ROW, b, bottom)}`}`;
};

const Refs = ({ refs, at }: { refs: NetworkRef[]; at: string }) => (
  <>
    {refs.slice(0, 3).map((r) => (
      <Link key={`${r.type} ${r.name}`} className={`badge badge-${r.type === "tag" ? "neutral" : "info"}`} title={r.name} to={`${at}/${r.type === "tag" ? "tags" : "tree"}/${encPath(r.name)}`}>{r.type === "tag" ? <FiTag aria-hidden /> : <FiGitBranch aria-hidden />}<span className="ellipsis">{r.name}</span></Link>
    ))}
    {refs.length > 3 && <span className="badge badge-neutral" title={refs.slice(3).map((r) => r.name).join("\n")}>+{refs.length - 3}</span>}
  </>
);

function Tree({ commits, main, at }: { commits: NetworkCommit[]; main?: string; at: string }) {
  const { rows, links, lanes } = useMemo(() => place(commits, main), [commits, main]);
  const width = laneX(lanes - 1) + 14;
  return (
    <div className="network" style={{ "--graph": `${width}px`, "--row": `${ROW}px` } as CSSProperties}>
      <ul>
        {rows.map(({ commit }) => (
          <li key={commit.id}>
            <span className="network-title"><Refs refs={commit.refs} at={at} /><Link className="ellipsis" to={`${at}/commit/${commit.id}`} title={commit.message}>{commit.title}</Link></span>
            <span className="user-link desktop-only"><CommitAvatar commit={commit} size={20} /> <span className="ellipsis"><CommitName commit={commit} /></span></span>
            <Link className="mono desktop-only" to={`${at}/commit/${commit.id}`}>{commit.short_id}</Link>
            <span className="muted nowrap"><Time at={commit.committed_date} /></span>
          </li>
        ))}
      </ul>
      <div className="network-lanes" tabIndex={-1}>
        <svg width={width} height={rows.length * ROW} aria-hidden>
          {links.map((link, i) => <path key={i} d={pathOf(link, rows.length)} stroke={color(link.lane)} />)}
          {rows.map(({ commit, lane }, row) => <circle key={commit.id} cx={laneX(lane)} cy={rowY(row)} r={commit.parent_ids.length > 1 ? 4 : 5} fill={commit.parent_ids.length > 1 ? "var(--panel)" : color(lane)} stroke={color(lane)} />)}
        </svg>
      </div>
    </div>
  );
}

interface More {
  /** The first page, which these rows follow. */
  after?: NetworkCommit[];
  rows: NetworkCommit[];
  next?: number | null;
}

function History({ project, scope, at, gitRef }: Pick<ProjectPage, "project" | "scope" | "at"> & { gitRef?: string }) {
  const path = `/v1${scope}/network`;
  const list = useApi<NetworkCommit[]>(path, { ref: gitRef, per_page: 100 });
  const [more, setMore] = useState<More>({ rows: [] });
  // The first page may be read again: the next ones follow the one they were asked after.
  const extra: More = more.after === list.data ? more : { rows: [], next: list.page?.next };
  const commits = useMemo(() => list.data && [...new Map([...list.data, ...extra.rows].map((c): [string, NetworkCommit] => [c.id, c])).values()], [list.data, extra.rows.length]);
  const load = async () => {
    const rows = await api.get<NetworkCommit[]>(path, { ref: gitRef, per_page: 100, page: extra.next });
    setMore({ after: list.data, rows: [...extra.rows, ...rows], next: rows.length === 100 ? extra.next! + 1 : null });
  };
  const main = gitRef ? undefined : commits?.find((c) => c.refs.some((r) => r.type === "branch" && r.name === project.default_branch))?.id;
  return (
    <Loaded from={list} empty={<Empty title={t("No commit")} />}>
      {() => <><Tree commits={commits!} main={main} at={at} />{extra.next && <div className="pad"><Button onClick={load}>{t("Show more")}</Button></div>}</>}
    </Loaded>
  );
}

export function Network({ project, scope, at, name, rest = "" }: ProjectPage) {
  usePage([t("Repository graph"), rest, name], { crumbs: [[t("Repository graph")]], index: project.visibility === "public" });
  const navigate = useNavigate();
  const [text, setText] = useState("");
  const go = (ref: string) => navigate(`${at}/network${ref ? `/${encPath(ref)}` : ""}`);
  if (project.empty_repo) return <Empty title={t("The repository for this project is empty")} />;
  return (
    <>
      <PageHead title={t("Repository graph")} />
      <div className="filters">
        <RefPicker project={project} value={rest || t("All branches and tags")} onPick={go} />
        {rest && <Button icon={FiX} onClick={() => go("")}>{t("All branches and tags")}</Button>}
        <form className="search-form" onSubmit={(e) => { e.preventDefault(); if (text.trim()) go(text.trim()); }}><SearchBox value={text} onChange={setText} placeholder={t("Go to a commit, a branch or a tag")} /></form>
      </div>
      <History key={rest} project={project} scope={scope} at={at} gitRef={rest || undefined} />
    </>
  );
}
