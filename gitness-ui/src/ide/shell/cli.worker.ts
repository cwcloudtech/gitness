// The CLI of gitness and awk, compiled to WebAssembly (see the stage cli-build of the Dockerfile). Each one is only
// downloaded for its first command. In a worker, a command can be stopped, and doesn't freeze the page.

export type Tool = "gitness" | "awk";
export interface Run {
  tool: Tool;
  args: string[];
  env: Record<string, string>;
  input: string | null;
}
export type ToCli = { run: Run } | { file: number; data: Uint8Array | null };
export type FromCli = { ready: true } | { text: string; error: boolean } | { open: string; id: number } | { code: number };

interface GoRuntime {
  argv: string[];
  env: Record<string, string>;
  importObject: WebAssembly.Imports;
  exit: (code: number) => void;
  run: (instance: WebAssembly.Instance) => Promise<void>;
}
type Done = (error: Error | null, result?: unknown) => void;
type Fs = Record<string, (...args: never[]) => unknown>;
const scope = globalThis as unknown as { Go: new () => GoRuntime; fs: Fs; postMessage: (m: FromCli) => void; onmessage: (e: MessageEvent<ToCli>) => void };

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

const run = async ({ tool, args, env, input }: Run) => {
  let code = 0;
  try {
    programs[tool] ??= load(tool);
    const compiled = await programs[tool];
    openFiles();
    files.clear();
    files.set(0, { data: new TextEncoder().encode(input ?? ""), at: 0 });
    scope.postMessage({ ready: true });
    const go = new scope.Go();
    go.argv = [tool, ...args];
    go.env = env;
    go.exit = (n) => (code = n);
    await go.run(await WebAssembly.instantiate(compiled, go.importObject));
  } catch (e) {
    delete programs[tool];
    code = 1;
    scope.postMessage({ text: `${tool}: ${(e as Error).message}\n`, error: true });
  }
  scope.postMessage({ code });
};

scope.onmessage = ({ data }) => {
  if ("run" in data) return void run(data.run);
  asked.get(data.file)?.(data.data);
  asked.delete(data.file);
};
