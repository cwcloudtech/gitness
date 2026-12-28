import { AnsiLog } from "../../lib/ansi";
import { api, apiUrl, clientOf, send } from "../../lib/api";
import { store } from "../../lib/store";
import type { TerminalToken } from "../../types";
import { join } from "../workspace";
import type { Entry, Workspace } from "../workspace";
import { Cli } from "./cli";
import { dim, red } from "./colors";
import { commands } from "./commands";
import { gitCommands } from "./git";
import { Usage, parse } from "./parse";
import type { Command, Word } from "./parse";
import { Python } from "./python";
import type { PythonRun } from "./python.worker";

/** What a command reads and writes. */
export interface Io {
  /** The text which comes from a tube or from a file. */
  input: string | null;
  out: (text: string) => void;
  err: (text: string) => void;
  /** Its text goes to the screen: it can have colors. */
  screen: boolean;
  /** A file with the colors of its language, on the screen only. */
  code: (path: string, text: string) => void;
  /** Ends the command when Ctrl+C was pressed. */
  check: () => void;
}
export type Program = (args: string[], io: Io, shell: Shell) => Promise<number | void> | number | void;

export type Part = { log: AnsiLog } | { path: string; code: string };
export interface Block {
  id: number;
  prompt?: { user: string; branch: string; dirty: boolean; dir: string };
  line?: string;
  parts: Part[];
  version: number;
  /** What it waits for. */
  note?: string;
}
/** What the terminal asks of the Web IDE. */
export interface Desk {
  go: (branch: string) => void;
  conflicts: (paths: string[]) => void;
}

class Stopped extends Error {}
const MOST_BLOCKS = 200;
const MOST_LINES = 20000;
let ids = 0;

/** A terminal of a project: what is on its screen stays while the branch changes. */
export class Shell {
  version = store(0);
  blocks: Block[] = [];
  history: string[] = [];
  /** From the root of the project: "" is the root. */
  dir = "";
  columns = 80;
  busy = false;
  /** The command which runs waits for lines. null is Ctrl+C. */
  ask?: { prompt: string; answer: (lines: (string | null)[]) => void };
  /** What was typed for it. */
  answers: string[] = [];
  /** What is typed, while another terminal is on screen. */
  line = "";
  desk!: Desk;
  private programs = new Cli();
  private snake = new Python();
  private job?: { stopped: boolean };
  private key?: { value: Promise<string>; known?: string; ends: number };

  constructor(public ws: Workspace, readonly number: number) {
    this.print(this.block(), dim("ls, cat, find, grep, sed, awk, python, git and gitness work here. help lists all the commands.\n"));
  }

  // --- The token ---

  /** The one of this opening of the terminal. A new one replaces it a little before its end. */
  token = () => {
    if (!this.key || this.key.ends < Date.now()) {
      const made = api.post<TerminalToken>("/v1/user/terminal-token").then((x) => {
        key.ends = Date.now() + (x.expires_in - 60) * 1000;
        return (key.known = x.token);
      });
      const key: NonNullable<Shell["key"]> = (this.key = { value: made, ends: Infinity });
      made.catch(() => {
        if (this.key === key) this.key = undefined;
      });
    }
    return this.key.value;
  };
  private api = clientOf(this.token);

  /** The terminal closes: its token ends with it. */
  close = () => {
    if (this.busy) this.stop();
    this.snake.stop();
    const key = this.key;
    this.key = undefined;
    const revoke = (token: string) => send("DELETE", apiUrl("/personal_access_tokens/self"), undefined, { keepalive: true, headers: { "Private-Token": token } }).catch(() => {});
    // At once: the page may be closing. If it fails, the token expires on its own.
    if (key?.known) revoke(key.known);
    else key?.value.then(revoke, () => {});
  };

  touch = () => this.version.set((n) => n + 1);

  get home() {
    return `~/${this.ws.project.path}`;
  }
  get prompt() {
    const { ws, dir } = this;
    return { user: ws.user.username, branch: ws.branch, dirty: ws.changes().length > 0, dir: dir ? join(this.home, dir) : this.home };
  }

  private block(line?: string): Block {
    const made: Block = { id: ++ids, parts: [], version: 0, ...(line !== undefined && { prompt: this.prompt, line }) };
    this.blocks = [...this.blocks.slice(-MOST_BLOCKS), made];
    return made;
  }

  private print(block: Block, text: string) {
    let last = block.parts.at(-1);
    if (!last || !("log" in last)) block.parts.push((last = { log: new AnsiLog() }));
    const { log } = last as { log: AnsiLog };
    log.push(text);
    if (log.lines.length > MOST_LINES) log.lines.splice(0, log.lines.length - MOST_LINES);
    block.version++;
    this.touch();
  }

