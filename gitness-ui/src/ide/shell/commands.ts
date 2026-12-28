import { cleanPath, dirOf, join, nameOf } from "../workspace";
import type { Entry } from "../workspace";
import type { CodeMatch } from "../../types";
import { git } from "./git";
import { Usage, options, plain } from "./parse";
import { python } from "./python";
import { blue, bold, cyan, dim, green, magenta, paint, yellow } from "./colors";
import type { Io, Program, Shell } from "./shell";
import { escaped, linesOf, parseSed, sed as runSed, surely, toRegExp } from "./text";

const found = paint("1;31");
const byName = (a: Entry, b: Entry) => a.name.localeCompare(b.name, undefined, { numeric: true });
const colored = (e: Entry, name = e.name) => (e.type === "tree" ? blue(name) : e.type === "commit" ? magenta(name) : e.mode === "120000" ? cyan(name) : e.mode === "100755" ? green(name) : name);

/** The texts which a command reads: its files, else what comes from the tube. */
const texts = async (paths: string[], io: Io, shell: Shell, name: string) => {
  if (!paths.length && io.input === null) throw new Usage("no file, and nothing comes from a tube");
  const out: { path: string; text: string }[] = [];
  let code = 0;
  for (const path of paths.length ? paths : ["-"]) {
    io.check();
    try {
      out.push({ path, text: path === "-" ? io.input ?? "" : await shell.read(path) });
    } catch (e) {
      io.err(`${name}: ${(e as Error).message}\n`);
      code = 1;
    }
  }
  return { list: out, code };
};

const missing = (path: string) => new Error(`${path}: No such file or directory`);
const need = async (path: string, shell: Shell) => {
  const entry = await shell.entry(path);
  if (!entry) throw missing(path);
  return entry;
};

const ls: Program = async (args, io, shell) => {
  const o = options(args, "aAlR1hFtr", "", { all: "a", recursive: "R", "almost-all": "A" });
  const show = (list: Entry[]) => {
    const names = list.map((e) => e.name + (o.has("F") && e.type === "tree" ? "/" : ""));
    if (o.has("l")) {
      const states = new Map(shell.ws.changes().map((x) => [x.path, x.state]));
      const mode = (e: Entry) => (e.type === "tree" ? "drwxr-xr-x" : e.type === "commit" ? "m---------" : e.mode === "120000" ? "lrwxrwxrwx" : e.mode === "100755" ? "-rwxr-xr-x" : "-rw-r--r--");
      return list.forEach((e, i) => io.out(`${mode(e)} ${states.get(e.path) || " "} ${io.screen ? colored(e, names[i]) : names[i]}\n`));
    }
    if (!io.screen || o.has("1")) return names.forEach((x, i) => io.out(`${io.screen ? colored(list[i], x) : x}\n`));
    // In columns, read from the top to the bottom.
    const width = Math.max(0, ...names.map((x) => x.length)) + 2;
    const columns = Math.max(1, Math.floor(shell.columns / width));
    const rows = Math.ceil(names.length / columns);
    for (let y = 0; y < rows; y++) {
      let line = "";
      for (let i = y; i < names.length; i += rows) line += colored(list[i], names[i]) + " ".repeat(i + rows < names.length ? width - names[i].length : 0);
      io.out(`${line}\n`);
    }
  };
  const content = (path: string) => shell.ws.children(path).filter((e) => o.has("a") || o.has("A") || !e.name.startsWith(".")).sort(byName);
  let code = 0;
  const files: Entry[] = [];
  const dirs: { title: string; path: string }[] = [];
  for (const path of o.rest.length ? o.rest : ["."]) {
    const entry = await shell.entry(path);
    if (!entry) (code = 2), io.err(`ls: ${path}: No such file or directory\n`);
    else if (entry.type === "tree") dirs.push({ title: path, path: entry.path });
    else files.push({ ...entry, name: path });
  }
  if (files.length) show(files);
  const titles = o.rest.length > 1 || o.has("R");
  const visit = async ({ title, path }: (typeof dirs)[0], first: boolean) => {
    io.check();
    await shell.ws.list(path);
    if (titles) io.out(`${first ? "" : "\n"}${title}:\n`);
    const list = content(path);
    show(list);
    if (o.has("R")) for (const e of list) if (e.type === "tree") await visit({ title: `${title.replace(/\/$/, "")}/${e.name}`, path: e.path }, false);
  };
  if (o.has("R")) for (const x of dirs) await shell.ws.walk(x.path);
  for (const [i, x] of dirs.entries()) await visit(x, !i && !files.length);
  return code;
};

