// The words of a command line: quotes, tubes and redirections, as in bash.

export interface Word {
  text: string;
  /** What it matches among the files, when it has a star. */
  glob?: RegExp[];
}
export interface Command {
  words: Word[];
  input?: Word;
  output?: { to: Word; append: boolean };
  /** 2>/dev/null and 2>&1 */
  errors?: "none" | "output";
}
export interface Line {
  /** What decides if it runs, from the one before. */
  when: ";" | "&&" | "||";
  tube: Command[];
}

export const plain = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

export const parse = (line: string): Line[] => {
  const lines: Line[] = [{ when: ";", tube: [{ words: [] }] }];
  let word: { text: string; glob: string; star: boolean } | null = null;
  let next: "" | "in" | "out" | "append" = "";
  const command = () => lines.at(-1)!.tube.at(-1)!;
  const end = () => {
    if (!word) return;
    const made: Word = { text: word.text };
    if (word.star) made.glob = word.glob.split("/").map((x) => new RegExp(`^${x}$`));
    word = null;
    const c = command();
    if (next === "in") c.input = made;
    else if (next) c.output = { to: made, append: next === "append" };
    else c.words.push(made);
    next = "";
  };
  const add = (c: string, quoted: boolean) => {
    word ??= { text: "", glob: "", star: false };
    word.text += c;
    if (!quoted && c === "*") (word.glob += "[^/]*"), (word.star = true);
    else if (!quoted && c === "?") (word.glob += "[^/]"), (word.star = true);
    else word.glob += plain(c);
  };
  const cut = (what: string) => {
    end();
    if (next || !command().words.length) throw new Error(`syntax error near unexpected token \`${what}'`);
  };
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    const rest = line.slice(i);
    if (c === "'" || c === '"') {
      word ??= { text: "", glob: "", star: false };
      let j = i + 1;
      for (; j < line.length && line[j] !== c; j++) {
        if (c === '"' && line[j] === "\\" && /["\\$`]/.test(line[j + 1] || "")) j++;
        else if (c === '"' && (line[j] === "`" || line.startsWith("$(", j))) throw new Error("the substitution of commands isn't in this shell");
        add(line[j], true);
      }
      if (j >= line.length) throw new Error(`unexpected end of the line, looking for ${c}`);
      i = j;
    } else if (c === "\\") {
      if (++i < line.length && line[i] !== "\n") add(line[i], true);
    } else if (c === "`" || rest.startsWith("$(")) throw new Error("the substitution of commands isn't in this shell");
    else if (c === "#" && !word) break;
    else if (/^2>(&1|\s*\/dev\/null)/.test(rest) && !word) {
      const [all, to] = /^2>(&1|\s*\/dev\/null)/.exec(rest)!;
      command().errors = to === "&1" ? "output" : "none";
      i += all.length - 1;
    } else if (rest.startsWith("&&") || rest.startsWith("||")) {
      cut(rest.slice(0, 2));
      lines.push({ when: rest.slice(0, 2) as "&&", tube: [{ words: [] }] });
      i++;
    } else if (c === "|") {
      cut("|");
      lines.at(-1)!.tube.push({ words: [] });
    } else if (c === ";" || c === "\n") {
      if (c === ";") cut(";");
      else end();
      if (command().words.length) lines.push({ when: ";", tube: [{ words: [] }] });
    } else if (c === "&") throw new Error("nothing runs in the background in this shell");
    else if (c === "<" || c === ">") {
      end();
      if (next) throw new Error(`syntax error near unexpected token \`${c}'`);
      next = c === "<" ? "in" : rest.startsWith(">>") ? (i++, "append") : "out";
    } else if (/\s/.test(c)) end();
    else add(c, false);
  }
  end();
  const last = lines.at(-1)!;
  if (next || (!command().words.length && (last.tube.length > 1 || last.when !== ";"))) throw new Error("syntax error: unexpected end of the line");
  return lines.filter((x) => x.tube[0].words.length);
};

export interface Options {
  has: (name: string) => boolean;
  /** The last value of an option, and all of them. */
  get: (name: string) => string | undefined;
  all: (name: string) => string[];
  rest: string[];
  /** What follows -- */
  after?: string[];
}
export class Usage extends Error {}

/** Reads options. `flags` and `values` are the letters without and with a value; `long` gives the letter of the long ones. */
export const options = (args: string[], flags: string, values = "", long: Record<string, string> = {}): Options => {
  const found: [string, string][] = [];
  const rest: string[] = [];
  let after: string[] | undefined;
  for (let i = 0; i < args.length; i++) {
    const arg = args[i];
    const value = (name: string, given?: string) => {
      if (given === undefined && ++i >= args.length) throw new Usage(`option requires an argument -- '${name}'`);
      found.push([name, given ?? args[i]]);
    };
    if (arg === "--") {
      after = args.slice(i + 1);
      break;
    }
    if (arg.startsWith("--")) {
      const [name, given] = [arg.slice(2).split("=")[0], arg.includes("=") ? arg.slice(arg.indexOf("=") + 1) : undefined];
      const letter = long[name];
      if (!letter) throw new Usage(`unrecognized option '--${name}'`);
      if (values.includes(letter)) value(letter, given);
      else found.push([letter, given ?? ""]);
    } else if (/^-\d+$/.test(arg) && values.includes("n")) found.push(["n", arg.slice(1)]);
    else if (arg.startsWith("-") && arg.length > 1) {
      for (let j = 1; j < arg.length; j++) {
        if (values.includes(arg[j])) {
          value(arg[j], arg.slice(j + 1) || undefined);
          break;
        }
        if (!flags.includes(arg[j])) throw new Usage(`invalid option -- '${arg[j]}'`);
        found.push([arg[j], ""]);
      }
    } else rest.push(arg);
  }
  const all = (name: string) => found.filter(([x]) => x === name).map(([, x]) => x);
  return { has: (name) => found.some(([x]) => x === name), get: (name) => all(name).at(-1), all, rest: [...rest, ...(after || [])], after };
};
