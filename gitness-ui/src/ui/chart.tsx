import { useLayoutEffect, useRef, useState } from "react";
import type { PointerEvent } from "react";
import { tn } from "../i18n";
import { nameOf, roundTop, tickOf, valuesOf } from "../lib/activity";
import type { DayCount, Scale } from "../lib/activity";

const LEFT = 36;
const RIGHT = 12;
const TOP = 10;
const BOTTOM = 24;

interface CommitChartProps {
  label: string;
  scale: Scale;
  days: DayCount[];
  max?: number;
  height?: number;
  onPick?: (first: number, last: number) => void;
}

/** The commits along the time, as an area. `max` is the top shared by several charts; `onPick(first, last)` lets a part be selected. */
export function CommitChart({ label, scale, days, max, height = 160, onPick }: CommitChartProps) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const [at, setAt] = useState<number | null>(null);
  const [from, setFrom] = useState<number | null>(null);
  useLayoutEffect(() => {
    const watch = new ResizeObserver(([entry]) => setWidth(Math.floor(entry.contentRect.width)));
    watch.observe(box.current!);
    return () => watch.disconnect();
  }, []);

  const values = valuesOf(scale, days);
  const top = roundTop(max ?? Math.max(...values));
  const last = values.length - 1;
  const inner = Math.max(width - LEFT - RIGHT, 1);
  const x = (i: number) => LEFT + (i / last) * inner;
  const y = (n: number) => TOP + (1 - n / top) * (height - TOP - BOTTOM);
  const line = values.map((n, i) => `${i ? "L" : "M"}${x(i).toFixed(1)} ${y(n).toFixed(1)}`).join("");
  const count = Math.max(1, Math.min(last, Math.floor(inner / 110)));
  const ticks = [...new Set(Array.from({ length: count + 1 }, (_, i) => Math.round((i / count) * last)))];

  const indexAt = (e: PointerEvent) => Math.min(last, Math.max(0, Math.round(((e.clientX - box.current!.getBoundingClientRect().left - LEFT) / inner) * last)));
  const move = (e: PointerEvent) => setAt(indexAt(e));
  const drop = (e: PointerEvent) => {
    const to = indexAt(e);
    setFrom(null);
    if (from !== null && to !== from) onPick?.(Math.min(from, to), Math.max(from, to));
  };
  return (
    <div className={`chart ${onPick ? "chart-pick" : ""}`} ref={box} style={{ height }} onPointerMove={move} onPointerLeave={() => from === null && setAt(null)} onPointerCancel={() => { setFrom(null); setAt(null); }}
      onPointerDown={onPick && ((e) => { if (e.button) return; e.currentTarget.setPointerCapture(e.pointerId); setFrom(indexAt(e)); move(e); })} onPointerUp={onPick && drop}>
      {width > 0 && (
        <svg width={width} height={height} role="img" aria-label={label}>
          {[0, top / 2, top].map((n) => <g key={n}><line className="chart-grid" x1={LEFT} x2={width - RIGHT} y1={y(n)} y2={y(n)} /><text x={LEFT - 6} y={y(n)} dy="0.32em" textAnchor="end">{n.toLocaleString()}</text></g>)}
          {ticks.map((i, n) => <text key={i} x={x(i)} y={height - 6} textAnchor={n === 0 ? "start" : n === ticks.length - 1 ? "end" : "middle"}>{tickOf(scale, i)}</text>)}
          <path className="chart-area" d={`${line}L${x(last)} ${y(0)}L${x(0)} ${y(0)}Z`} />
          <path className="chart-line" d={line} />
          {from !== null && at !== null && <rect className="chart-range" x={x(Math.min(from, at))} width={Math.abs(x(at) - x(from))} y={TOP} height={height - TOP - BOTTOM} />}
          {at !== null && at <= last && <><line className="chart-cross" x1={x(at)} x2={x(at)} y1={TOP} y2={y(0)} /><circle className="chart-dot" cx={x(at)} cy={y(values[at])} r="4" /></>}
        </svg>
      )}
      {at !== null && at <= last && (
        <div className="chart-tip" style={x(at) > width / 2 ? { right: width - x(at) + 10 } : { left: x(at) + 10 }}><strong>{tn(values[at], "{n} commit", "{n} commits")}</strong><span className="muted">{nameOf(scale, at)}</span></div>
      )}
    </div>
  );
}
