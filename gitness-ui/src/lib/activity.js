// The commits by day, as the charts of the contributors draw them. A day is its number since 1970.
import { locale } from "../i18n";

export const dayOf = (date) => Math.floor(Date.parse(date) / 864e5);
const dateOf = (day) => new Date(day * 864e5);
export const isoOf = (day) => dateOf(day).toISOString().slice(0, 10);

/** The steps of a chart: `of` gives the number of the step of a day, `start` its first day. */
const steps = {
  day: { of: (d) => d, start: (i) => i },
  week: { of: (d) => Math.floor((d - 4) / 7), start: (i) => i * 7 + 4 }, // 1970-01-05 was a Monday
  month: { of: (d) => dateOf(d).getUTCFullYear() * 12 + dateOf(d).getUTCMonth(), start: (i) => Date.UTC(Math.floor(i / 12), i % 12, 1) / 864e5 },
};

/** What the charts of a period share: their step and its number of points. */
export const scaleOf = (from, to) => {
  const first = Math.min(from, to - 6); // a single day would only be a dot
  const name = to - first <= 120 ? "day" : to - first <= 1100 ? "week" : "month";
  const step = steps[name];
  const base = step.of(first);
  return { name, size: step.of(to) - base + 1, indexOf: (d) => step.of(d) - base, startOf: (i) => step.start(base + i) };
};

const sum = (days) => days.reduce((n, [, commits]) => n + commits, 0);
/** [[day, commits]], of the period only when there is one. */
export const within = (days, from = -Infinity, to = Infinity) => {
  const list = days.map((d) => [dayOf(d.date), d.commits]).filter(([d]) => d >= from && d <= to);
  return { days: list, commits: sum(list) };
};

export const valuesOf = (scale, days) => {
  const values = new Array(scale.size).fill(0);
  for (const [day, commits] of days) values[scale.indexOf(day)] += commits;
  return values;
};

/** A round and even top for an axis of whole numbers: its middle is one too. */
export const roundTop = (max) => {
  const unit = 10 ** Math.floor(Math.log10(Math.max(max, 1)));
  return Math.max(2, [1, 2, 4, 6, 8, 10].map((n) => n * unit).find((n) => n >= max));
};

const formats = {
  day: { dateStyle: "medium" }, week: { dateStyle: "medium" }, month: { year: "numeric", month: "long" },
  tickNear: { day: "numeric", month: "short" }, tickFar: { month: "short", year: "numeric" },
};
const format = (day, name) => dateOf(day).toLocaleDateString(locale, { timeZone: "UTC", ...formats[name] });
/** The name of a point: a day, a month, or both ends of a week. */
export const nameOf = (scale, i) => {
  const start = scale.startOf(i);
  return scale.name === "week" ? new Intl.DateTimeFormat(locale, { timeZone: "UTC", ...formats.week }).formatRange(dateOf(start), dateOf(start + 6)) : format(start, scale.name);
};
export const tickOf = (scale, i) => format(scale.startOf(i), scale.name === "month" ? "tickFar" : "tickNear");
