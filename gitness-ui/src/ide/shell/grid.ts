import { restyle } from "../../lib/ansi";
import type { Style } from "../../lib/ansi";
import type { Size } from "./cli.worker";

/** What is at a place. text is empty on the second half of a wide one. */
interface Cell {
  text: string;
  style: Style;
}
export interface Part {
  text: string;
  style: Style;
  /** How many places it takes, when the font may not agree. */
  width?: number;
}
export interface Row {
  cells: Cell[];
  version: number;
}

const PLAIN: Style = {};
const EMPTY: Cell = { text: " ", style: PLAIN };
// A CSI, an OSC, any other sequence, or some text.
const PIECE = /\u001b\[([0-9;?<>=]*)([@-~])|\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)|\u001b[^[\]]|[^\u001b]+/y;
const WIDE = /^(?:\p{Emoji_Presentation}|.\ufe0f|[\u1100-\u115f\u2e80-\u303e\u3041-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6\u{20000}-\u{3fffd}])/u;
const signs = new Intl.Segmenter(undefined, { granularity: "grapheme" });

/** The whole screen of a program: it writes anywhere on it, with the sequences of a terminal. */
export class Grid {
  rows: Row[] = [];
  private x = 0;
  private y = 0;
  private style = PLAIN;
  private rest = "";

  constructor(private size: Size) {
    this.resize(size);
  }

  /** The program draws it again. */
  resize(size: Size) {
    this.size = size;
    this.rows = Array.from({ length: size.rows }, (_, y) => ({ version: (this.rows[y]?.version ?? 0) + 1, cells: Array.from({ length: size.columns }, (_, x) => this.rows[y]?.cells[x] ?? EMPTY) }));
  }

  private erase(y: number, from: number, to: number) {
    const row = this.rows[y];
    if (!row) return;
    row.cells.fill(this.style.bg != null || this.style.bgRgb ? { text: " ", style: this.style } : EMPTY, from, to);
    row.version++;
  }

  private csi(codes: string, kind: string) {
    const n = codes.split(";").map(Number);
    const by = n[0] || 1;
    const { columns, rows } = this.size;
    const at = (x: number, y: number) => {
      this.x = Math.max(0, Math.min(x, columns - 1));
      this.y = Math.max(0, Math.min(y, rows - 1));
    };
    if (kind === "m") this.style = /[1-9]/.test(codes) ? restyle(this.style, codes) : PLAIN;
    else if (kind === "H" || kind === "f") at((n[1] || 1) - 1, by - 1);
    else if (kind === "G") at(by - 1, this.y);
    else if (kind === "A") at(this.x, this.y - by);
    else if (kind === "B") at(this.x, this.y + by);
    else if (kind === "C") at(this.x + by, this.y);
    else if (kind === "D") at(this.x - by, this.y);
    else if (kind === "K") this.erase(this.y, n[0] ? 0 : this.x, n[0] === 1 ? this.x + 1 : columns);
    else if (kind === "J" && n[0] < 3) {
      if (n[0] !== 2) this.erase(this.y, n[0] ? 0 : this.x, n[0] ? this.x + 1 : columns);
      for (let y = n[0] ? 0 : this.y + 1; y < (n[0] === 1 ? this.y : rows); y++) this.erase(y, 0, columns);
    }
  }

  private put(text: string) {
    for (const { segment } of signs.segment(text)) {
      if (segment === "\r" || segment === "\r\n") this.x = 0;
      if (segment === "\n" || segment === "\r\n") this.y = Math.min(this.y + 1, this.size.rows - 1);
      if (segment < " ") continue;
      const row = this.rows[this.y];
      if (this.x >= this.size.columns) continue;
      row.cells[this.x++] = { text: segment, style: this.style };
      if (WIDE.test(segment) && this.x < this.size.columns) row.cells[this.x++] = { text: "", style: this.style };
      row.version++;
    }
  }

  push(chunk: string) {
    const text = this.rest + chunk;
    this.rest = "";
    let at = 0;
    while (at < text.length) {
      PIECE.lastIndex = at;
      const m = PIECE.exec(text);
      if (!m) {
        this.rest = text.slice(at); // cut in the middle
        return;
      }
      if (m[2]) this.csi(m[1], m[2]);
      else if (m[0][0] !== "\u001b") this.put(m[0]);
      at = PIECE.lastIndex;
    }
  }
}

/** A row, with the places of the same style together. The signs which other fonts may have keep their width. */
export const partsOf = (row: Row) => {
  const parts: Part[] = [];
  let odd = false;
  row.cells.forEach(({ text, style }, i) => {
    const last = parts.at(-1);
    if (!text) {
      if (last?.width) last.width++;
      return;
    }
    const strange = text > "\u024f";
    const alone = strange && row.cells[i + 1]?.text === "";
    if (last && last.style === style && odd === strange && !alone && !(last.width && last.text.length !== last.width)) {
      last.text += text;
      if (last.width) last.width++;
    } else parts.push({ text, style, ...(strange && { width: 1 }) });
    odd = strange;
  });
  return parts;
};
