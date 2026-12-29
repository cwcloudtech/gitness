// CPython, compiled to WebAssembly by Pyodide. Each command has its own worker, so nothing stays from one to the next.
import { loadPyodide } from "pyodide";
import bootstrap from "./run.py?raw";

export interface ProjectFile {
  path: string;
  /** Its path in the branch. */
  from: string;
  type: "tree" | "blob";
  mode?: string;
  /** What it has, when it isn't what the branch has. */
  data?: Uint8Array;
}
export interface PythonRun {
  kind: "file" | "code" | "module" | "input" | "console";
  /** A file, some code or a module. */
  what: string;
  args: string[];
  input: string | null;
  /** The text goes to the screen. */
  screen: boolean;
  columns: number;
  /** /home/{user}/{project} is the project, dir the current directory in it. */
  user: string;
  project: string;
  dir: string;
  files: ProjectFile[];
  /** Where the files of the branch are read. */
  source: { url: string; ref: string; token: string };
}
export interface Changes {
  files: { path: string; data: Uint8Array }[];
  folders: string[];
  removed: { path: string; type: "tree" | "blob" }[];
}
/** line: null is Ctrl+C. */
export type ToPython = { run: PythonRun } | { lines: (string | null)[]; token: string };
export type FromPython = { ready: true } | { text: string; error: boolean } | { changes: Changes } | { prompt: string } | { code: number };

/** What this file uses of the file system of Emscripten. */
interface Node {
  mode: number;
  contents: unknown;
  usedBytes: number;
  node_ops: Record<string, (...args: never[]) => unknown>;
  stream_ops: Record<string, (...args: never[]) => unknown>;
}
interface Fs {
  lookupPath: (path: string) => { node: Node };
  mkdirTree: (path: string) => void;
  writeFile: (path: string, data: Uint8Array | string) => void;
  readFile: (path: string) => Uint8Array;
  chmod: (path: string, mode: number) => void;
  chdir: (path: string) => void;
  isDir: (mode: number) => boolean;
  isFile: (mode: number) => boolean;
  ErrnoError: new (code: number) => Error;
}
type Talk = (line?: string) => string | number;

const scope = globalThis as unknown as { postMessage: (m: FromPython) => void; onmessage: (e: MessageEvent<ToPython>) => void; fetch: typeof fetch };
const EIO = 29;
const files = import.meta.env.PYTHON_FILES;

const start = async () => {
  const real = scope.fetch;
  // Pyodide reads its own program with fetch: it's compressed here.
  scope.fetch = async (input, init) => {
    const url = String(input instanceof Request ? input.url : input);
    if (!url.endsWith("pyodide.asm.wasm")) return real.call(scope, input, init);
    const res = await real.call(scope, `${files}pyodide.asm.wasm.gz`);
    if (!res.ok || res.headers.get("Content-Type")?.startsWith("text/html")) throw new Error("this server doesn't have Python for the browser");
    let data = await res.arrayBuffer();
    // Some servers say that it's compressed: the browser has already read it.
    if (new Uint8Array(data)[0] === 0x1f) data = await new Response(new Blob([data]).stream().pipeThrough(new DecompressionStream("gzip"))).arrayBuffer();
    return new Response(data, { headers: { "Content-Type": "application/wasm" } });
  };
  const { default: createPyodideModule } = await import(/* @vite-ignore */ `${self.location.origin}${files}pyodide.asm.js`);
  return loadPyodide({
    indexURL: files, packageBaseUrl: files, lockFileContents: { info: import.meta.env.PYTHON_INFO, packages: {} }, createPyodideModule,
    // The scripts don't see the page.
    jsglobals: {}, env: { HOME: "/home", TERM: "xterm-256color", LANG: "C.UTF-8" },
  } as unknown as Parameters<typeof loadPyodide>[0]);
};

/** A script comes from a repository: it can't send requests with the session of who runs it. Gives what reads the files. */
const closeNetwork = () => {
  const Request = XMLHttpRequest;
  const { open, send, setRequestHeader } = Request.prototype;
  for (const name of ["fetch", "XMLHttpRequest", "WebSocket", "WebSocketStream", "WebTransport", "EventSource", "importScripts", "Worker", "BroadcastChannel", "indexedDB", "caches", "cookieStore"]) {
    for (let at: object | null = globalThis; at; at = Object.getPrototypeOf(at)) if (Object.hasOwn(at, name)) Object.defineProperty(at, name, { value: undefined });
  }
  return (url: string, token: string) => {
    const x = new Request();
    // At once: Python waits for its file.
    open.call(x, "GET", url, false);
    x.responseType = "arraybuffer";
    setRequestHeader.call(x, "Private-Token", token);
    send.call(x);
    if (x.status !== 200) throw new Error(`${x.status}`);
    return new Uint8Array(x.response as ArrayBuffer);
  };
};

const starting = start();
starting.catch(() => {});
let source: PythonRun["source"];
let talk: Talk | undefined;
let sync: () => void;
let prompt = "";

const say = (text: string, error: boolean) => text && scope.postMessage({ text, error });

