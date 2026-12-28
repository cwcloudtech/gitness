// The difference of two texts, written as git does.

interface Line {
  kind: " " | "-" | "+";
  text: string;
  /** Its place in each text, from 0. */
  a: number;
  b: number;
}

/** The shortest way from a to b (Myers). Past `max` changes, everything is replaced. */
const compare = (a: string[], b: string[], max = 2000): Line[] => {
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let end = 0;
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  const n = a.length - start - end;
  const m = b.length - start - end;
  const middle: Line[] = [];
  const add = (kind: Line["kind"], x: number, y: number) => middle.push({ kind, text: kind === "+" ? b[start + y] : a[start + x], a: start + x, b: start + y });
  const steps: Map<number, number>[] = [];
  let far = new Map([[1, 0]]);
  let found = false;
  for (let d = 0; d <= Math.min(max, n + m) && !found; d++) {
    steps.push(far);
    far = new Map(far);
    for (let k = -d; k <= d; k += 2) {
      let x = k === -d || (k !== d && far.get(k - 1)! < far.get(k + 1)!) ? far.get(k + 1)! : far.get(k - 1)! + 1;
      while (x < n && x - k < m && a[start + x] === b[start + x - k]) x++;
      far.set(k, x);
      if (x >= n && x - k >= m) found = true;
      if (found) break;
    }
  }
  if (found) {
    let x = n;
    let y = m;
    for (let d = steps.length - 1; d >= 0; d--) {
      const v = steps[d];
      const k = x - y;
      const before = k === -d || (k !== d && v.get(k - 1)! < v.get(k + 1)!) ? k + 1 : k - 1;
      const px = v.get(before)!;
      const py = px - before;
      while (x > px && y > py && x > 0 && y > 0) add(" ", --x, --y);
      if (d) before === k + 1 ? add("+", x, --y) : add("-", --x, y);
    }
    middle.reverse();
  } else {
    for (let x = 0; x < n; x++) add("-", x, 0);
    for (let y = 0; y < m; y++) add("+", n, y);
  }
  const same = (from: number, count: number, shift: number): Line[] => a.slice(from, from + count).map((text, i) => ({ kind: " ", text, a: from + i, b: from + i + shift }));
  return [...same(0, start, 0), ...middle, ...same(a.length - end, end, b.length - a.length)];
};

const CONTEXT = 3;
const MISSING = "\\ No newline at end of file";

/** The hunks between two texts: "" when they're the same. */
export const hunks = (before: string, after: string) => {
  // The end of the text is part of its last line, so that adding only a line break is a change.
  const split = (text: string) => (text ? text.split(/(?<=\n)/) : []);
  const lines = compare(split(before), split(after));
  const out: string[] = [];
  for (let i = 0; i < lines.length; ) {
    if (lines[i].kind === " ") {
      i++;
      continue;
    }
    const from = Math.max(0, i - CONTEXT);
    let last = i;
    for (let j = i; j < lines.length && j - last <= CONTEXT * 2; j++) if (lines[j].kind !== " ") last = j;
    const part = lines.slice(from, last + 1 + CONTEXT);
    const [a, b] = [part.filter((x) => x.kind !== "+").length, part.filter((x) => x.kind !== "-").length];
    const range = (at: number, n: number) => `${n ? at + 1 : at}${n === 1 ? "" : `,${n}`}`;
    out.push(`@@ -${range(part[0].a, a)} +${range(part[0].b, b)} @@`);
    for (const { kind, text } of part) {
      out.push(kind + text.replace(/\n$/, ""));
      if (!text.endsWith("\n")) out.push(MISSING);
    }
    i = last + 1 + CONTEXT;
  }
  return out.join("\n");
};
