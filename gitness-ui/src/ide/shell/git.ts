import { ApiError, enc } from "../../lib/api";
import type { Commit, Compare, Diff } from "../../types";
import type { Change, Workspace } from "../workspace";
import { bold, cyan, dim, green, magenta, red, yellow } from "./colors";
import { move } from "./commands";
import { hunks } from "./diff";
import { Usage, options } from "./parse";
import type { Io, Program, Shell } from "./shell";

const url = (ws: Workspace) => `/projects/${ws.project.id}/repository`;
const page = (ws: Workspace) => `${window.location.origin}/${ws.project.path_with_namespace}/-`;
const short = (sha: string) => sha.slice(0, 8);
const files = (n: number) => `${n} file${n > 1 ? "s" : ""} changed`;

/** HEAD is the commit which the Web IDE is on. */
const revision = (ws: Workspace, name: string) => {
  if (!ws.head) throw new Error(`your current branch '${ws.branch}' does not have any commits yet`);
  return name.replace(/^(HEAD|@)(?=$|[~^])/, ws.head).replace(/^origin\//, "");
};
const commitOf = (ws: Workspace, name: string) =>
  ws.api.get<Commit>(`${url(ws)}/commits/${enc(revision(ws, name))}`).catch((e: ApiError) => {
    if (e.status !== 404) throw e;
    throw new Error(`ambiguous argument '${name}': unknown revision or path`);
  });

/** Colors a difference, on the screen. */
const colored = (text: string, io: Io) =>
  !io.screen ? text : text.split("\n").map((x) => (/^(diff|index|---|\+\+\+|new file|deleted file|rename|similarity|old mode|new mode)/.test(x) ? bold(x) : x.startsWith("@@") ? x.replace(/^@@.*?@@/, cyan) : x.startsWith("+") ? green(x) : x.startsWith("-") ? red(x) : x)).join("\n");

const header = (from: string, to: string, state: Change["state"]) =>
  [`diff --git a/${from} b/${to}`, ...(state === "A" ? ["new file mode 100644"] : state === "D" ? ["deleted file mode 100644"] : from !== to ? [`rename from ${from}`, `rename to ${to}`] : [])].join("\n");
const around = (from: string, to: string, state: Change["state"], body: string) => (body ? `\n--- ${state === "A" ? "/dev/null" : `a/${from}`}\n+++ ${state === "D" ? "/dev/null" : `b/${to}`}\n${body.replace(/\n$/, "")}` : "");

const ofChange = async (ws: Workspace, { path, from, state, doc }: Change) => {
  const before = from ? await ws.original(from) : "";
  const after = doc ? await ws.peek(path) : "";
  const head = header(from ?? path, path, state);
  if (before === null || after === null) return `${head}\nBinary files ${from ? `a/${from}` : "/dev/null"} and ${doc ? `b/${path}` : "/dev/null"} differ\n`;
  // The editor has a single kind of line endings.
  const body = hunks(after.includes("\r\n") ? before : before.replace(/\r\n/g, "\n"), after);
  return `${head}${around(from ?? path, path, state, body)}\n`;
};
const ofApi = (d: Diff) => `${header(d.old_path, d.new_path, d.new_file ? "A" : d.deleted_file ? "D" : "M")}${around(d.old_path, d.new_path, d.new_file ? "A" : d.deleted_file ? "D" : "M", d.diff)}\n`;

/** The changes in the paths which are given: an error for the ones which are nothing. */
const inPaths = async (shell: Shell, paths: string[], list: Change[]) => {
  const out = new Set<Change>();
  for (const path of paths) {
    const at = shell.resolve(path);
    const found = at === null ? [] : list.filter((x) => !at || [x.path, x.from].some((p) => p === at || p?.startsWith(`${at}/`)));
    if (!found.length && !(await shell.entry(path))) throw new Error(`pathspec '${path}' did not match any files`);
    found.forEach((x) => out.add(x));
  }
  return [...out];
};
const split = (ws: Workspace) => {
  const all = ws.changes();
  return { all, staged: all.filter((x) => ws.staged.has(x.path)), others: all.filter((x) => !ws.staged.has(x.path)) };
};

const status: Program = (args, io, shell) => {
  const o = options(args, "sb", "", { short: "s", porcelain: "s", branch: "b" });
  const { ws } = shell;
  const { all, staged, others } = split(ws);
  const paint = (f: (x: string) => string, x: string) => (io.screen ? f(x) : x);
  const name = (x: Change) => (x.state === "R" ? `${shell.relative(x.from!)} -> ${shell.relative(x.path)}` : shell.relative(x.path));
  if (o.has("s")) {
    if (o.has("b")) io.out(`## ${paint(green, ws.branch)}\n`);
    return all.forEach((x) => {
      const on = ws.staged.has(x.path);
      io.out(`${!on && x.state === "A" ? paint(red, "??") : on ? `${paint(green, x.state)} ` : ` ${paint(red, x.state)}`} ${name(x)}\n`);
    });
  }
  io.out(`${ws.isBranch ? `On branch ${ws.branch}` : `HEAD detached at ${ws.branch}`}\n`);
  if (!ws.head) io.out("\nNo commits yet\n");
  const words = { A: "new file:   ", M: "modified:   ", R: "renamed:    ", D: "deleted:    " };
  const part = (title: string, hint: string, list: Change[], f: (x: string) => string, word = true) => {
    if (list.length) io.out(`\n${title}:\n  (${hint})\n${list.map((x) => `\t${paint(f, (word ? words[x.state] : "") + name(x))}\n`).join("")}`);
  };
  part("Changes to be committed", 'use "git restore --staged <file>..." to unstage', staged, green);
  part("Changes not staged for commit", 'use "git add <file>..." to update what will be committed', others.filter((x) => x.state !== "A"), red);
  part("Untracked files", 'use "git add <file>..." to include in what will be committed', others.filter((x) => x.state === "A"), red, false);
  if (!all.length) io.out("nothing to commit, working tree clean\n");
  else if (!staged.length) io.out('\nno changes added to commit (use "git add" and/or "git commit -a")\n');
};

const add: Program = async (args, _, shell) => {
  const o = options(args, "Au", "", { all: "A", update: "u" });
  shell.writable();
  const { all } = split(shell.ws);
  if (!o.rest.length && !o.has("A") && !o.has("u")) throw new Usage("nothing specified, nothing added");
  const list = (o.rest.length ? await inPaths(shell, o.rest, all) : all).filter((x) => !o.has("u") || x.state !== "A");
  shell.ws.stage(list.map((x) => x.path), true);
};

const restore: Program = async (args, _, shell) => {
  const o = options(args, "SW", "", { staged: "S", worktree: "W" });
  if (!o.rest.length) throw new Usage("you must specify path(s) to restore");
  shell.writable();
  const { all, others } = split(shell.ws);
  const list = await inPaths(shell, o.rest, all);
  if (o.has("S")) shell.ws.stage(list.map((x) => x.path), false);
  // What is staged stays, and a new file isn't git's yet.
  if (!o.has("S") || o.has("W")) await shell.ws.discardAll(list.filter((x) => x.state !== "A" && (o.has("S") || others.includes(x))));
};

const reset: Program = async (args, io, shell) => {
  const o = options(args, "qHSM", "", { hard: "H", soft: "S", mixed: "M", quiet: "q" });
  shell.writable();
  const { ws } = shell;
  const rest = o.rest.filter((x) => x !== "HEAD");
  if (rest.some((x) => /^HEAD[~^]/.test(x) || /^[0-9a-f]{7,40}$/.test(x))) throw new Error("the commits are already on the server: git switch -c starts a branch from this one");
  const { all, staged } = split(ws);
  if (o.has("H")) {
    await ws.discardAll(all.filter((x) => x.state !== "A" || staged.includes(x)));
    if (ws.head) io.out(`HEAD is now at ${short(ws.head)} ${(await commitOf(ws, "HEAD")).title}\n`);
  } else if (!o.has("S")) ws.stage((rest.length ? await inPaths(shell, rest, all) : all).map((x) => x.path), false);
};

const rm: Program = async (args, io, shell) => {
  const o = options(args, "rfq", "", { force: "f", quiet: "q" });
  if (!o.rest.length) throw new Usage("no pathspec was given. Which files should I remove?");
  shell.writable();
  const { ws } = shell;
  for (const path of o.rest) {
    const entry = await shell.entry(path);
    if (!entry?.path) throw new Error(`pathspec '${path}' did not match any files`);
    if (entry.type === "tree" && !o.has("r")) throw new Error(`not removing '${path}' recursively without -r`);
    if (!o.has("f") && ws.changes().some((x) => x.doc && (x.path === entry.path || x.path.startsWith(`${entry.path}/`)))) throw new Error(`'${path}' has local modifications (use -f to force removal)`);
    await ws.remove(entry);
    const gone = ws.changes().filter((x) => x.state === "D" && (x.path === entry.path || x.path.startsWith(`${entry.path}/`))).map((x) => x.path);
    ws.stage(gone, true);
    if (!o.has("q")) gone.forEach((x) => io.out(`rm '${x}'\n`));
  }
};

const mv: Program = async (args, _, shell) => {
  const made = await move(options(args, "fkv").rest, shell);
  shell.ws.stage(shell.ws.changes().filter((x) => made.some((p) => x.path === p || x.path.startsWith(`${p}/`))).map((x) => x.path), true);
};

const commit: Program = async (args, io, shell) => {
  const o = options(args, "aq", "m", { all: "a", message: "m", quiet: "q" });
  shell.writable();
  const { ws } = shell;
  const message = o.all("m").join("\n\n").trim();
  if (!message) throw new Usage('there is no editor here: give the message, as in git commit -m "Fix the total"');
  if (!ws.isBranch) throw new Error(`${ws.branch} isn't a branch: git switch -c <new branch> takes your changes to one`);
  if (!ws.canPush) throw new Error(`${ws.branch} is protected: git switch -c <new branch> takes your changes to another one`);
  if (o.has("a")) ws.stage(ws.changes().filter((x) => x.state !== "A").map((x) => x.path), true);
  if (!split(ws).staged.length) {
    await status([], io, shell);
    return 1;
  }
  const told = (paths: string[]) => {
    paths.forEach((x) => io.err(`CONFLICT: ${x} has also changed in ${ws.branch}\n`));
    io.err("Nothing was committed. Compare these files, then commit again: your version replaces the other one.\n");
    shell.desk.conflicts(paths);
    return 1;
  };
  const conflicts = await ws.sync();
  if (conflicts?.length) return told(conflicts);
  const { staged } = split(ws);
  if (!staged.length) {
    io.out("nothing to commit: the branch already has these changes\n");
    return 1;
  }
  io.check();
  try {
    const made = await ws.commit(message);
    if (!o.has("q")) io.out(`[${ws.branch} ${short(made.id)}] ${made.title}\n ${files(staged.length)}\n${dim(`Sent to ${ws.branch}: there is nothing to push.`)}\n`);
  } catch (e) {
    // Pushed by someone else in the meantime.
    const late = e instanceof ApiError && e.status === 400 ? await ws.sync() : null;
    if (!late?.length) throw e;
    return told(late);
  }
  return 0;
};

const pull: Program = async (_, io, shell) => {
  const { ws } = shell;
  const before = ws.head;
  const conflicts = await ws.sync();
  if (!conflicts) return void io.out("Already up to date.\n");
  io.out(`${before ? `Updating ${short(before)}..${short(ws.head)}\n` : ""}Fast-forward\n`);
  if (!conflicts.length) return 0;
  conflicts.forEach((x) => io.err(`CONFLICT: ${x} has also changed in ${ws.branch}\n`));
  shell.desk.conflicts(conflicts);
  return 1;
};

const push: Program = (_, io, shell) => {
  const { ws } = shell;
  io.out("Everything up-to-date\n");
  if (split(ws).all.length) io.out(`${dim("Your changes aren't committed yet: a commit sends them.")}\n`);
  if (ws.isBranch && ws.head && ws.branch !== ws.project.default_branch) io.out(`\nTo create a merge request for ${ws.branch}, visit:\n  ${page(ws)}/merge_requests/new?merge_request%5Bsource_branch%5D=${enc(ws.branch)}\n`);
};

const branch: Program = async (args, io, shell) => {
  const o = options(args, "avrdD", "", { all: "a", delete: "d", "show-current": "c", list: "l", remotes: "r" });
  const { ws } = shell;
  if (o.has("c")) return void (ws.isBranch && io.out(`${ws.branch}\n`));
  if (o.has("d") || o.has("D")) throw new Error("the branches here are the ones of the server: gitness branch delete <name> deletes one");
  if (o.rest.length && !o.has("l")) {
    shell.writable();
    if (await ws.hasBranch(o.rest[0])) throw new Error(`a branch named '${o.rest[0]}' already exists`);
    await ws.api.post(`${url(ws)}/branches`, { branch: o.rest[0], ref: revision(ws, o.rest[1] ?? "HEAD") });
    return undefined;
  }
  const names = await ws.branches();
  if (!ws.isBranch || !names.includes(ws.branch)) io.out(`* ${io.screen ? green(ws.isBranch ? ws.branch : `(HEAD detached at ${ws.branch})`) : ws.branch}\n`);
  names.forEach((x) => io.out(x === ws.branch ? `* ${io.screen ? green(x) : x}\n` : `  ${x}\n`));
  return undefined;
};

const goTo = async (name: string, create: boolean, io: Io, shell: Shell) => {
  const { ws } = shell;
  if (create) {
    shell.writable();
    if (await ws.hasBranch(name)) throw new Error(`a branch named '${name}' already exists`);
    if (!ws.head) throw new Error("this project is empty: make its first commit before");
    await ws.createBranch(name);
    io.out(`Switched to a new branch '${name}'\n`);
    return;
  }
  if (name === ws.branch) return void io.out(`Already on '${name}'\n`);
  if (ws.changes().length) io.out(`${dim(`Your changes stay on ${ws.branch}, in this browser.`)}\n`);
  io.out(`Switched to ${(await ws.hasBranch(name)) ? "branch " : ""}'${name}'\n`);
  shell.desk.go(name);
};
const switchTo: Program = async (args, io, shell) => {
  const o = options(args, "dq", "cC", { create: "c", detach: "d", quiet: "q" });
  const made = o.get("c") ?? o.get("C");
  if (made) {
    if (o.rest[0] && revision(shell.ws, o.rest[0]) !== shell.ws.head && o.rest[0] !== shell.ws.branch) throw new Error("a new branch starts from the current one: git switch to the other one first");
    return goTo(made, true, io, shell);
  }
  const [name] = o.rest;
  if (!name) throw new Usage("missing branch or commit argument");
  if (!(await shell.ws.hasBranch(name))) {
    if (!o.has("d")) throw new Error(`invalid reference: ${name}`);
    await commitOf(shell.ws, name);
  }
  return goTo(name, false, io, shell);
};
const checkout: Program = async (args, io, shell) => {
  const o = options(args, "fq", "bB", { quiet: "q" });
  const made = o.get("b") ?? o.get("B");
  if (made) return goTo(made, true, io, shell);
  if (o.after || !o.rest.length) return restore(o.after || [], io, shell);
  const [name] = o.rest;
  if (o.rest.length === 1 && (await shell.ws.hasBranch(name))) return goTo(name, false, io, shell);
  if (await shell.entry(name) || split(shell.ws).all.some((x) => x.path === shell.resolve(name))) return restore(o.rest, io, shell);
  await commitOf(shell.ws, name);
  return goTo(name, false, io, shell);
};

const when = (iso: string) => {
  // In the time zone of the author, as git writes it.
  const [, zone = "+00:00"] = /([+-]\d\d:?\d\d)$/.exec(iso) || [];
  const [h, m] = [Number(zone.slice(0, 3)), Number(zone.slice(-2))];
  const local = new Date(new Date(iso).getTime() + (h * 60 + (zone.startsWith("-") ? -m : m)) * 60000).toUTCString();
  const [, day, date, month, year, time] = /^(\w+), (\d+) (\w+) (\d+) ([\d:]+)/.exec(local) || [];
  return `${day} ${month} ${Number(date)} ${time} ${year} ${zone.replace(":", "")}`;
};
const describe = (c: Commit, io: Io) => {
  const id = `commit ${c.id}`;
  const merge = (c.parent_ids?.length || 0) > 1 ? `Merge: ${c.parent_ids!.map(short).join(" ")}\n` : "";
  io.out(`${io.screen ? yellow(id) : id}\n${merge}Author: ${c.author_name} <${c.author_email}>\nDate:   ${when(c.authored_date || c.created_at)}\n\n${(c.message || c.title).trimEnd().split("\n").map((x) => `    ${x}`).join("\n")}\n`);
};

const log: Program = async (args, io, shell) => {
  const o = options(args, "p", "n", { oneline: "1", "max-count": "n", author: "a", graph: "g", stat: "s" });
  const { ws } = shell;
  const rest = o.rest.filter((x) => !o.after?.includes(x));
  const paths = [...(o.after || [])];
  let ref = "HEAD";
  if (rest.length && (await shell.entry(rest[0]))) paths.push(...rest);
  else if (rest.length) [ref] = rest, paths.push(...rest.slice(1));
  if (paths.length > 1) throw new Usage("one path at most");
  const n = Number(o.get("n") ?? 20);
  if (!(n >= 0)) throw new Usage(`'${o.get("n")}': not an integer`);
  const path = paths.length ? shell.resolve(paths[0]) : undefined;
  if (path === null) throw new Error(`${paths[0]}: '${paths[0]}' is outside of the project`);
  const list = (await ws.api.all<Commit>(`${url(ws)}/commits`, { ref_name: revision(ws, ref), path, author: o.get("a"), per_page: Math.min(100, n || 1) }, Math.ceil(n / 100))).slice(0, n);
  list.forEach((c, i) => {
    if (o.has("1")) io.out(`${io.screen ? yellow(short(c.id)) : short(c.id)} ${c.title}\n`);
    else {
      if (i) io.out("\n");
      describe(c, io);
    }
  });
  if (list.length === n && o.get("n") === undefined && io.screen) io.out(`${dim(`The ${n} latest ones: -n 100 shows more.`)}\n`);
};

const show: Program = async (args, io, shell) => {
  const o = options(args, "", "", { stat: "s" });
  const { ws } = shell;
  const [name = "HEAD"] = o.rest;
  const cut = name.indexOf(":");
  if (cut > 0) {
    const path = name.slice(cut + 1);
    io.out(await ws.api.text(`${url(ws)}/files/${enc(path.startsWith("./") ? shell.resolve(path) ?? path : path)}/raw`, { ref: revision(ws, name.slice(0, cut)) }));
    return;
  }
  const c = await commitOf(ws, name);
  const diffs = await ws.api.all<Diff>(`${url(ws)}/commits/${c.id}/diff`);
  describe(c, io);
  io.out("\n");
  diffs.forEach((d) => io.out(o.has("s") ? ` ${d.new_path}\n` : colored(ofApi(d), io)));
};

const diff: Program = async (args, io, shell) => {
  const o = options(args, "", "", { staged: "S", cached: "S", "name-only": "N", stat: "N" });
  const { ws } = shell;
  const rest = o.rest.filter((x) => !o.after?.includes(x));
  const paths = [...(o.after || [])];
  const refs: string[] = [];
  for (const x of rest) {
    if (/\.\./.test(x) && x !== ".." && !x.startsWith("../")) refs.push(...x.split(/\.{2,3}/).map((y) => y || "HEAD"));
    else if ((await shell.entry(x)) || ws.changes().some((y) => y.path === shell.resolve(x) || y.from === shell.resolve(x))) paths.push(x);
    else refs.push(x);
  }
  if (refs.length > 2) throw new Usage("two revisions at most");
  if (refs.length && !(refs.length === 1 && refs[0] === "HEAD")) {
    const [from, to = "HEAD"] = refs;
    const at = paths.map((x) => shell.resolve(x) ?? x);
    const { diffs } = await ws.api.get<Compare>(`${url(ws)}/compare`, { from: (await commitOf(ws, from)).id, to: (await commitOf(ws, to)).id, straight: !rest.some((x) => x.includes("...")) });
    diffs.filter((d) => !at.length || at.some((p) => !p || d.new_path === p || d.new_path.startsWith(`${p}/`))).forEach((d) => io.out(o.has("N") ? `${d.new_path}\n` : colored(ofApi(d), io)));
    return;
  }
  const { all, staged, others } = split(ws);
  // As git: a new file isn't there until it's staged.
  const list = o.has("S") ? staged : refs.length ? all.filter((x) => x.state !== "A" || staged.includes(x)) : others.filter((x) => x.state !== "A");
  for (const x of paths.length ? await inPaths(shell, paths, list) : list) {
    io.check();
    io.out(o.has("N") ? `${x.path}\n` : colored(await ofChange(ws, x), io));
  }
};

const grep: Program = (args, io, shell) => shell.call(["grep", "-rn", ...args], io);

const elsewhere = (what: string): Program => () => {
  throw new Error(what);
};
const LIST: [string, string][] = [
  ["status, diff, log, show, grep", "Look"],
  ["add, restore, reset, rm, mv", "Prepare a commit"],
  ["commit -m, commit -am", "Commit: it's sent to the server at once"],
  ["branch, switch, checkout", "The branches"],
  ["pull, push, tag, remote", "The server"],
];

export const gitCommands: Record<string, Program> = {
  status, add, restore, reset, rm, mv, commit, pull, push, branch, switch: switchTo, checkout, log, show, diff, grep,
  // The branches are always read from the server.
  fetch: () => {},
  tag: async (args, io, shell) => {
    if (options(args, "ln", "", { list: "l" }).rest.length) throw new Error("gitness tag create makes a tag");
    if (shell.ws.head) (await shell.ws.api.all<{ name: string }>(`${url(shell.ws)}/tags`)).forEach((x) => io.out(`${x.name}\n`));
  },
  remote: (args, io, shell) => {
    const address = shell.ws.project.http_url_to_repo;
    if (args[0] === "get-url") io.out(`${address}\n`);
    else io.out(args.includes("-v") ? `origin\t${address} (fetch)\norigin\t${address} (push)\n` : "origin\n");
  },
  merge: elsewhere("a merge request does it: gitness mr create, then gitness mr merge"),
  stash: elsewhere("your changes are kept for each branch: git switch is enough"),
  clone: elsewhere("open the terminal from the page of the project: its files are already there"),
  help: (_, io) => {
    LIST.forEach(([names, what]) => io.out(`  ${io.screen ? yellow(names) : names}${" ".repeat(33 - names.length)}${what}\n`));
    io.out(`\n${io.screen ? magenta("git") : "git"} works the same on a scion project here.\n`);
  },
};

export const git: Program = async ([name = "help", ...args], io, shell) => {
  const known = name === "--help" ? "help" : name;
  if (name === "--version" || name === "version") return void io.out("git of the terminal of gitness\n");
  const program = Object.hasOwn(gitCommands, known) ? gitCommands[known] : undefined;
  if (!program) throw new Error(`'${name}' isn't in this terminal. See 'git help'.`);
  if (!shell.ws.project.id && known !== "help") throw new Error("not a git repository: open the terminal from the page of a project");
  return program(args, io, shell);
};
