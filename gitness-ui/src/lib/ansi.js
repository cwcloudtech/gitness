// Reads the log of a job as it comes: colors, sections, and lines rewritten with \r.

const CSI = /\u001b\[([0-9;?]*)([A-Za-z])/y;
const SECTION = /section_(start|end):(\d+):([\w.-]+)(?:\[([^\]]*)\])?\r?/y;

const cube = (n) => {
  if (n < 16) return null;
  if (n >= 232) return `rgb(${Array(3).fill(8 + (n - 232) * 10)})`;
  const v = (x) => (x ? 55 + x * 40 : 0);
  return `rgb(${[v(Math.floor((n - 16) / 36)), v(Math.floor((n - 16) / 6) % 6), v((n - 16) % 6)]})`;
};

export class AnsiLog {
  constructor() {
    this.lines = [];
    this.style = {};
    this.rest = "";
    this.stack = []; // the open sections
    this.sections = {}; // name → {start, end, collapsed}
    this.newLine();
  }

  newLine() {
    this.line = { n: this.lines.length + 1, parts: [], in: this.stack.map((s) => s) };
    this.lines.push(this.line);
  }

  write(text) {
    if (!text) return;
    if (this.clear) {
      // After a \r, the new text replaces the line.
      this.line.parts = [];
      this.clear = false;
    }
    const last = this.line.parts.at(-1);
    if (last && last.style === this.style) last.text += text;
    else this.line.parts.push({ text, style: this.style });
  }

  sgr(codes) {
    const s = { ...this.style };
    const list = codes.split(";").map(Number);
    for (let i = 0; i < list.length; i++) {
      const c = list[i];
      if (c === 0) Object.keys(s).forEach((k) => delete s[k]);
      else if (c === 1) s.bold = true;
      else if (c === 2) s.dim = true;
      else if (c === 3) s.italic = true;
      else if (c === 4) s.underline = true;
      else if (c === 22) delete s.bold, delete s.dim;
      else if (c === 23) delete s.italic;
      else if (c === 24) delete s.underline;
      else if (c === 39) delete s.fg, delete s.fgRgb;
      else if (c === 49) delete s.bg, delete s.bgRgb;
      else if (c === 38 || c === 48) {
        const k = c === 38 ? "fg" : "bg";
        delete s[k], delete s[`${k}Rgb`];
        if (list[i + 1] === 5) {
          const n = list[i + 2];
          if (n < 16) s[k] = n;
          else s[`${k}Rgb`] = cube(n);
          i += 2;
        } else if (list[i + 1] === 2) {
          s[`${k}Rgb`] = `rgb(${list.slice(i + 2, i + 5)})`;
          i += 4;
        }
      } else if (c >= 30 && c <= 37) (s.fg = c - 30), delete s.fgRgb;
      else if (c >= 90 && c <= 97) (s.fg = c - 82), delete s.fgRgb;
      else if (c >= 40 && c <= 47) (s.bg = c - 40), delete s.bgRgb;
      else if (c >= 100 && c <= 107) (s.bg = c - 92), delete s.bgRgb;
    }
    this.style = s;
  }

  section(kind, time, name, options) {
    if (kind === "start") {
      this.sections[name] = { start: Number(time), collapsed: /collapsed=true/.test(options || "") };
      // The text after the mark is the title: it stays visible, the lines below are inside.
      this.line.section = name;
      this.stack = [...this.stack, name];
    } else if (this.sections[name]) {
      this.sections[name].end = Number(time);
      this.stack = this.stack.filter((s) => s !== name);
      this.line.in = [...this.stack];
    }
  }

  push(chunk) {
    const text = this.rest + chunk;
    this.rest = "";
    let i = 0;
    while (i < text.length) {
      const c = text[i];
      if (c === "\n") {
        this.clear = false;
        this.newLine();
        i++;
      } else if (c === "\r") {
        this.clear = text[i + 1] !== "\n";
        i++;
      } else if (c === "\u001b") {
        CSI.lastIndex = i;
        const m = CSI.exec(text);
        if (m) {
          if (m[2] === "m") this.sgr(m[1]);
          else if (m[2] === "K" && this.clear) (this.line.parts = []), (this.clear = false);
          i += m[0].length;
        } else if (text.length - i < 32 && !/[\n]/.test(text.slice(i))) {
          this.rest = text.slice(i); // cut in the middle: the end comes with the next chunk
          return this;
        } else i++;
      } else {
        if (text.startsWith("section_", i)) {
          SECTION.lastIndex = i;
          const m = SECTION.exec(text);
          if (m) {
            this.section(m[1], m[2], m[3], m[4]);
            i += m[0].length;
            continue;
          }
          if (!text.includes("\n", i) && text.length - i < 200) {
            this.rest = text.slice(i);
            return this;
          }
        }
        const next = text.slice(i + 1).search(/[\n\r\u001b]|section_(?:start|end):/);
        const end = next < 0 ? text.length : i + 1 + next;
        this.write(text.slice(i, end));
        i = end;
      }
    }
    return this;
  }
}

export const partClass = (s) =>
  [s.fg != null && `fg-${s.fg}`, s.bg != null && `bg-${s.bg}`, s.bold && "b", s.dim && "dim", s.italic && "i", s.underline && "u"].filter(Boolean).join(" ");