const cat: Program = async (args, io, shell) => {
  const o = options(args, "nbsu", "", { number: "n" });
  const { list, code } = await texts(o.rest, io, shell, "cat");
  let n = 0;
  for (const { path, text } of list) {
    if (o.has("n")) linesOf(text).lines.forEach((x) => io.out(`${dim(String(++n).padStart(6)).slice(io.screen ? 0 : 4, io.screen ? undefined : -4)}  ${x}\n`));
    else if (io.screen && path !== "-" && text.length < 300_000) io.code(path, text);
    else io.out(text);
  }
  return code;
};

const some = (name: string): Program => async (args, io, shell) => {
  const o = options(args, "qv", "n", { lines: "n" });
  const { list, code } = await texts(o.rest, io, shell, name);
  const given = o.get("n") ?? "10";
  const n = Math.abs(Number(given));
  if (Number.isNaN(n)) throw new Usage(`invalid number of lines: '${given}'`);
  list.forEach(({ path, text }, i) => {
    if (list.length > 1 && !o.has("q")) io.out(`${i ? "\n" : ""}==> ${path} <==\n`);
    const { lines } = linesOf(text);
    const part = name === "head" ? (given.startsWith("-") ? lines.slice(0, -n) : lines.slice(0, n)) : given.startsWith("+") ? lines.slice(n - 1) : n ? lines.slice(-n) : [];
    io.out(part.map((x) => `${x}\n`).join(""));
  });
  return code;
};

const wc: Program = async (args, io, shell) => {
  const o = options(args, "lwcm", "", { lines: "l", words: "w", bytes: "c", chars: "m" });
  const { list, code } = await texts(o.rest, io, shell, "wc");
  const all = !["l", "w", "c", "m"].some(o.has);
  const rows = list.map(({ path, text }) => ({ path, n: [text.split("\n").length - 1, text.split(/\s+/).filter(Boolean).length, o.has("m") ? [...text].length : new TextEncoder().encode(text).length] }));
  if (rows.length > 1) rows.push({ path: "total", n: [0, 1, 2].map((i) => rows.reduce((sum, x) => sum + x.n[i], 0)) });
  const shown = [all || o.has("l"), all || o.has("w"), all || o.has("c") || o.has("m")];
  rows.forEach(({ path, n }) => io.out(`${n.filter((_, i) => shown[i]).map((x) => String(x).padStart(8)).join("")}${path === "-" ? "" : ` ${path}`}\n`));
  return code;
};

