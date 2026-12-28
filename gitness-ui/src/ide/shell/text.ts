// The regular expressions of grep and sed, and the script of sed.

const CLASSES: Record<string, string> = { alpha: "a-zA-Z", digit: "0-9", alnum: "a-zA-Z0-9", upper: "A-Z", lower: "a-z", space: "\\s", blank: " \\t", punct: "!-\\/:-@\\[-`{-~", xdigit: "0-9A-Fa-f", word: "\\w", cntrl: "\\x00-\\x1f", print: "\\x20-\\x7e", graph: "\\x21-\\x7e" };

/** A basic or extended regular expression (POSIX, with what GNU adds) in the ones of JavaScript. */
export const toRegExp = (source: string, { extended = false, flags = "" } = {}) => {
  let out = "";
  for (let i = 0; i < source.length; i++) {
    const c = source[i];
    if (c === "[") {
      let j = i + 1;
      let set = "[";
      if (source[j] === "^") (set += "^"), j++;
      if (source[j] === "]") (set += "\\]"), j++;
      for (; j < source.length && source[j] !== "]"; j++) {
        const name = /^\[:(\w+):\]/.exec(source.slice(j));
        if (name && CLASSES[name[1]]) (set += CLASSES[name[1]]), (j += name[0].length - 1);
        else if (source[j] === "\\" && /[ntrfvwsdWSD\]\\]/.test(source[j + 1] || "")) set += source[j] + source[++j];
        else set += /[[\\]/.test(source[j]) ? `\\${source[j]}` : source[j];
      }
      if (j >= source.length) throw new Error("unterminated [");
      out += `${set}]`;
      i = j;
    } else if (c === "\\") {
      const next = source[++i];
      if (next === undefined) throw new Error("trailing backslash (\\)");
      if (next === "<" || next === ">") out += "\\b";
      else if (!extended && "(){}|+?".includes(next)) out += next;
      else out += `\\${next}`;
    } else if (!extended && "(){}|+?".includes(c)) out += `\\${c}`;
    // At the start, a star is only a star.
    else if (c === "*" && /^$|(^|[^\\])[(|]$|^\^$/.test(out)) out += "\\*";
    else out += c;
  }
  return new RegExp(out, flags);
};

export const escaped = (text: string) => text.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");

/** A text which every match of an expression has, to look only in the files with it. */
export const surely = ({ source }: RegExp) => {
  let best = "";
  let now = "";
  const cut = () => {
    if (now.length > best.length) best = now;
    now = "";
  };
  for (let i = 0; i < source.length; i++) {
    const c = source[i];
    if (c === "|") return "";
    if (c === "\\" && /\W/.test(source[i + 1])) now += source[++i];
    else if (c === "\\") cut(), i++;
    else if (c === "[" || c === "(") {
      cut();
      for (let depth = 0; i < source.length; i++) {
        if (source[i] === "\\") i++;
        else if (source[i] === "[" ) while (source[++i] !== "]") i += source[i] === "\\" ? 1 : 0;
        else if (source[i] === "(") depth++;
        else if (source[i] === ")") depth--;
        if (depth <= 0) break;
      }
    } else if ("*?{".includes(c)) {
      // The character before may be absent.
      now = now.slice(0, -1);
      cut();
      if (c === "{") i = source.indexOf("}", i);
    } else if ("+.^$".includes(c)) cut();
    else now += c;
  }
  cut();
  return best.length > 2 ? best : "";
};

/** The lines of a text, and if the last one has its end. */
export const linesOf = (text: string) => {
  const lines = text.split("\n");
  const ended = lines.at(-1) === "";
  if (ended) lines.pop();
  return { lines, ended };
};

// --- sed ---

type Address = { line: number } | { last: true } | { re: RegExp | null } | { step: [number, number] } | { more: number };
interface Step {
  from?: Address;
  to?: Address;
  not: boolean;
  name: string;
  re?: RegExp | null;
  text: string;
  global?: boolean;
  nth?: number;
  print?: boolean;
  /** Where the end of the block, or the label, is. */
  jump: number;
  /** The end of the range which it's in. */
  until?: number;
  inside?: boolean;
}

export const parseSed = (script: string, extended: boolean) => {
  const steps: Step[] = [];
  const blocks: number[] = [];
  const labels = new Map<string, number>();
  let i = 0;
  const wrong = (why: string) => new Error(`-e expression #1, char ${i + 1}: ${why}`);
  const blanks = (re = /[\s;]/) => {
    while (i < script.length && re.test(script[i])) i++;
  };
  /** Up to a delimiter, which a backslash protects. */
  const until = (end: string, regexp: boolean) => {
    let out = "";
    let set = false;
    for (; i < script.length; i++) {
      const c = script[i];
      if (c === "\\" && i + 1 < script.length) {
        const next = script[++i];
        out += next === end && !/[(){}|+?.*^$[\]&\d]/.test(end) ? next : next === "n" && regexp ? "\\n" : `\\${next}`;
      } else if (c === end && !set) {
        i++;
        return out;
      } else {
        if (regexp && c === "[") set = true;
        else if (c === "]" && !/\[\^?$/.test(out)) set = false;
        out += c;
      }
    }
    throw wrong("unterminated expression");
  };
  const expression = (source: string, flags = "") => (source ? toRegExp(source, { extended, flags }) : null);
  const address = (): Address | undefined => {
    const c = script[i];
    const digits = /^\d+/.exec(script.slice(i))?.[0];
    if (digits) {
      i += digits.length;
      const step = /^~(\d+)/.exec(script.slice(i));
      if (!step) return { line: Number(digits) };
      i += step[0].length;
      return { step: [Number(digits), Number(step[1])] };
    }
    if (c === "$") return i++, { last: true };
    if (c === "+") {
      const n = /^\+(\d+)/.exec(script.slice(i));
      if (!n) throw wrong("expected a number after +");
      i += n[0].length;
      return { more: Number(n[1]) };
    }
    if (c !== "/" && c !== "\\") return undefined;
    if (c === "\\") i++;
    const end = script[i++];
    const source = until(end, true);
    const flags = script[i] === "I" ? (i++, "i") : "";
    return { re: expression(source, flags) };
  };
  for (blanks(); i < script.length; blanks()) {
    if (script[i] === "#") {
      while (i < script.length && script[i] !== "\n") i++;
      continue;
    }
    const step: Step = { not: false, name: "", text: "", jump: 0 };
    step.from = address();
    blanks(/\s/);
    if (step.from && script[i] === ",") {
      i++;
      blanks(/\s/);
      step.to = address();
      if (!step.to) throw wrong("unexpected `,'");
      blanks(/\s/);
    }
    while (script[i] === "!" || (step.not && script[i] === " ")) (step.not = true), i++;
    step.name = script[i++] || "";
    if (step.name === "{") blocks.push(steps.length);
    else if (step.name === "}") {
      const open = blocks.pop();
      if (open === undefined) throw wrong("unexpected `}'");
      steps[open].jump = steps.length;
    } else if (step.name === "s") {
      const end = script[i++];
      const source = until(end, true);
      step.text = until(end, false);
      const flags = /^[gpiImM\d]*/.exec(script.slice(i))![0];
      i += flags.length;
      step.global = flags.includes("g");
      step.print = flags.includes("p");
      step.nth = Number(/\d+/.exec(flags)?.[0] || 1);
      step.re = expression(source, `${/i/i.test(flags) ? "i" : ""}${/m/i.test(flags) ? "m" : ""}`);
    } else if (step.name === "y") {
      const end = script[i++];
      const from = until(end, false);
      step.text = JSON.stringify([from, until(end, false)].map((x) => [...x.replace(/\\n/g, "\n").replace(/\\(.)/g, "$1")]));
      const [a, b] = JSON.parse(step.text) as string[][];
      if (a.length !== b.length) throw wrong("strings for `y' command are different lengths");
    } else if ("aic".includes(step.name) && step.name) {
      blanks(/[ \t]/);
      if (script[i] === "\\") {
        i++;
        blanks(/[ \t]/);
        if (script[i] === "\n") i++;
      }
      let text = "";
      for (; i < script.length && script[i] !== "\n"; i++) {
        if (script[i] === "\\" && i + 1 < script.length) text += script[++i] === "t" ? "\t" : script[i];
        else text += script[i];
      }
      step.text = text;
    } else if (":bt".includes(step.name) && step.name) {
      blanks(/[ \t]/);
      step.text = /^[^\s;}]*/.exec(script.slice(i))![0];
      i += step.text.length;
      if (step.name === ":") labels.set(step.text, steps.length);
    } else if (step.name === "q" || step.name === "Q") {
      blanks(/[ \t]/);
      const code = /^\d*/.exec(script.slice(i))![0];
      i += code.length;
      step.nth = Number(code || 0);
    } else if (!step.name || !"pPdDnNhHgGx=".includes(step.name)) throw wrong(step.name ? `unknown command: \`${step.name}'` : "missing command");
    blanks(/[ \t]/);
    if (i < script.length && !/[;\n}#]/.test(script[i]) && !"{}".includes(step.name)) throw wrong(`unknown option to \`${step.name}'`);
    steps.push(step);
  }
  if (blocks.length) throw wrong("unmatched `{'");
  for (const step of steps) {
    if (!"bt".includes(step.name)) continue;
    const to = step.text ? labels.get(step.text) : steps.length;
    if (to === undefined) throw new Error(`can't find label for jump to \`${step.text}'`);
    step.jump = to;
  }
  return steps;
};

/** What the text of a replacement becomes for a match. */
const filled = (text: string, m: RegExpExecArray) => {
  let out = "";
  let all = "";
  let once = "";
  const put = (x: string) => {
    if (!x) return;
    x = all === "U" ? x.toUpperCase() : all === "L" ? x.toLowerCase() : x;
    if (once) x = (once === "u" ? x[0].toUpperCase() : x[0].toLowerCase()) + x.slice(1);
    once = "";
    out += x;
  };
  for (let i = 0; i < text.length; i++) {
    if (text[i] === "&") put(m[0]);
    else if (text[i] !== "\\") put(text[i]);
    else {
      const c = text[++i];
      if (/\d/.test(c)) put(m[Number(c)] ?? "");
      else if (c === "U" || c === "L") all = c;
      else if (c === "E") all = "";
      else if (c === "u" || c === "l") once = c;
      else put(c === "n" ? "\n" : c === "t" ? "\t" : c);
    }
  }
  return out;
};

/** Runs a script on a text. */
export const sed = (script: Step[], input: string, quiet: boolean) => {
  const steps = script.map((x) => ({ ...x }));
  const { lines, ended } = linesOf(input);
  const out: string[] = [];
  let hold = "";
  let last: RegExp | null = null;
  let n = 0;
  let code = 0;
  let quit = false;
  // The first line of a cycle which D starts again.
  let kept: string | null = null;
  // From 0: the first line can also be the last one.
  for (const s of steps) {
    s.inside = !!s.from && !!s.to && "line" in s.from && s.from.line === 0;
    s.until = undefined;
  }
  while ((n < lines.length || kept !== null) && !quit) {
    let space: string = kept ?? lines[n++];
    kept = null;
    let show = !quiet;
    let replaced = false;
    const after: string[] = [];
    const hit = (a: Address) => {
      if ("line" in a) return a.line === n;
      if ("last" in a) return n === lines.length;
      if ("step" in a) return a.step[1] ? n >= a.step[0] && (n - a.step[0]) % a.step[1] === 0 : n === a.step[0];
      if ("more" in a) return false;
      last = a.re ?? last;
      return !!last && last.test(space);
    };
    const chosen = (s: Step) => {
      if (!s.from) return true;
      if (!s.to) return hit(s.from);
      if (s.inside) {
        const end = s.until !== undefined ? n >= s.until : hit(s.to);
        if (end) s.inside = false;
        return s.until === undefined || n <= s.until;
      }
      if (!hit(s.from)) return false;
      s.until = "line" in s.to ? s.to.line : "more" in s.to ? n + s.to.more : undefined;
      s.inside = s.until === undefined ? n < lines.length : s.until > n;
      return true;
    };
    let turns = 0;
    for (let i = 0; i < steps.length; i++) {
      const s = steps[i];
      if (++turns > 1e6) throw new Error("the script doesn't end");
      if (chosen(s) === s.not) {
        if (s.name === "{") i = s.jump;
        continue;
      }
      if (s.name === "s") {
        const re: RegExp | null = s.re ?? last;
        if (!re) throw new Error("no previous regular expression");
        last = re;
        const every = new RegExp(re.source, `${re.flags.replace("g", "")}g`);
        let count = 0;
        let from = 0;
        let made = "";
        let end = -1;
        for (let m = every.exec(space); m; m = every.exec(space)) {
          // Nothing, just after a match, isn't another one.
          if (!m[0] && m.index === end) {
            every.lastIndex++;
            continue;
          }
          end = m.index + m[0].length;
          if (++count >= s.nth!) {
            made += space.slice(from, m.index) + filled(s.text, m);
            from = m.index + m[0].length;
            replaced = true;
          }
          if (!m[0]) every.lastIndex++;
          if (count >= s.nth! && !s.global) break;
        }
        if (count >= s.nth!) {
          space = made + space.slice(from);
          if (s.print) out.push(space);
        }
      } else if (s.name === "y") {
        const [a, b] = JSON.parse(s.text) as string[][];
        space = [...space].map((x) => (a.includes(x) ? b[a.indexOf(x)] : x)).join("");
      } else if (s.name === "p") out.push(space);
      else if (s.name === "P") out.push(space.split("\n")[0]);
      else if (s.name === "=") out.push(String(n));
      else if (s.name === "a") after.push(s.text);
      else if (s.name === "i") out.push(s.text);
      else if (s.name === "c") {
        if (!s.to || s.not || !s.inside) out.push(s.text);
        show = false;
        break;
      } else if (s.name === "d") {
        show = false;
        break;
      } else if (s.name === "D") {
        show = false;
        if (space.includes("\n")) kept = space.slice(space.indexOf("\n") + 1);
        break;
      } else if (s.name === "n" || s.name === "N") {
        if (n >= lines.length) {
          quit = true;
          break;
        }
        if (s.name === "N") space += `\n${lines[n++]}`;
        else {
          if (!quiet) out.push(space);
          space = lines[n++];
        }
      } else if (s.name === "h") hold = space;
      else if (s.name === "H") hold += `\n${space}`;
      else if (s.name === "g") space = hold;
      else if (s.name === "G") space += `\n${hold}`;
      else if (s.name === "x") [space, hold] = [hold, space];
      else if (s.name === "b") i = s.jump - 1;
      else if (s.name === "t") {
        if (replaced) i = s.jump - 1;
        replaced = false;
      } else if (s.name === "q" || s.name === "Q") {
        quit = true;
        code = s.nth!;
        if (s.name === "Q") show = false;
        break;
      }
    }
    if (show) out.push(space);
    out.push(...after);
  }
  const whole = !ended && n >= lines.length ? "" : "\n";
  return { text: out.length ? out.join("\n") + whole : "", code };
};
