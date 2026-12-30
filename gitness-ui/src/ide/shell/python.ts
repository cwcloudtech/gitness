import { apiUrl } from "../../lib/api";
import { join } from "../workspace";
import type { Workspace } from "../workspace";
import { Usage } from "./parse";
import type { Changes, FromPython, PythonRun, ToPython } from "./python.worker";
import type { Io, Program, Shell } from "./shell";

const VERSION = import.meta.env.PYTHON_INFO.python;
const HELP = `usage: python [-c code | -m module | file | -] [arguments]

Without anything, it's interactive. It's Python ${VERSION} with its standard library, in your browser:
no pip, no network, no threads and no other programs. The files are the ones of the terminal.
`;

/** The Python of a terminal. Each command starts a new one, which the end of the last one has already prepared. */
export class Python {
  private worker?: Worker;
  private end?: (code: number) => void;

  private prepare = () => (this.worker ??= new Worker(new URL("./python.worker.ts", import.meta.url), { type: "module", name: "python" }));

  /** Ends what runs, and forgets the next one. */
  stop() {
    this.worker?.terminate();
    this.worker = undefined;
    this.end?.(130);
  }

  run(run: PythonRun, io: Io, shell: Shell, ready: () => void) {
    return new Promise<number>((resolve) => {
      const worker = this.prepare();
      const { ws } = shell;
      const send = (m: ToPython) => worker.postMessage(m);
      const print = (text: string, error: boolean) => {
        try {
          (error ? io.err : io.out)(text);
        } catch {
          // Stopped.
        }
      };
      // A script can print thousands of lines at once: the screen takes them together.
      let texts: { text: string; error: boolean }[] = [];
      const flush = () => {
        const list = texts;
        texts = [];
        for (const x of list) print(x.text, x.error);
      };
      this.end = (code) => {
        this.end = undefined;
        shell.ask = undefined;
        resolve(code);
      };
      worker.onerror = (e) => {
        print(`python: ${e.message || "it can't start"}\n`, true);
        this.stop();
      };
      const answer = async (lines: (string | null)[]) => send({ lines, token: await shell.token() });
      // One at a time: a prompt comes after the files which are written.
      let last = Promise.resolve();
      const read = async (m: FromPython) => {
        if (this.worker !== worker) return;
        if ("ready" in m) return ready();
        if ("text" in m) {
          const same = texts.at(-1);
          if (same?.error === m.error) same.text += m.text;
          else if (texts.push(m) === 1) setTimeout(flush, 16);
          return;
        }
        flush();
        if ("changes" in m) {
          await apply(m.changes, ws, shell).catch((e: Error) => print(`python: ${e.message}\n`, true));
        } else if ("prompt" in m) {
          shell.ask = { prompt: m.prompt, answer };
          shell.touch();
        } else {
          const { code } = m;
          const { end } = this;
          worker.terminate();
          this.worker = undefined;
          this.prepare();
          end?.(code);
        }
      };
      worker.onmessage = ({ data }: MessageEvent<FromPython>) => void (last = last.then(() => read(data)));
      send({ run });
    });
  }
}

/** Gives the Web IDE what a script has changed. */
const apply = async ({ files, folders, removed }: Changes, ws: Workspace, shell: Shell) => {
  if (shell.ws !== ws) throw new Error("the branch has changed: the files aren't written");
  shell.writable();
  for (const x of removed) await ws.remove(x);
  for (const x of files) await ws.put(x.path, x.data);
  for (const x of folders) if (!(await ws.at(x))) await ws.createFolder(x);
};

export const python: Program = async (args, io, shell) => {
  const { ws } = shell;
  let kind: PythonRun["kind"] | undefined;
  let what = "";
  let at = 0;
  for (; at < args.length && !kind; at++) {
    const arg = args[at];
    if (arg === "-V" || arg === "--version") return io.out(`Python ${VERSION}\n`);
    if (arg === "-h" || arg === "--help") return io.out(HELP);
    // They change nothing here.
    if (["-u", "-B"].includes(arg)) continue;
    if (arg === "-") kind = "input";
    else if (/^-[cm]/.test(arg)) {
      kind = arg[1] === "c" ? "code" : "module";
      if (arg.length === 2 && ++at >= args.length) throw new Usage(`argument expected for the ${arg} option`);
      what = arg.slice(2) || args[at];
    } else if (arg.startsWith("-")) throw new Usage(`unknown option ${arg}\n${HELP}`);
    else {
      kind = "file";
      const entry = await shell.entry(arg);
      if (!entry) {
        io.err(`python: can't open file '${arg}': [Errno 2] No such file or directory\n`);
        return 2;
      }
      if (entry.type !== "blob") throw new Error(`can't find '__main__' module in '${arg}'`);
      what = arg;
    }
  }
  kind ??= io.input === null ? "console" : "input";
  if (kind === "input" && io.input === null) kind = "console";
  if (kind === "console" && !io.screen) throw new Error("the interactive mode needs the screen");

  const home = `/home/${ws.user.username}`;
  const root = ws.project.path ? `${home}/${ws.project.path}` : home;
  const real = (path: string) => (path === "~" || path.startsWith("~/") ? home + path.slice(1) : path);
  // In this terminal, / is the project.
  const file = /^[~/]/.test(what) ? join(root, shell.resolve(what)!) : what;
  const names = { file, code: "-c", module: "-m", input: "-", console: "" };
  const files = await ws.files().catch(async () => {
    // Too many of them: only the ones around.
    const some = shell.dir ? await ws.files(shell.dir).catch(() => []) : [];
    if (!some.length) io.err("python: this project has too many files, so Python doesn't see them. Go to one of its folders with cd.\n");
    return some;
  });
  return shell.python({
    kind, what: kind === "file" ? file : what, args: [names[kind], ...args.slice(at).map(real)],
    input: kind === "console" || (kind !== "input" && io.input === null) ? null : io.input,
    screen: io.screen, columns: shell.size.columns, user: ws.user.username, project: ws.project.path, dir: shell.dir, files,
    source: { url: new URL(apiUrl(`/projects/${ws.project.id}/repository/files`), window.location.origin).href, ref: ws.head, token: await shell.token() },
  }, io);
};