const sort: Program = async (args, io, shell) => {
  const o = options(args, "nrufhV", "kt", { reverse: "r", unique: "u", "numeric-sort": "n", key: "k", "field-separator": "t", "ignore-case": "f" });
  const { list, code } = await texts(o.rest, io, shell, "sort");
  const lines = list.flatMap((x) => linesOf(x.text).lines);
  const [, field, numeric] = /^(\d+)(?:,\d+)?([nr]*)/.exec(o.get("k") || "") || [];
  const cell = (x: string) => (field ? (o.get("t") ? x.split(o.get("t")!) : x.trim().split(/\s+/)).slice(Number(field) - 1).join(o.get("t") || " ") : x);
  const byNumber = o.has("n") || numeric?.includes("n");
  const way = o.has("r") !== !!numeric?.includes("r") ? -1 : 1;
  const compare = (a: string, b: string) => {
    const [x, y] = [cell(a), cell(b)];
    if (byNumber) return (Number.parseFloat(x) || 0) - (Number.parseFloat(y) || 0);
    if (o.has("V")) return x.localeCompare(y, "en", { numeric: true });
    return o.has("f") ? x.toLowerCase().localeCompare(y.toLowerCase(), "en") : x < y ? -1 : x > y ? 1 : 0;
  };
  lines.sort((a, b) => way * (compare(a, b) || (o.has("u") ? 0 : a < b ? -1 : a > b ? 1 : 0)));
  const kept = o.has("u") ? lines.filter((x, i) => !i || compare(lines[i - 1], x) !== 0) : lines;
  io.out(kept.map((x) => `${x}\n`).join(""));
  return code;
};

const uniq: Program = async (args, io, shell) => {
  const o = options(args, "cdui", "", { count: "c", repeated: "d", unique: "u", "ignore-case": "i" });
  const { list, code } = await texts(o.rest, io, shell, "uniq");
  const groups: { line: string; n: number }[] = [];
  const key = (x: string) => (o.has("i") ? x.toLowerCase() : x);
  for (const line of list.flatMap((x) => linesOf(x.text).lines)) {
    const last = groups.at(-1);
    if (last && key(last.line) === key(line)) last.n++;
    else groups.push({ line, n: 1 });
  }
  groups.filter((x) => (!o.has("d") || x.n > 1) && (!o.has("u") || x.n === 1)).forEach(({ line, n }) => io.out(`${o.has("c") ? `${String(n).padStart(4)} ` : ""}${line}\n`));
  return code;
};

/** Reads files several at a time, and gives them in order. */
const each = async <T>(list: T[], run: (x: T) => Promise<void | (() => void)>, io: Io) => {
  for (let i = 0; i < list.length; i += 8) {
    const done = await Promise.all(list.slice(i, i + 8).map(run));
    io.check();
    done.forEach((f) => f?.());
  }
};