  /** An error which no command gave. */
  fail = (e: Error) => this.print(this.block(), `${red(e.message)}\n`);

  clear = () => {
    this.blocks = this.busy ? this.blocks.slice(-1) : [];
    if (this.ask) this.blocks[0].parts = [], this.blocks[0].version++;
    this.touch();
  };

  /** What the Tab key has found, below the line which is typed. */
  offer(line: string, found: string[]) {
    const block = this.block(line);
    const width = Math.max(...found.map((x) => x.length)) + 2;
    const columns = Math.max(1, Math.floor(this.columns / width));
    const shown = found.slice(0, 200);
    let text = "";
    for (let i = 0; i < shown.length; i += columns) text += `${shown.slice(i, i + columns).map((x) => x.padEnd(width)).join("").trimEnd()}\n`;
    this.print(block, text + (found.length > shown.length ? `${dim(`and ${found.length - shown.length} more`)}\n` : ""));
  }

  // --- The files ---

  /** The path in the project of what is typed, or null when it's outside. */
  resolve(path: string): string | null {
    let parts = this.dir ? this.dir.split("/") : [];
    if (path === "~" || path.startsWith("~/")) {
      parts = [];
      path = path.slice(2).replace(new RegExp(`^${this.ws.project.path.replace(/\W/g, "\\$&")}(/|$)`), "");
    } else if (path.startsWith("/")) parts = [];
    for (const x of path.split("/")) {
      if (!x || x === ".") continue;
      if (x !== "..") parts.push(x);
      else if (parts.pop() === undefined) return null;
    }
    return parts.join("/");
  }

  /** What is at a path which is typed. */
  async entry(path: string): Promise<Entry | null> {
    const at = this.resolve(path);
    if (at === null) return null;
    if (!at) return { path: "", name: ".", type: "tree" };
    const found = await this.ws.at(at);
    return found && !(path.endsWith("/") && found.type !== "tree") ? found : null;
  }

  /** The text of a file, or an error as cat says it. */
  async read(path: string) {
    const entry = await this.entry(path);
    if (!entry) throw new Error(`${path}: No such file or directory`);
    if (entry.type === "tree") throw new Error(`${path}: Is a directory`);
    if (entry.type === "commit") throw new Error(`${path}: Is a submodule`);
    const text = await this.ws.peek(entry.path);
    if (text === null) throw new Error(`${path}: isn't a text in UTF-8`);
    return text;
  }

  /** Stops a command which can't change anything here. */
  writable() {
    if (!this.ws.editable) throw new Error("you can only read this project");
  }

  async write(path: string, text: string) {
    this.writable();
    const at = this.resolve(path);
    if (!at) throw new Error(`${path}: Is a directory`);
    if ((await this.entry(path))?.type === "tree") throw new Error(`${path}: Is a directory`);
    await this.ws.write(at, text);
  }

  // --- The commands ---

  private async expand({ text, glob }: Word): Promise<string[]> {
    if (!glob) return [text];
    let found = [text.startsWith("/") ? "/" : ""];
    const parts = text.split("/");
    for (let i = 0; i < parts.length; i++) {
      if (!parts[i]) continue;
      const next: string[] = [];
      for (const base of found) {
        if (!/[*?]/.test(parts[i])) {
          next.push(base + parts[i] + (i < parts.length - 1 ? "/" : ""));
          continue;
        }
        const at = this.resolve(base || ".");
        if (at === null || (await this.entry(base || "."))?.type !== "tree") continue;
        await this.ws.list(at);
        for (const e of this.ws.children(at)) {
          if (!glob[i].test(e.name) || (e.name.startsWith(".") && !parts[i].startsWith("."))) continue;
          if (i === parts.length - 1) next.push(base + e.name);
          else if (e.type === "tree") next.push(`${base}${e.name}/`);
        }
      }
      found = next;
    }
    const there: string[] = [];
    for (const path of found) if (await this.entry(path)) there.push(path);
    // Without a match, the word stays as it is.
    return there.length ? there.sort() : [text];
  }

  /** Runs a command: its program, or an error. */
  call = async (args: string[], io: Io): Promise<number> => {
    const [name, ...rest] = args;
    const program = Object.hasOwn(commands, name) ? commands[name] : undefined;
    if (!program) {
      io.err(`${name}: command not found\n`);
      return 127;
    }
    try {
      return (await program(rest, io, this)) || 0;
    } catch (e) {
      if (e instanceof Stopped) throw e;
      io.err(`${name}: ${(e as Error).message}\n`);
      return e instanceof Usage ? 2 : 1;
    }
  };

