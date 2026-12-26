/** A line of a diff, or the head of a hunk with what is hidden before it. */
export interface DiffLine {
  kind: "hunk" | "add" | "del" | "same" | "note";
  text: string;
  old?: number;
  new?: number;
  gap?: number;
  from?: number;
  hidden?: number;
  last?: boolean;
}
/** How many lines are shown at the start and at the end of each gap. */
export type Opened = Record<number, [start: number, end: number]>;

/** Reads the text of a diff: [{kind: "hunk"|"add"|"del"|"same"|"note", old, new, text}] */
export const parseDiff = (text?: string | null) => {
  const out: DiffLine[] = [];
  let o = 0;
  let n = 0;
  const lines = (text || "").split("\n");
  if (lines.at(-1) === "") lines.pop();
  for (const line of lines) {
    const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)/.exec(line);
    if (hunk) {
      // An empty side is counted from the line before it.
      o = Number(hunk[1]) + (hunk[2] === "0" ? 1 : 0);
      n = Number(hunk[3]) + (hunk[4] === "0" ? 1 : 0);
      out.push({ kind: "hunk", text: line, old: o, new: n });
    } else if (line[0] === "+") out.push({ kind: "add", new: n++, text: line.slice(1) });
    else if (line[0] === "-") out.push({ kind: "del", old: o++, text: line.slice(1) });
    else if (line[0] === "\\") out.push({ kind: "note", text: line.slice(2) });
    else if (n) out.push({ kind: "same", old: o++, new: n++, text: line.slice(1) });
  }
  return out;
};

export const countDiff = (text?: string | null) => {
  let add = 0;
  let del = 0;
  for (const { kind } of parseDiff(text)) {
    if (kind === "add") add++;
    else if (kind === "del") del++;
  }
  return { add, del };
};

/** The two columns: the removed lines face the added ones. */
export const sideBySide = (lines: DiffLine[]) => {
  const rows: [DiffLine | undefined, DiffLine | undefined][] = [];
  for (let i = 0; i < lines.length; ) {
    if (lines[i].kind !== "add" && lines[i].kind !== "del") {
      rows.push([lines[i], lines[i]]);
      i++;
      continue;
    }
    const del: DiffLine[] = [];
    const add: DiffLine[] = [];
    while (lines[i]?.kind === "del") del.push(lines[i++]);
    while (lines[i]?.kind === "add") add.push(lines[i++]);
    for (let j = 0; j < Math.max(del.length, add.length); j++) rows.push([del[j], add[j]]);
  }
  return rows;
};

/** The lines before a hunk, or after the last one, which a diff shows at each click. */
export const STEP = 20;

/**
 * Adds to a diff the lines it leaves out. `content` is the new file, by line (null until it's read), and
 * `open` says how many lines to show at the start and at the end of each gap: {gap: [start, end]}.
 * The rows of the hunks get `gap`, the number of lines still `hidden`, the first one (`from`), and `last` for
 * the end of the file.
 */
export const unfold = (lines: DiffLine[], content: string[] | null | undefined, open: Opened) => {
  const out: DiffLine[] = [];
  let gap = 0;
  let old = 1; // The first lines not shown yet.
  let next = 1;
  const show = (from: number, to: number) => {
    for (let n = from; n < to; n++) out.push({ kind: "same", old: n - next + old, new: n, text: content![n - 1] });
  };
  const fill = (to: number, row: DiffLine) => {
    const hidden = to - next;
    const [start, end] = (content && hidden && open[gap]) || [0, 0];
    if (hidden && start + end >= hidden) show(next, to);
    else {
      show(next, next + start);
      out.push({ ...row, gap, from: next + start, hidden: hidden - start - end });
      show(to - end, to);
    }
    gap++;
  };
  for (const line of lines) {
    if (line.kind === "hunk") {
      fill(line.new!, line);
      old = line.old!;
      next = line.new!;
    } else {
      out.push(line);
      if (line.old) old = line.old + 1;
      if (line.new) next = line.new + 1;
    }
  }
  // Git gives 3 lines after a change: with less, it's the end of the file.
  const atEnd = lines.slice(-3).some((l) => l.kind !== "same");
  if (!atEnd && (!content || content.length >= next)) fill(content ? content.length + 1 : Infinity, { kind: "hunk", text: "", last: true });
  return out;
};

/** What to open, as unfold wants it, to show the lines `pins` of the new file with 3 lines around. */
export const opening = (lines: DiffLine[], pins: number[]) => {
  const open: Opened = {};
  for (const { gap = 0, from = 0, hidden = 0 } of unfold(lines, null, {}).filter((l) => l.hidden))
    for (const pin of pins.filter((n) => n >= from && n < from + hidden)) {
      const start = pin - from + 4;
      const end = from + hidden - pin + 3;
      const old = open[gap] || [0, 0];
      open[gap] = start <= end ? [Math.max(old[0], start), old[1]] : [old[0], Math.max(old[1], end)];
    }
  return open;
};