const FILES = 1000;
const grep: Program = async (args, io, shell) => {
  const o = options(args, "ivnrRlLcwxoEFGPqshHI", "emABC", { "ignore-case": "i", "invert-match": "v", "line-number": "n", recursive: "r", "files-with-matches": "l", "files-without-match": "L", count: "c", "word-regexp": "w", "line-regexp": "x", "only-matching": "o", "extended-regexp": "E", "fixed-strings": "F", "perl-regexp": "P", quiet: "q", "no-filename": "h", "with-filename": "H", regexp: "e", "max-count": "m", "after-context": "A", "before-context": "B", context: "C", include: "I", exclude: "X", "exclude-dir": "D", color: "z", colour: "z" });
  // The long options with a value which have no letter.
  const names = (name: string) => args.filter((x) => x.startsWith(`--${name}=`)).map((x) => new RegExp(`^${plain(x.slice(name.length + 3)).replace(/\\\*/g, ".*").replace(/\\\?/g, ".")}$`));
  const [include, exclude, excludeDir] = ["include", "exclude", "exclude-dir"].map(names);
  const rest = [...o.rest];
  const patterns = o.all("e");
  if (!patterns.length) {
    if (!rest.length) throw new Usage("usage: grep [-ivnrlLcwxoEF] [-A n] [-B n] [-C n] pattern [file ...]");
    patterns.push(rest.shift()!);
  }
  const flags = o.has("i") ? "i" : "";
  const parts = patterns.flatMap((x) => x.split("\n")).map((x) => (o.has("F") ? new RegExp(escaped(x)) : o.has("P") ? new RegExp(x) : toRegExp(x, { extended: o.has("E") })));
  const source = parts.length === 1 ? parts[0].source : parts.map((x) => `(?:${x.source})`).join("|");
  const re = new RegExp(o.has("x") ? `^(?:${source})$` : o.has("w") ? `(?<!\\w)(?:${source})(?!\\w)` : source, `${flags}g`);
  const recursive = o.has("r") || o.has("R");
  const files: { path: string; at?: string }[] = [];
  let code = 0;
  if (recursive) {
    const literal = parts.length === 1 && !o.has("v") && !o.has("L") && !o.has("c") ? surely(parts[0]) : "";
    for (const path of rest.length ? rest : ["."]) {
      const entry = await shell.entry(path);
      if (!entry) (code = 2), io.err(`grep: ${path}: No such file or directory\n`);
      else if (entry.type !== "tree") files.push({ path, at: entry.path });
      else {
        const base = !rest.length ? "" : `${path.replace(/\/$/, "")}/`;
        const all = (await shell.ws.walk(entry.path)).filter((e) => e.type === "blob" && (!include.length || include.some((x) => x.test(e.name))) && !exclude.some((x) => x.test(e.name)) && !dirOf(e.path).split("/").some((d) => excludeDir.some((x) => x.test(d))));
        let list = all;
        if (literal && all.length > 20 && shell.ws.head) {
          // The server knows which files have this text. The ones which are changed here are all read.
          const hits = await shell.ws.api.get<CodeMatch[]>(`/v1/projects/${shell.ws.project.id}/code-search`, { search: literal, ref: shell.ws.head, match_case: !flags });
          if (hits.length < 2000) {
            const holders = new Set(hits.map((x) => x.path));
            shell.ws.changes().forEach((x) => holders.add(x.path));
            list = all.filter((e) => holders.has(e.path));
          }
        }
        files.push(...list.map((e) => ({ path: base + e.path.slice(entry.path ? entry.path.length + 1 : 0), at: e.path })));
      }
    }
    if (files.length > FILES) throw new Error(`${files.length} files to read, ${FILES} at most: give a directory, --include, or a longer text`);
  } else {
    if (!rest.length && io.input === null) throw new Usage("no file, and nothing comes from a tube (-r looks in the directories)");
    files.push(...(rest.length ? rest : ["-"]).map((path) => ({ path })));
  }
  const named = o.has("H") || (!o.has("h") && (recursive || files.length > 1));
  const color = (f: (x: string) => string, x: string) => (io.screen ? f(x) : x);
  const context = (name: string) => Number(o.get(name) ?? o.get("C") ?? 0);
  const [before, after, most] = [context("B"), context("A"), Number(o.get("m") ?? Infinity)];
  let any = false;
  let separate = false;
  await each(files, async ({ path, at }) => {
    if (any && o.has("q")) return undefined;
    let text: string | null;
    try {
      text = path === "-" ? io.input ?? "" : at !== undefined ? await shell.ws.peek(at) : await shell.read(path);
    } catch (e) {
      return () => {
        code = 2;
        if (!o.has("s")) io.err(`grep: ${(e as Error).message}\n`);
      };
    }
    if (text === null) return undefined;
    return () => {
      const { lines } = linesOf(text);
      const hits: number[] = [];
      for (let i = 0; i < lines.length && hits.length < most; i++) {
        re.lastIndex = 0;
        if (re.test(lines[i]) !== o.has("v")) hits.push(i);
      }
      if (hits.length) any = true;
      if (o.has("q")) return;
      const label = path === "-" ? "(standard input)" : path;
      if (o.has("l") || o.has("L")) {
        if (hits.length > 0 === o.has("l")) io.out(`${color(magenta, label)}\n`);
        return;
      }
      const head = (i: number, mark: string) => `${named ? color(magenta, label) + color(cyan, mark) : ""}${o.has("n") ? color(green, String(i + 1)) + color(cyan, mark) : ""}`;
      if (o.has("c")) return io.out(`${named ? `${color(magenta, label)}${color(cyan, ":")}` : ""}${hits.length}\n`);
      let last = -1;
      let out = "";
      const isHit = new Set(hits);
      for (const hit of hits) {
        if (o.has("o")) {
          for (const m of lines[hit].matchAll(re)) if (m[0]) out += `${head(hit, ":")}${color(found, m[0])}\n`;
          continue;
        }
        const from = Math.max(last + 1, hit - before);
        if ((before || after) && (last < 0 ? separate : from > last + 1)) out += `${color(cyan, "--")}\n`;
        for (let i = from; i <= Math.min(lines.length - 1, hit + after); i++) {
          const line = isHit.has(i) && io.screen && !o.has("v") ? lines[i].replace(re, (x) => (x ? found(x) : x)) : lines[i];
          out += `${head(i, isHit.has(i) ? ":" : "-")}${line}\n`;
          last = i;
        }
        separate = true;
      }
      if (out) io.out(out);
    };
  }, io);
  return code || (any ? 0 : 1);
};