  private async tube(list: Command[], block: Block, job: { stopped: boolean }) {
    const check = () => {
      if (job.stopped) throw new Stopped();
    };
    let input: string | null = null;
    let code = 0;
    for (const [i, command] of list.entries()) {
      const args = (await Promise.all(command.words.map((w) => this.expand(w)))).flat();
      const { output, errors } = command;
      const screen = i === list.length - 1 && !output;
      let text = "";
      const show = (x: string) => {
        check();
        this.print(block, x);
      };
      const out = screen ? show : (x: string) => {
        check();
        text += x;
      };
      const err = errors === "none" ? () => {} : errors === "output" ? out : (x: string) => show(red(x.replace(/\n$/, "")) + (x.endsWith("\n") ? "\n" : ""));
      try {
        if (command.input) input = await this.read(command.input.text);
        code = await this.call(args, {
          input, out, err, screen, check,
          code: (path, x) => {
            check();
            block.parts.push({ path, code: x });
            block.version++;
            this.touch();
          },
        });
        if (output && output.to.text !== "/dev/null") {
          const before = output.append && (await this.entry(output.to.text)) ? await this.read(output.to.text) : "";
          await this.write(output.to.text, before + text);
        }
      } catch (e) {
        if (e instanceof Stopped) throw e;
        show(red(`${(e as Error).message}`) + "\n");
        code = 1;
      }
      input = text;
    }
    return code;
  }

  /** Its command has ended: the requests have the token of another terminal which works, or the session. */
  private release(ws: Workspace) {
    ws.api = groups.get(ws.project.id)?.list.find((x) => x !== this && x.busy)?.api ?? api;
  }

  async run(line: string) {
    if (this.busy) return;
    const text = line.trim();
    if (text && this.history.at(-1) !== text) this.history.push(text);
    const block = this.block(line);
    this.touch();
    if (!text) return;
    const job = { stopped: false };
    this.job = job;
    this.busy = true;
    // What a command reads and writes is with the token.
    const { ws } = this;
    ws.api = this.api;
    try {
      let code = 0;
      for (const { when, tube } of parse(text)) {
        if ((when === "&&" && code) || (when === "||" && !code)) continue;
        code = await this.tube(tube, block, job);
      }
    } catch (e) {
      if (!(e instanceof Stopped)) this.print(block, `${red((e as Error).message)}\n`);
    }
    if (this.job !== job) return;
    this.release(ws);
    block.note = undefined;
    this.busy = false;
    this.touch();
  }

  /** What is typed for the command which waits: several lines when they are pasted. */
  answer(lines: (string | null)[]) {
    const { ask } = this;
    if (!ask) return;
    this.ask = undefined;
    for (const x of lines) if (x?.trim() && this.answers.at(-1) !== x) this.answers.push(x);
    ask.answer(lines);
    this.touch();
  }

  /** Ctrl+C */
  stop(typed = "", leave = true) {
    if (this.ask && !leave) {
      this.print(this.blocks.at(-1)!, `${this.ask.prompt}${typed}^C\nKeyboardInterrupt\n`);
      return this.answer([null]);
    }
    if (this.job && this.busy) {
      this.job.stopped = true;
      this.release(this.ws);
      this.job = undefined;
      this.busy = false;
      this.programs.stop();
      this.snake.stop();
      const block = this.blocks.at(-1)!;
      block.note = undefined;
      this.print(block, "^C\n");
    } else {
      this.block(`${typed}^C`);
      this.touch();
    }
  }

  /** Tells that a program is loading, until it's ready. */
  private loading(tool: string) {
    const block = this.blocks.at(-1);
    const note = (text?: string) => {
      if (!block || !this.busy) return;
      block.note = text;
      block.version++;
      this.touch();
    };
    const slow = setTimeout(note, 300, `Loading ${tool}…`);
    return () => {
      clearTimeout(slow);
      note();
    };
  }

  python = (run: PythonRun, io: Io) => {
    const ready = this.loading("python");
    return this.snake.run(run, io, this, ready).finally(ready);
  };

  /** Runs a program made with WebAssembly. */
  cli = async (tool: "gitness" | "awk", args: string[], io: Pick<Io, "input" | "out" | "err">) => {
    const token = tool === "gitness" ? await this.token() : undefined;
    const ready = this.loading(tool);
    return this.programs.run(tool, args, this.ws, {
      input: io.input,
      token,
      ready,
      text: (text, error) => {
        try {
          (error ? io.err : io.out)(text);
        } catch {
          // Stopped.
        }
      },
      read: async (path) => new TextEncoder().encode(await this.read(path)),
    }).finally(ready);
  };

