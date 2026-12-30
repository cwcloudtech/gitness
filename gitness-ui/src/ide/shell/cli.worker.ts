// The CLI of gitness and awk, compiled to WebAssembly (see the stage cli-build of the Dockerfile). Each one is only
// downloaded for its first command. In a worker, a command can be stopped, and doesn't freeze the page.

export type Tool = "gitness" | "awk";
export interface Run {
  tool: Tool;
  args: string[];
  env: Record<string, string>;
  input: string | null;
  /** It may take the whole screen. */
  size?: Size;
}
export interface Size {
  columns: number;
  rows: number;
}
/** What the user does on the whole screen. gitness-cli/tui/browser.go reads them. */
export type Input = ["key", name: string, ctrl: boolean, alt: boolean, shift: boolean] | ["text", string] | ["click", x: number, y: number] | ["wheel", by: number] | ["resize"];
export type ToCli = { run: Run } | { file: number; data: Uint8Array | null } | { press: Input; size: Size } | { edited: number; text: string; saved: boolean } | { of: number; text: string } | { of: number; code: number };
export type FromCli = { ready: true } | { text: string; error: boolean } | { open: string; id: number } | { code: number }
  | { edit: string; text: string; id: number } | { command: string[]; id: number; screen: boolean } | { stop: number };

interface GoRuntime {
  argv: string[];
  env: Record<string, string>;
  importObject: WebAssembly.Imports;
  exit: (code: number) => void;
  run: (instance: WebAssembly.Instance) => Promise<void>;
  _resume: () => void;
  _scheduledTimeouts: Map<number, ReturnType<typeof setTimeout>>;
}
type Done = (error: Error | null, result?: unknown) => void;
type Fs = Record<string, (...args: never[]) => unknown>;
const scope = globalThis as unknown as { Go: new () => GoRuntime; fs: Fs; postMessage: (m: FromCli) => void; onmessage: (e: MessageEvent<ToCli>) => void; terminal?: Terminal };

/** What a program on the whole screen asks to the page. */
interface Terminal extends Size {
  input?: (...input: Input) => void;
  edit: (name: string, text: string) => Promise<[string, boolean]>;
  run: (args: string[], write: ((text: string) => void) | null) => { done: Promise<number>; stop: () => void };
}
const edits = new Map<number, (answer: [string, boolean]) => void>();
const commands = new Map<number, { write: ((text: string) => void) | null; end: (code: number) => void }>();
const terminal = (size: Size): Terminal => ({
  ...size,
  edit: (name, text) => new Promise((resolve) => {
    edits.set(++ids, resolve);
    scope.postMessage({ edit: name, text, id: ids });
  }),
  run: (args, write) => {
    const id = ++ids;
    const done = new Promise<number>((end) => commands.set(id, { write, end }));
    scope.postMessage({ command: [...args], id, screen: !write });
    return { done, stop: () => scope.postMessage({ stop: id }) };
  },
});

const fail = (code: string) => Object.assign(new Error(code), { code });
const files = new Map<number, { data: Uint8Array; at: number }>();
const asked = new Map<number, (data: Uint8Array | null) => void>();
let ids = 10;

/** The files which a command reads are the ones of the Web IDE. */
const openFiles = () => {
  const decoders = [1, 2].map(() => new TextDecoder());
  const print = (fd: number, data: Uint8Array) => {
    scope.postMessage({ text: decoders[fd === 2 ? 1 : 0].decode(data, { stream: true }), error: fd === 2 });
    return data.length;
  };
  const stat = (size: number) => ({ isDirectory: () => false, dev: 0, ino: 0, mode: 0o100644, nlink: 1, uid: 0, gid: 0, rdev: 0, size, blksize: 4096, blocks: 0, atimeMs: 0, mtimeMs: 0, ctimeMs: 0 });
  Object.assign(scope.fs, {
    writeSync: print,
    write: (fd: number, data: Uint8Array, offset: number, length: number, _at: number | null, done: Done) => (fd > 2 ? done(fail("EBADF")) : done(null, print(fd, data.subarray(offset, offset + length)))),
    open: (path: string, flags: number, _mode: number, done: Done) => {
      // Only to read: the constants of the runtime are -1 for the other ways.
      if (flags) return done(fail("EROFS"));
      const id = ++ids;
      asked.set(id, (data) => {
        if (!data) return done(fail("ENOENT"));
        files.set(id, { data, at: 0 });
        done(null, id);
      });
      scope.postMessage({ open: path, id });
    },
    fstat: (fd: number, done: Done) => done(null, stat(files.get(fd)?.data.length ?? 0)),
    read: (fd: number, to: Uint8Array, offset: number, length: number, at: number | null, done: Done) => {
      const file = files.get(fd);
      if (!file) return done(null, 0);
      const part = file.data.subarray(at ?? file.at, (at ?? file.at) + length);
      to.set(part, offset);
      if (at === null) file.at += part.length;
      done(null, part.length);
    },
    close: (fd: number, done: Done) => {
      files.delete(fd);
      done(null);
    },
  });
};

const load = async (tool: Tool) => {
  const script = `${self.location.origin}/cli/wasm_exec.js`;
  const [res] = await Promise.all([fetch(`/cli/${tool}.wasm.gz`), import(/* @vite-ignore */ script)]);
  if (!res.ok || res.headers.get("Content-Type")?.startsWith("text/html")) throw new Error("this server doesn't have this program for the browser");
  let data = await res.arrayBuffer();
  // Some servers say that it's compressed: the browser has already read it.
  if (new Uint8Array(data)[0] === 0x1f) data = await new Response(new Blob([data]).stream().pipeThrough(new DecompressionStream("gzip"))).arrayBuffer();
  return WebAssembly.compile(data);
};
const programs: Partial<Record<Tool, Promise<WebAssembly.Module>>> = {};

const run = async ({ tool, args, env, input, size }: Run) => {
  let code = 0;
  try {
    programs[tool] ??= load(tool);
    const compiled = await programs[tool];
    openFiles();
    files.clear();
    files.set(0, { data: new TextEncoder().encode(input ?? ""), at: 0 });
    scope.postMessage({ ready: true });
    scope.terminal = size && terminal(size);
    const go = new scope.Go();
    go.argv = [tool, ...args];
    go.env = env;
    go.exit = (n) => (code = n);
    await go.run(await WebAssembly.instantiate(compiled, go.importObject));
    // What it still waited for would wake it up: its runtime takes this as an error.
    go._scheduledTimeouts.forEach((x) => clearTimeout(x));
    go._scheduledTimeouts.clear();
    go._resume = () => {};
  } catch (e) {
    delete programs[tool];
    code = 1;
    scope.postMessage({ text: `${tool}: ${(e as Error).message}\n`, error: true });
  }
  scope.terminal = undefined;
  edits.clear();
  commands.clear();
  scope.postMessage({ code });
};

scope.onmessage = ({ data }) => {
  if ("run" in data) return void run(data.run);
  if ("press" in data) {
    if (scope.terminal) Object.assign(scope.terminal, data.size).input?.(...data.press);
  } else if ("edited" in data) {
    edits.get(data.edited)?.([data.text, data.saved]);
    edits.delete(data.edited);
  } else if ("of" in data) {
    const command = commands.get(data.of);
    if ("text" in data) return command?.write?.(data.text);
    commands.delete(data.of);
    command?.end(data.code);
  } else {
    asked.get(data.file)?.(data.data);
    asked.delete(data.file);
  }
};
