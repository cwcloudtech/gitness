import { useEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties } from "react";
import { FiCheck, FiChevronDown, FiChevronRight } from "react-icons/fi";
import { Link } from "react-router-dom";
import { locale, t } from "../i18n";
import { dayOf, isoOf } from "../lib/activity";
import { epicPath, progressOf, treeOf, whenOf } from "../lib/epics";
import type { EpicNode } from "../lib/epics";
import type { Epic } from "../types";
import { Select } from "./controls";

type Zoom = "weeks" | "months" | "quarters";
const widths: Record<Zoom, number> = { weeks: 14, months: 2.4, quarters: 0.9 };

const today = () => {
  const d = new Date();
  return Math.floor(Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / 864e5);
};

/** The days where the scale has a line, with their text. */
const ticksOf = (zoom: Zoom, from: number, to: number) => {
  const ticks: [day: number, text: string][] = [];
  if (zoom === "weeks") {
    const text = new Intl.DateTimeFormat(locale, { day: "numeric", month: "short", timeZone: "UTC" });
    for (let d = from; d <= to; d++) if ((d + 3) % 7 === 0) ticks.push([d, text.format(d * 864e5)]);
    return ticks;
  }
  const text = new Intl.DateTimeFormat(locale, { month: "short", year: "numeric", timeZone: "UTC" });
  const first = new Date(from * 864e5);
  for (let m = first.getUTCMonth(); ; m++) {
    const at = Date.UTC(first.getUTCFullYear(), m, 1);
    if (at / 864e5 > to) return ticks;
    if (at / 864e5 >= from && (zoom === "months" || m % 3 === 0)) ticks.push([at / 864e5, text.format(at)]);
  }
};

/** The epics over time: a line each, the children under their parent. */
export function Roadmap({ epics }: { epics: Epic[] }) {
  const [chosen, setZoom] = useState<Zoom | null>(null);
  const [folded, setFolded] = useState<number[]>([]);
  const now = today();
  const [from, to] = useMemo(() => {
    const days = epics.flatMap((e) => [e.start_date, e.due_date]).filter((d) => !!d).map((d) => dayOf(d!));
    return [Math.min(now, ...days) - 10, Math.max(now, ...days) + 24];
  }, [epics, now]);
  const zoom = chosen || (to - from < 130 ? "weeks" : to - from < 800 ? "months" : "quarters");
  // It opens on what goes on today.
  const box = useRef<HTMLDivElement>(null);
  const line = useRef<HTMLElement>(null);
  useEffect(() => {
    const [b, l] = [box.current!, line.current!];
    const names = b.querySelector(".gantt-name")!.getBoundingClientRect().width;
    const middle = b.getBoundingClientRect().left + (b.clientWidth + (document.dir === "rtl" ? -names : names)) / 2;
    b.scrollLeft += l.getBoundingClientRect().left - middle;
  }, [zoom, from, to]);
  const at = (day: number) => `${((day - from) * 100) / (to - from)}%`;
  const rows: [node: EpicNode, depth: number][] = [];
  const add = (nodes: EpicNode[], depth: number) => nodes.forEach((n) => { rows.push([n, depth]); if (!folded.includes(n.epic.id)) add(n.children, depth + 1); });
  add(treeOf(epics), 0);
  const bar = (epic: Epic) => {
    if (!epic.start_date && !epic.due_date) return <span className="gantt-none muted">{t("No dates")}</span>;
    const start = epic.start_date ? dayOf(epic.start_date) : from;
    const end = epic.due_date ? dayOf(epic.due_date) + 1 : to;
    const { done, total, pct } = progressOf(epic);
    const closed = epic.state === "closed";
    const text = [epic.title, whenOf(epic), total ? t("{done} of {total} done", { done, total }) : ""].filter(Boolean).join(" · ");
    return (
      <>
        <Link to={epicPath(epic)} title={text} aria-label={text} className={`gantt-bar${closed ? " closed" : ""}${epic.start_date ? "" : " no-start"}${epic.due_date ? "" : " no-end"}`} style={{ insetInlineStart: at(start), width: `${((end - start) * 100) / (to - from)}%` }}>
          <span style={{ width: `${closed ? 100 : pct}%` }}>{closed && <FiCheck aria-hidden />}</span>
        </Link>
        {epic.due_date && total > 0 && <span className="gantt-count muted" style={{ insetInlineStart: at(end) }} aria-hidden>{done}/{total}{!closed && end <= now && <b className="danger-text"> · {t("Late")}</b>}</span>}
      </>
    );
  };
  return (
    <section className="gantt-box">
      <div className="toolbar"><span className="legend-dots muted"><i className="dot-done" /> {t("Done")} <i className="dot-left" /> {t("To do")} <i className="dot-closed" /> {t("Closed")}</span>
        <span className="push" /><Select<Zoom> aria-label={t("Scale")} value={zoom} onChange={setZoom} options={[["weeks", t("Weeks")], ["months", t("Months")], ["quarters", t("Quarters")]]} /></div>
      <div ref={box} className="gantt" role="region" aria-label={t("Roadmap")} tabIndex={0}>
        <div className="gantt-in" style={{ minWidth: `calc(var(--names) + ${Math.round((to - from) * widths[zoom])}px)` }}>
          <div className="gantt-row gantt-head"><div className="gantt-name">{t("Epic")}</div><div className="gantt-track">{ticksOf(zoom, from, to).map(([d, text]) => <span key={d} style={{ insetInlineStart: at(d) }}>{text}</span>)}</div></div>
          <div className="gantt-grid" aria-hidden>{ticksOf(zoom, from, to).map(([d]) => <i key={d} style={{ insetInlineStart: at(d) }} />)}<i ref={line} className="now" title={isoOf(now)} style={{ insetInlineStart: at(now) }}><span>{t("Today")}</span></i></div>
          {rows.map(([{ epic, children }, depth]) => (
            <div className="gantt-row" key={epic.id}>
              <div className="gantt-name" style={{ "--depth": depth } as CSSProperties}>
                {children.length ? <button type="button" className="icon-btn" aria-expanded={!folded.includes(epic.id)} aria-label={t("Show the epics inside")} onClick={() => setFolded((l) => (l.includes(epic.id) ? l.filter((x) => x !== epic.id) : [...l, epic.id]))}>{folded.includes(epic.id) ? <FiChevronRight /> : <FiChevronDown />}</button> : <span className="fold" />}
                <Link className="ellipsis" to={epicPath(epic)} title={epic.title}>{epic.title}</Link>
              </div>
              <div className="gantt-track">{bar(epic)}</div>
            </div>
          ))}
        </div>
      </div>
    </section>
  );
}
