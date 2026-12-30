import { AnsiLog } from "../../lib/ansi";
import { api, apiUrl, clientOf, send } from "../../lib/api";
import { store } from "../../lib/store";
import type { TerminalToken } from "../../types";
import { Cli } from "./cli";
import type { Around } from "./cli";
import { dim, red } from "./colors";

export interface Prompt {
  user: string;
  dir: string;
  branch?: string;
  dirty?: boolean;
}
export type Part = { log: AnsiLog } | { path: string; code: string };
export interface Block {
  id: number;
  prompt?: Prompt;
  line?: string;
  parts: Part[];
  version: number;
  /** What it waits for. */
  note?: string;
}
/** The command which runs. */
export interface Job {
  stopped: boolean;
}
export type Print = Pick<Around, "input"> & { screen?: boolean; out: (text: string) => void; err: (text: string) => void };

export class Stopped extends Error {}
const MOST_BLOCKS = 200;
const MOST_LINES = 20000;
let ids = 0;

/** What every terminal has: its screen, its history, its token, and the CLI of gitness. */
export abstract class Console {
  version = store(0);
  blocks: Block[] = [];
  history: string[] = [];
  columns = 80;
  busy = false;
  /** The command which runs waits for lines. null is Ctrl+C. */
  ask?: { prompt: string; answer: (lines: (string | null)[]) => void };
  /** What was typed for it. */
  answers: string[] = [];
  /** What is typed, while another terminal is on screen. */
  line = "";
  /** Ctrl+D closes it. */
  leave?: () => void;
  private programs = new Cli();
  private job?: Job;
  private key?: { value: Promise<string>; known?: string; ends: number };

  /** Closed for good: no more tokens. */
  protected over = false;

  /** What its token is for. */
  protected abstract readonly use: "web_ide" | "web_cli";
  abstract get prompt(): Prompt;
  /** Tells if a command exists. */
  abstract knows(name: string): boolean;
  /** What can end the last word of a line, and where this word starts. */
  abstract complete(line: string): Promise<{ from: number; found: string[] }>;
  protected abstract execute(line: string, block: Block, job: Job): Promise<unknown>;
  /** What gitness knows of the page. */
  protected abstract env(): Record<string, string>;
  /** Stops the programs. */
  protected end() {
    this.programs.stop();
  }
  protected begin() {}
  /** A command has ended, or was stopped. */
  protected release() {}

  // --- The token ---

  /** The one of this opening of the terminal. A new one replaces it a little before its end. */
  token = (): Promise<string> => {
    if (this.over) return Promise.reject(new Stopped());
    if (!this.key || this.key.ends < Date.now()) {
      const made = api.post<TerminalToken>("/v1/user/terminal-token", { for: this.use }).then((x) => {
        key.ends = Date.now() + (x.expires_in - 60) * 1000;
        return (key.known = x.token);
      });
      const key: NonNullable<Console["key"]> = (this.key = { value: made, ends: Infinity });
      made.catch(() => {
        if (this.key === key) this.key = undefined;
      });
    }
    return this.key.value;
  };
  protected api = clientOf(this.token);

  /** The terminal closes: its token ends with it. */
  close = () => {
    if (this.busy) this.stop();
    this.end();
    const key = this.key;
    this.key = undefined;
    const revoke = (token: string) => send("DELETE", apiUrl("/personal_access_tokens/self"), undefined, { keepalive: true, headers: { "Private-Token": token } }).catch(() => {});
    // At once: the page may be closing. If it fails, the token expires on its own.
    if (key?.known) revoke(key.known);
    else key?.value.then(revoke, () => {});
  };

  touch = () => this.version.set((n) => n + 1);

  protected block(line?: string): Block {
    const made: Block = { id: ++ids, parts: [], version: 0, ...(line !== undefined && { prompt: this.prompt, line }) };
    this.blocks = [...this.blocks.slice(-MOST_BLOCKS), made];
    return made;
  }

  protected print(block: Block, text: string) {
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
    this.begin();
    try {
      await this.execute(text, block, job);
    } catch (e) {
      if (!(e instanceof Stopped)) this.print(block, `${red((e as Error).message)}\n`);
    }
    if (this.job !== job) return;
    this.release();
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
      this.release();
      this.job = undefined;
      this.busy = false;
      this.end();
      const block = this.blocks.at(-1)!;
      block.note = undefined;
      this.print(block, "^C\n");
    } else {
      this.block(`${typed}^C`);
      this.touch();
    }
  }

  /** Gives a file to a program. */
  protected open?: (path: string) => Promise<Uint8Array | null>;

  /** Tells that a program is loading, until it's ready. */
  protected loading(tool: string) {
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

  /** Runs a program made with WebAssembly. */
  cli = async (tool: "gitness" | "awk", args: string[], io: Print) => {
    const token = tool === "gitness" ? await this.token() : undefined;
    const ready = this.loading(tool);
    return this.programs.run(tool, args, {
      env: { ...this.env(), ...(io.screen && { COLUMNS: String(this.columns) }) }, // for its tables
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
      read: this.open,
    }).finally(ready);
  };

  /** What gitness knows after some words. */
  protected async words(words: string[]) {
    let text = "";
    await this.cli("gitness", ["__complete", ...words.slice(1)], { input: null, out: (x) => (text += x), err: () => {} });
    const lines = text.split("\n").filter((x) => x && !/^:\d+$/.test(x) && !x.startsWith("_activeHelp_"));
    return lines.map((x) => x.split("\t")[0]).filter((x) => x.startsWith(words.at(-1)!));
  }
}