/** Puts the project in the file system. A file is only read when a script needs it. */
const mount = (fs: Fs, root: string, run: PythonRun, read: ReturnType<typeof closeNetwork>) => {
  let known = new Map<string, Node | null>();
  const touched = new Set<Node>();
  const follow = (path: string, load?: () => Uint8Array) => {
    const { node } = fs.lookupPath(`${root}/${path}`);
    const { node_ops, stream_ops } = node;
    const fill = () => {
      if (!load) return;
      try {
        node.contents = load();
      } catch {
        say(`${path} can't be read\n`, true);
        throw new fs.ErrnoError(EIO);
      }
      node.usedBytes = (node.contents as Uint8Array).length;
      load = undefined;
    };
    node.node_ops = {
      ...node_ops,
      getattr: (x: never) => {
        fill();
        return node_ops.getattr(x);
      },
      setattr: (x: never, to: never) => {
        const { size } = to as { size?: number };
        if (size) fill();
        if (size !== undefined) (load = undefined), touched.add(node);
        return node_ops.setattr(x, to);
      },
    };
    node.stream_ops = {
      ...stream_ops,
      open: fill,
      write: (...args: never[]) => {
        touched.add(node);
        return stream_ops.write(...args);
      },
    };
    return node;
  };
  fs.mkdirTree(root);
  for (const { path, from, type, mode, data } of run.files) {
    if (type === "tree") {
      fs.mkdirTree(`${root}/${path}`);
      known.set(path, null);
      continue;
    }
    fs.writeFile(`${root}/${path}`, data ?? "");
    if (mode === "100755") fs.chmod(`${root}/${path}`, 0o755);
    known.set(path, follow(path, data ? undefined : () => read(`${source.url}/${encodeURIComponent(from)}/raw?ref=${encodeURIComponent(source.ref)}`, source.token)));
  }

  /** Sends what the scripts have changed. */
  sync = () => {
    const now = new Map<string, Node | null>();
    const changes: Changes = { files: [], folders: [], removed: [] };
    const visit = (dir: string, node: Node) => {
      for (const [name, child] of Object.entries(node.contents as Record<string, Node>)) {
        const path = dir ? `${dir}/${name}` : name;
        if (fs.isDir(child.mode)) {
          now.set(path, null);
          if (known.get(path) !== null) changes.folders.push(path);
          visit(path, child);
        } else if (fs.isFile(child.mode)) {
          now.set(path, child);
          if (known.get(path) !== child || touched.has(child)) changes.files.push({ path, data: fs.readFile(`${root}/${path}`).slice() });
        }
      }
    };
    visit("", fs.lookupPath(root).node);
    for (const [path, node] of known) {
      const parent = path.slice(0, Math.max(0, path.lastIndexOf("/")));
      const there = now.get(path);
      const gone = there === undefined || (there === null) !== (node === null);
      // A directory takes with it what it had.
      if (gone && (!parent || now.get(parent) === null)) changes.removed.push({ path, type: node ? "blob" : "tree" });
    }
    for (const [path, node] of now) if (node && known.get(path) !== node) follow(path);
    known = now;
    touched.clear();
    if (changes.files.length || changes.folders.length || changes.removed.length) scope.postMessage({ changes });
  };
};

const run = async (r: PythonRun) => {
  let code = 1;
  try {
    const py = await starting;
    const read = closeNetwork();
    const fs = py.FS as unknown as Fs;
    const home = `/home/${r.user}`;
    const root = r.project ? `${home}/${r.project}` : home;
    source = r.source;
    mount(fs, root, r, read);
    fs.chdir(r.dir ? `${root}/${r.dir}` : root);
    let left = new TextEncoder().encode(r.input ?? "");
    let asked = false;
    const writer = (error: boolean) => {
      const decoder = new TextDecoder();
      return (data: Uint8Array) => {
        say(decoder.decode(data, { stream: true }), error);
        return data.length;
      };
    };
    py.setStdout({ write: writer(false), isatty: r.screen });
    py.setStderr({ write: writer(true), isatty: false });
    py.setStdin({
      read: (to: Uint8Array) => {
        if (r.input === null) asked = true;
        const part = left.subarray(0, to.length);
        to.set(part);
        left = left.subarray(part.length);
        return part.length;
      },
      isatty: false,
    });
    const names = py.toPy({});
    py.runPython(`import os\nos.environ.update(HOME=${JSON.stringify(home)}, USER=${JSON.stringify(r.user)}, PWD=os.getcwd(), COLUMNS="${r.columns}", LINES="24")\ndel os`, { globals: names });
    py.runPython(bootstrap, { globals: names, filename: "<gitness>" });
    scope.postMessage({ ready: true });
    if (r.kind === "console") {
      say(`Python ${import.meta.env.PYTHON_INFO.python}, in your browser. Ctrl+D or exit() to leave.\n`, false);
      talk = names.get("talk") as Talk;
      prompt = String(talk());
      return scope.postMessage({ prompt });
    }
    code = (names.get("run") as (kind: string, what: string, argv: unknown) => number)(r.kind, r.kind === "input" ? r.input ?? "" : r.what, py.toPy(r.args));
    if (asked) say('input() can\'t ask here. Give it its text with a tube: echo "text" | python script.py\n', true);
    sync();
  } catch (e) {
    say(`python: ${(e as Error).message}\n`, true);
  }
  scope.postMessage({ code });
};

scope.onmessage = ({ data }) => {
  if ("run" in data) return void run(data.run);
  source.token = data.token;
  for (const line of data.lines) {
    if (line !== null) say(`${prompt}${line}\n`, false);
    const next = talk!(line ?? undefined);
    if (typeof next === "number") {
      sync();
      return scope.postMessage({ code: next });
    }
    prompt = next;
  }
  sync();
  scope.postMessage({ prompt });
};