const sed: Program = async (args, io, shell) => {
  // -i can be glued to the end of the name of a copy, as BSD asks: only the empty one is taken.
  const o = options(args, "nErsi", "e", { quiet: "n", silent: "n", "regexp-extended": "E", expression: "e", "in-place": "i", separate: "s" });
  const rest = [...o.rest];
  const scripts = o.all("e");
  if (!scripts.length) {
    if (!rest.length) throw new Usage("usage: sed [-nEi] script [file ...]");
    if (o.has("i") && rest[0] === "" && rest.length > 1) rest.shift();
    scripts.push(rest.shift()!);
  }
  const steps = parseSed(scripts.join("\n"), o.has("E") || o.has("r"));
  if (o.has("i")) {
    if (!rest.length) throw new Usage("no input files");
    shell.writable();
    let code = 0;
    await each(rest, async (path) => {
      const text = await shell.read(path).catch((e: Error) => e);
      return () => {
        if (typeof text === "string") return;
        code = 1;
        io.err(`sed: ${text.message}\n`);
      };
    }, io);
    for (const path of rest) {
      io.check();
      const text = await shell.read(path).catch(() => null);
      if (text === null) continue;
      const made = runSed(steps, text, o.has("n"));
      if (made.text !== text) await shell.write(path, made.text);
      code ||= made.code;
    }
    return code;
  }
  const { list, code } = await texts(rest, io, shell, "sed");
  const parts = o.has("s") ? list.map((x) => x.text) : [list.map(({ text }, i) => (i < list.length - 1 && text && !text.endsWith("\n") ? `${text}\n` : text)).join("")];
  let last = 0;
  for (const text of parts) {
    const made = runSed(steps, text, o.has("n"));
    io.out(made.text);
    last = made.code;
  }
  return code || last;
};

const awk: Program = (args, io, shell) => shell.cli("awk", args, io);
const gitness: Program = (args, io, shell) => shell.cli("gitness", args, io);

/** Several words given to a command, by packs which it can read. */
const xargs: Program = async (args, io, shell) => {
  let n = Infinity;
  let mark = "";
  while (args[0]?.startsWith("-")) {
    const arg = args.shift()!;
    if (/^-n/.test(arg)) n = Number(arg.slice(2) || args.shift());
    else if (/^-I/.test(arg)) mark = arg.slice(2) || args.shift() || "{}";
    else if (arg !== "-r" && arg !== "-0") throw new Usage(`invalid option -- '${arg.slice(1)}'`);
  }
  if (io.input === null) throw new Usage("nothing comes from a tube");
  const command = args.length ? args : ["echo"];
  const words = args.includes("-0") || io.input.includes("\0") ? io.input.split("\0").filter(Boolean) : mark ? linesOf(io.input).lines.filter(Boolean) : io.input.split(/\s+/).filter(Boolean);
  if (!words.length) return 0;
  let code = 0;
  const run = async (list: string[]) => {
    io.check();
    code = (await shell.call(list, { ...io, input: "" })) || code;
  };
  if (mark) for (const word of words) await run(command.map((x) => x.replaceAll(mark, word)));
  else for (let i = 0; i < words.length; i += n) await run([...command, ...words.slice(i, n === Infinity ? undefined : i + n)]);
  return code;
};