  // --- The Tab key ---

  /** What can end the last word of a line, and where this word starts. */
  async complete(line: string): Promise<{ from: number; found: string[] }> {
    const part = line.slice(Math.max(...["|", ";", "&&"].map((x) => line.lastIndexOf(x) + (line.includes(x) ? x.length : 0)), 0)).trimStart();
    const words = part.split(/\s+/);
    const word = words.at(-1)!;
    const from = line.length - word.length;
    const starts = (list: string[]) => list.filter((x) => x.startsWith(word));
    if (words.length === 1) return { from, found: starts(Object.keys(commands)).sort() };
    if (words[0] === "gitness") {
      let text = "";
      await this.cli("gitness", ["__complete", ...words.slice(1)], { input: null, out: (x) => (text += x), err: () => {} });
      const lines = text.split("\n").filter((x) => x && !/^:\d+$/.test(x) && !x.startsWith("_activeHelp_"));
      return { from, found: starts(lines.map((x) => x.split("\t")[0])) };
    }
    if (words[0] === "git") {
      if (words.length === 2) return { from, found: starts(Object.keys(gitCommands)).sort() };
      if (["switch", "checkout"].includes(words[1]) && !words.includes("--")) {
        const found = await this.ws.branches(word);
        if (found.length || words[1] === "switch") return { from, found: starts(found) };
      }
      if (["add", "restore", "reset", "diff"].includes(words[1])) {
        const mine = this.ws.changes().map((x) => this.relative(x.path));
        if (starts(mine).length) return { from, found: starts(mine) };
      }
    }
    const cut = word.lastIndexOf("/") + 1;
    const base = word.slice(0, cut);
    const at = await this.entry(base || ".");
    if (at?.type !== "tree") return { from, found: [] };
    await this.ws.list(at.path);
    const name = word.slice(cut);
    return { from, found: this.ws.children(at.path).filter((e) => e.name.startsWith(name) && (name.startsWith(".") || !e.name.startsWith(".")) && (words[0] !== "cd" || e.type === "tree")).map((e) => base + e.name.replace(/[\s'"\\]/g, "\\$&") + (e.type === "tree" ? "/" : "")) };
  }

  /** A path of the project, from the current directory. */
  relative(path: string) {
    const here = this.dir ? this.dir.split("/") : [];
    const there = path.split("/");
    while (here.length && there.length > 1 && here[0] === there[0]) here.shift(), there.shift();
    return [...here.map(() => ".."), ...there].join("/");
  }
}

/** The terminals of a project. */
export interface Terminals {
  user: number;
  list: Shell[];
  /** The one on screen. */
  shown: Shell;
  /** It gets the keyboard when it's drawn. */
  focus: boolean;
}
const groups = new Map<number, Terminals>();
/** Changes when a terminal opens, closes, or goes on screen. */
export const terminals = store(0);
const changed = () => terminals.set((n) => n + 1);

window.addEventListener("pagehide", () => groups.forEach((x) => x.list.forEach((y) => y.close())));

export const terminalsOf = (ws: Workspace) => {
  let group = groups.get(ws.project.id);
  // Someone else has signed in.
  if (!group || group.user !== ws.user.id) {
    const shown = new Shell(ws, 1);
    groups.set(ws.project.id, (group = { user: ws.user.id, list: [shown], shown, focus: false }));
  }
  group.list.forEach((x) => (x.ws = ws));
  return group;
};

export const showTerminal = (group: Terminals, shell: Shell) => {
  group.shown = shell;
  group.focus = true;
  changed();
};

/** Another terminal, with the first number which is free. */
export const addTerminal = (ws: Workspace) => {
  const known = groups.has(ws.project.id);
  const group = terminalsOf(ws);
  if (!known) return showTerminal(group, group.shown);
  let number = 1;
  while (group.list.some((x) => x.number === number)) number++;
  const made = new Shell(ws, number);
  group.list.push(made);
  return showTerminal(group, made);
};

/** Tells if there is still one. */
export const closeTerminal = (group: Terminals, shell: Shell) => {
  shell.close();
  const at = group.list.indexOf(shell);
  group.list.splice(at, 1);
  if (!group.list.length) {
    groups.delete(shell.ws.project.id);
    return false;
  }
  if (group.shown === shell) showTerminal(group, group.list[Math.max(0, at - 1)]);
  else changed();
  return true;
};