type Test = (e: Entry, shown: string) => boolean | Promise<boolean>;
const find: Program = async (args, io, shell) => {
  const starts: string[] = [];
  while (args.length && !/^[-(!]/.test(args[0])) starts.push(args.shift()!);
  let [least, most] = [0, Infinity];
  let acts = false;
  const packs: { command: string[]; list: string[] }[] = [];
  const removed: Entry[] = [];
  const print: Test = (_, shown) => (io.out(`${shown}\n`), true);
  let i = 0;
  const value = (name: string) => {
    if (i >= args.length) throw new Usage(`missing argument to \`${name}'`);
    return args[i++];
  };
  const shape = (text: string, any: string, flags = "") => {
    const re = new RegExp(`^${text.replace(/\[!/g, "[^").replace(/[.+^${}()|\\]/g, (x, at: number, all: string) => (x === "^" && all[at - 1] === "[" ? x : `\\${x}`)).replace(/\*/g, any).replace(/\?/g, ".")}$`, flags);
    return (x: string) => re.test(x);
  };
  const one = (): Test => {
    const name = value("find");
    if (name === "!" || name === "-not") {
      const test = one();
      return async (e, shown) => !(await test(e, shown));
    }
    if (name === "(") {
      const test = any();
      if (args[i++] !== ")") throw new Usage("expected `)'");
      return test;
    }
    if (name === "-name" || name === "-iname") {
      const fits = shape(value(name), ".*", name === "-iname" ? "i" : "");
      return (e, shown) => fits(e.path ? e.name : nameOf(shown.replace(/\/$/, "")) || ".");
    }
    if (name === "-path" || name === "-ipath" || name === "-wholename") {
      const fits = shape(value(name), ".*", name === "-ipath" ? "i" : "");
      return (_, shown) => fits(shown);
    }
    if (name === "-regex" || name === "-iregex") {
      const re = new RegExp(`^(?:${toRegExp(value(name)).source})$`, name === "-iregex" ? "i" : "");
      return (_, shown) => re.test(shown);
    }
    if (name === "-type") {
      const kind = value(name);
      if (!"fdl".includes(kind)) throw new Usage(`Unknown argument to -type: ${kind}`);
      return (e) => (kind === "d" ? e.type !== "blob" : e.type === "blob" && (e.mode === "120000") === (kind === "l"));
    }
    if (name === "-empty") return async (e) => (e.type === "tree" ? !shell.ws.children(e.path).length : e.type === "blob" && (await shell.ws.peek(e.path)) === "");
    if (name === "-print" || name === "-print0") {
      acts = true;
      return name === "-print" ? print : (_, shown) => (io.out(`${shown}\0`), true);
    }
    if (name === "-delete") {
      acts = true;
      shell.writable();
      return (e) => (removed.push(e), true);
    }
    if (name === "-exec") {
      acts = true;
      const command: string[] = [];
      for (let x = value(name); x !== ";"; x = value(name)) {
        if (x === "+" && command.at(-1) === "{}") {
          const pack = { command: command.slice(0, -1), list: [] as string[] };
          packs.push(pack);
          return (_, shown) => (pack.list.push(shown), true);
        }
        command.push(x);
      }
      return async (_, shown) => (await shell.call(command.map((x) => x.replaceAll("{}", shown)), { ...io, input: "" })) === 0;
    }
    if (name === "-maxdepth") return (most = Number(value(name))), () => true;
    if (name === "-mindepth") return (least = Number(value(name))), () => true;
    throw new Usage(`unknown predicate \`${name}'`);
  };
  const every = (): Test => {
    const tests: Test[] = [];
    while (i < args.length && ![")", "-o", "-or"].includes(args[i])) {
      if (args[i] === "-a" || args[i] === "-and") i++;
      tests.push(one());
    }
    return async (e, shown) => {
      for (const test of tests) if (!(await test(e, shown))) return false;
      return true;
    };
  };
  const any = (): Test => {
    const tests = [every()];
    while (args[i] === "-o" || args[i] === "-or") i++, tests.push(every());
    return async (e, shown) => {
      for (const test of tests) if (await test(e, shown)) return true;
      return false;
    };
  };
  const test = any();
  if (i < args.length) throw new Usage(`unexpected \`${args[i]}'`);
  let code = 0;
  for (const start of starts.length ? starts : ["."]) {
    const entry = await shell.entry(start);
    if (!entry) {
      io.err(`find: ${start}: No such file or directory\n`);
      code = 1;
      continue;
    }
    const inside = entry.type === "tree" ? await shell.ws.walk(entry.path) : [];
    for (const e of [entry, ...inside]) {
      io.check();
      const below = e.path.slice(entry.path ? entry.path.length + 1 : 0);
      const depth = e === entry ? 0 : below.split("/").length;
      const shown = e === entry ? start : `${start.replace(/\/$/, "")}/${below}`;
      if (depth >= least && depth <= most && (await test(e, shown)) && !acts) io.out(`${shown}\n`);
    }
  }
  for (const { command, list } of packs) if (list.length) code = (await shell.call([...command, ...list], { ...io, input: "" })) || code;
  // What is inside first.
  for (const e of removed.filter((x) => x.path).reverse()) if (await shell.ws.at(e.path)) await shell.ws.remove(e);
  return code;
};

const cd: Program = async ([path = "~"], _io, shell) => {
  // Above the project, there is nothing.
  if (shell.resolve(path) === null) throw new Error(`${path}: it's outside of the project`);
  const entry = await need(path, shell);
  if (entry.type !== "tree") throw new Error(`${path}: Not a directory`);
  shell.dir = entry.path;
};

/** Where a file goes: in the directory which is given, or under this name. */
const target = async (from: string, to: string, shell: Shell) => {
  const at = shell.resolve(to);
  if (at === null) throw missing(to);
  const there = at === "" || (await shell.entry(to))?.type === "tree";
  if (!there && to.endsWith("/")) throw missing(to);
  return there ? join(at, nameOf(from)) : at;
};

export const move = async (paths: string[], shell: Shell) => {
  const to = paths.pop();
  if (!to || !paths.length) throw new Usage("missing file operand");
  if (paths.length > 1 && (await shell.entry(to))?.type !== "tree") throw new Error(`target '${to}' is not a directory`);
  shell.writable();
  const made: string[] = [];
  for (const path of paths) {
    const entry = await need(path, shell);
    if (!entry.path) throw new Error(`cannot move '${path}'`);
    const at = await target(entry.path, to, shell);
    await shell.ws.rename(entry, at);
    made.push(at);
  }
  return made;
};

const copy = async (args: string[], shell: Shell) => {
  const o = options(args, "rRafp", "", { recursive: "r" });
  const paths = [...o.rest];
  const to = paths.pop();
  if (!to || !paths.length) throw new Usage("missing file operand");
  shell.writable();
  for (const path of paths) {
    const entry = await need(path, shell);
    const at = await target(entry.path, to, shell);
    if (entry.type === "commit") throw new Error(`${path}: Is a submodule`);
    if (entry.type === "tree" && !["r", "R", "a"].some(o.has)) throw new Error(`-r not specified; omitting directory '${path}'`);
    if (entry.type === "tree" && `${at}/`.startsWith(`${entry.path}/`)) throw new Error(`cannot copy '${path}' into itself`);
    const list = entry.type === "tree" ? (await shell.ws.walk(entry.path)).filter((e) => e.type === "blob") : [entry];
    for (const e of list) await shell.ws.write(at + e.path.slice(entry.path.length), await shell.read(`/${e.path}`));
  }
};

const rm: Program = async (args, io, shell) => {
  const o = options(args, "rRfv", "", { recursive: "r", force: "f" });
  if (!o.rest.length && !o.has("f")) throw new Usage("missing operand");
  shell.writable();
  let code = 0;
  for (const path of o.rest) {
    const entry = await shell.entry(path);
    const why = !entry ? "No such file or directory" : !entry.path ? "it's the project" : entry.type === "tree" && !o.has("r") && !o.has("R") ? "is a directory" : "";
    if (!why) await shell.ws.remove(entry!);
    else if (entry || !o.has("f")) (code = 1), io.err(`rm: ${path}: ${why}\n`);
  }
  return code;
};

const HELP: [string, string][] = [
  ["ls, cd, pwd", "The directories"],
  ["cat, head, tail, wc", "The files"],
  ["find, grep, sed, awk", "Find, and change"],
  ["python", "Python 3, with its standard library (python -h)"],
  ["sort, uniq, xargs, echo", "With the tubes"],
  ["touch, mkdir, cp, mv, rm", "Create, copy, rename and delete"],
  ["git", "status, diff, add, commit, switch, log… (git help)"],
  ["gitness", "The CLI, signed in as you (gitness help)"],
  ["clear, history, help", "The terminal"],
];

export const commands: Record<string, Program> = {
  ls, cat, head: some("head"), tail: some("tail"), wc, sort, uniq, grep, sed, awk, python, python3: python, gitness, git, xargs, find, cd, rm,
  pwd: (_, io, shell) => io.out(`${shell.prompt.dir}\n`),
  echo: (args, io) => {
    const bare = args[0] === "-n";
    const special = args[0] === "-e";
    const text = args.slice(bare || special ? 1 : 0).join(" ");
    io.out((special ? text.replace(/\\n/g, "\n").replace(/\\t/g, "\t") : text) + (bare ? "" : "\n"));
  },
  touch: async (args, _, shell) => {
    if (!args.length) throw new Usage("missing file operand");
    shell.writable();
    for (const path of args) if (!(await shell.entry(path))) await shell.write(path, "");
  },
  mkdir: async (args, _, shell) => {
    const o = options(args, "pv", "", { parents: "p" });
    if (!o.rest.length) throw new Usage("missing operand");
    shell.writable();
    for (const path of o.rest) {
      const at = shell.resolve(path);
      if (at === null) throw missing(path);
      const there = await shell.entry(path);
      if (there?.type === "tree" && o.has("p")) continue;
      if (there) throw new Error(`cannot create directory '${path}': File exists`);
      if (!o.has("p") && dirOf(at) && (await shell.ws.at(dirOf(at)))?.type !== "tree") throw new Error(`cannot create directory '${path}': No such file or directory`);
      await shell.ws.createFolder(cleanPath(at));
    }
  },
  mv: async (args, _, shell) => void (await move(options(args, "fv").rest, shell)),
  cp: (args, _, shell) => copy(args, shell),
  clear: (_, _io, shell) => shell.clear(),
  history: (_, io, shell) => shell.history.forEach((x, i) => io.out(`${String(i + 1).padStart(5)}  ${x}\n`)),
  help: (_, io) => {
    HELP.forEach(([names, what]) => io.out(`  ${yellow(names)}${" ".repeat(28 - names.length)}${what}\n`));
    io.out(`\n${bold("|")}, ${bold(">")}, ${bold(">>")}, ${bold("<")}, ${bold("&&")}, ${bold("||")} and ${bold(";")} work, and ${bold("*")} in the names. The files are the ones of the Web IDE: a change is only sent by a commit.\n`);
  },
};
