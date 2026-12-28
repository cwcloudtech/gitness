import type { editor } from "monaco-editor/editor/editor.api";
import { t } from "../i18n";
import { ApiError, api, enc } from "../lib/api";
import type { Client } from "../lib/api";
import { encodeData, encodeText } from "../lib/format";
import { store } from "../lib/store";
import type { Branch, Commit, Compare, Project, RepositoryFile, TreeEntry, User } from "../types";
import { languageOf, monaco } from "../ui/monaco";
import { drafts } from "./drafts";

/** A file which is open or changed. */
export interface Doc {
  id: number;
  path: string;
  /** Its path in the branch: none for a new file. */
  from?: string;
  /** The last commit which changed it. */
  last?: string;
  /** Its text. */
  model?: editor.ITextModel;
  /** The text which the branch has. */
  base: string;
  /** The mark which starts some texts: the editor drops it. */
  bom?: boolean;
  /** What isn't a text, in Base64. */
  data?: string;
  changed: boolean;
}

export type State = "A" | "M" | "R" | "D";
export interface Change {
  path: string;
  from?: string;
  state: State;
  doc?: Doc;
}

/** kind: the file, its changes, or what it looks like (Markdown, SVG). Without a doc: a deleted file. */
export interface Tab {
  id: number;
  kind: "file" | "diff" | "preview";
  doc?: Doc;
  path: string;
  /** A tab in italic is replaced by the next file. */
  kept: boolean;
}

export interface Entry {
  path: string;
  name: string;
  type: TreeEntry["type"];
  mode?: string;
}

interface Draft {
  head: string;
  docs: (Omit<Doc, "id" | "model"> & { text?: string })[];
  removed: string[];
  gone: string[];
  folders: string[];
  staged: string[];
}

const MAX = 100;
export const nameOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);
export const dirOf = (path: string) => path.slice(0, Math.max(0, path.lastIndexOf("/")));
export const join = (dir: string, name: string) => (dir ? `${dir}/${name}` : name);
const within = (dir: string, path: string) => !dir || path.startsWith(`${dir}/`);
/** The directories around a path, the closest first. */
const above = (path: string) => {
  const out: string[] = [];
  for (let dir = dirOf(path); dir; dir = dirOf(dir)) out.push(dir);
  return out;
};

/** The text of a file, or null when it isn't one in UTF-8: writing it back would break it. */
const bytes = (base64: string) => Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
const read = (base64: string) => textOf(bytes(base64));
const textOf = (data: Uint8Array) => {
  if (data.subarray(0, 8000).includes(0)) return null;
  try {
    return new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(data);
  } catch {
    return null;
  }
};

export const cleanPath = (path: string) => {
  const parts = path.trim().split("/").filter(Boolean);
  if (!parts.length || parts.some((x) => x === "." || x === "..") || parts[0].toLowerCase() === ".git") throw new Error(t("This name can't be used"));
  return parts.join("/");
};

let ids = 0;

/** The files of a branch, and what is changed in them until it's committed. */
export class Workspace {
  readonly id = ++ids;
  /** Grows at each change of what is on screen. */
  version = store(0);
  branch: string;
  /** The commit which the files are read from: "" in an empty repository. */
  head = "";
  isBranch = false;
  canPush = false;
  editable = false;
  docs: Doc[] = [];
  tabs: Tab[] = [];
  active?: Tab;
  staged = new Set<string>();
  /** The content of the directories, once read. */
  private listed = new Map<string, TreeEntry[]>();
  private reading = new Map<string, Promise<void>>();
  /** The directories which only `walk` has read, and where it went. */
  private passed = new Set<string>();
  private walked = new Set<string>();
  /** The texts which the terminal has read. */
  private texts = new Map<string, string | null>();
  private removed = new Set<string>();
  /** The directories which are deleted or renamed, and the new ones which are still empty. */
  private gone = new Set<string>();
  private folders = new Set<string>();
  private key = "";
  private timer = 0;
  private closed = false;

  /** The terminal gives its own, with its token, while a command runs. */
  api: Client = api;

  constructor(readonly project: Project, readonly user: User, ref: string, private developer: boolean) {
    this.branch = ref;
  }

  private get url() {
    return `/projects/${this.project.id}/repository`;
  }

  touch = () => {
    this.version.set((n) => n + 1);
    this.save();
  };

  // --- The branch ---

  private async findBranch(name: string) {
    if (this.project.empty_repo) return undefined;
    const list = await this.api.all<Branch>(`${this.url}/branches`, { search: `^${name}$` });
    return list.find((b) => b.name === name);
  }

  private async findHead() {
    const { project, branch } = this;
    const own = await this.findBranch(branch);
    this.isBranch = !!own || project.empty_repo;
    this.canPush = project.empty_repo || (!!own && own.can_push !== false);
    this.editable = this.developer && !project.archived;
    if (own) return own.commit.id;
    if (project.empty_repo) return "";
    return (await this.api.get<Commit>(`${this.url}/commits/${enc(branch)}`)).id;
  }

  /** Opens the branch, with the changes kept in this browser. Gives the files which someone else changed since. */
  async start() {
    this.key = `${this.user.id}:${this.project.id}:${this.branch}`;
    const latest = await this.findHead();
    this.head = latest;
    const draft = this.editable ? await drafts.read<Draft>(this.key).catch(() => undefined) : undefined;
    if (draft) {
      this.head = draft.head;
      for (const { text, ...doc } of draft.docs) {
        const made = this.add(doc);
        if (text !== undefined) this.attach(made, text);
      }
      this.removed = new Set(draft.removed);
      this.gone = new Set(draft.gone);
      this.folders = new Set(draft.folders);
      this.staged = new Set(draft.staged);
    }
    const conflicts = this.head === latest ? [] : await this.follow(latest);
    await this.list("");
    return conflicts;
  }

  /** Reads what the others have pushed. Gives the changed files which they changed too. */
  async sync() {
    const latest = await this.findHead();
    return latest === this.head ? null : this.follow(latest);
  }

  private async follow(latest: string) {
    const before = this.head;
    // Without the former commit, after a forced push, every file may have changed.
    const diffs = before ? await this.api.get<Compare>(`${this.url}/compare`, { from: before, to: latest, straight: true }).catch(() => null) : null;
    const touched = diffs && !diffs.compare_timeout ? new Set(diffs.diffs.flatMap((d) => [d.old_path, d.new_path])) : null;
    const hit = (path: string) => !touched || touched.has(path);
    this.head = latest;
    const conflicts: string[] = [];
    for (const doc of [...this.docs]) {
      const source = doc.from ?? doc.path;
      if (!hit(source)) continue;
      const file = await this.fetch(source);
      if (!doc.from) {
        // A new file, which the branch now has too.
        if (!file) continue;
        doc.from = source;
      } else if (!file) {
        if (doc.changed) {
          doc.from = undefined;
          conflicts.push(doc.path);
        } else this.drop(doc);
        continue;
      }
      doc.last = file.last_commit_id;
      const text = read(file.content);
      const mine = doc.model?.getValue();
      if (!doc.changed) {
        if (doc.model && text !== null) this.attach(doc, text);
        else if (doc.model || doc.data !== undefined) this.fill(doc, file);
      } else {
        if (doc.model && text !== null) {
          doc.base = this.normal(text);
          doc.changed = mine !== doc.base;
        } else doc.changed = doc.data !== file.content;
        if (doc.changed) conflicts.push(doc.path);
      }
    }
    for (const path of [...this.removed]) {
      if (!hit(path)) continue;
      if (await this.fetch(path)) conflicts.push(path);
      else this.removed.delete(path);
    }
    await this.relist();
    this.touch();
    return conflicts;
  }

  // --- The files of the branch ---

  private fetch(path: string) {
    return this.api.get<RepositoryFile>(`${this.url}/files/${enc(path)}`, { ref: this.head }).catch((e: ApiError) => {
      if (e.status !== 404) throw e;
      return null;
    });
  }

  private async relist() {
    const dirs = [...this.listed.keys()].filter((dir) => !this.passed.has(dir));
    this.listed.clear();
    this.passed.clear();
    this.walked.clear();
    this.texts.clear();
    await Promise.all(dirs.map((dir) => this.list(dir).catch(() => {})));
  }

  isListed = (dir: string) => this.listed.has(dir) || !this.head;

  /** Reads a directory. */
  async list(dir: string): Promise<void> {
    this.passed.delete(dir);
    if (this.isListed(dir)) return;
    const key = `${this.head}:${dir}`;
    const reading = this.reading.get(key) || this.readDir(dir).finally(() => this.reading.delete(key));
    this.reading.set(key, reading);
    await reading;
  }

  private async readDir(dir: string) {
    const { head } = this;
    if (dir) await this.list(dirOf(dir));
    // A new directory isn't in the branch.
    const known = !dir || this.listed.get(dirOf(dir))?.some((e) => e.path === dir && e.type === "tree");
    const entries = known ? await this.api.all<TreeEntry>(`${this.url}/tree`, { ref: head, path: dir }, MAX) : [];
    if (head !== this.head) return;
    this.listed.set(dir, entries);
    this.version.set((n) => n + 1);
  }

  private isGone = (path: string) => this.gone.has(path) || above(path).some((x) => this.gone.has(x));

  /** What a directory has now, the directories first. */
  children(dir: string): Entry[] {
    const moved = new Set(this.docs.filter((d) => d.from && d.from !== d.path).map((d) => d.from));
    const out = new Map<string, Entry>();
    for (const { path, name, type, mode } of this.listed.get(dir) || []) {
      if (type === "tree" ? !this.isGone(path) : !moved.has(path) && !this.removed.has(path)) out.set(path, { path, name, type, mode });
    }
    const put = (path: string, type: "blob" | "tree") => {
      if (!within(dir, path)) return;
      const rest = path.slice(dir ? dir.length + 1 : 0);
      const cut = rest.indexOf("/");
      const name = cut < 0 ? rest : rest.slice(0, cut);
      const at = join(dir, name);
      if (!out.has(at)) out.set(at, { path: at, name, type: cut < 0 ? type : "tree" });
    };
    this.docs.forEach((d) => d.from !== d.path && put(d.path, "blob"));
    this.folders.forEach((path) => put(path, "tree"));
    const rank = (e: Entry) => (e.type === "tree" ? 0 : 1);
    return [...out.values()].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name, undefined, { numeric: true }));
  }

  /** What is at a path now. */
  async at(path: string) {
    const dir = dirOf(path);
    await this.list(dir);
    return this.children(dir).find((e) => e.path === path);
  }

  /** What a directory has at all its levels, in order. */
  async walk(dir: string): Promise<Entry[]> {
    if (this.head && !["", dir, ...above(dir)].some((x) => this.walked.has(x))) {
      const { head } = this;
      const list = await this.api.all<TreeEntry>(`${this.url}/tree`, { ref: head, path: dir, recursive: true }, MAX).catch((e: ApiError) => {
        if (e.status !== 404) throw e;
        return [];
      });
      if (list.length >= MAX * 100) throw new Error(t("This folder has too many files"));
      if (head === this.head) {
        const found = new Map<string, TreeEntry[]>([[dir, []]]);
        list.forEach((e) => e.type === "tree" && found.set(e.path, []));
        list.forEach((e) => found.get(dirOf(e.path))?.push(e));
        found.forEach((entries, at) => {
          if (this.listed.has(at)) return;
          this.listed.set(at, entries);
          this.passed.add(at);
        });
        this.walked.add(dir);
      }
    }
    const visit = (at: string): Entry[] => this.children(at).flatMap((e) => (e.type === "tree" ? [e, ...visit(e.path)] : [e]));
    return visit(dir);
  }

  /** The text which a file has now, without opening it: null when it isn't one. */
  async peek(path: string): Promise<string | null> {
    const doc = this.find(path);
    if (doc?.model) return (doc.bom ? "\ufeff" : "") + doc.model.getValue();
    if (doc?.data !== undefined) return read(doc.data);
    const from = doc?.from ?? path;
    const known = this.texts.get(from);
    if (known !== undefined) return known;
    const { head } = this;
    const file = await this.fetch(from);
    if (!file) throw new ApiError(t("This file doesn't exist"), 404);
    const text = read(file.content);
    if (head === this.head) {
      if (this.texts.size >= 1000) this.texts.clear();
      this.texts.set(from, text);
    }
    return text;
  }

  /** Gives a text to a file, made if it isn't there. */
  async write(path: string, text: string) {
    path = cleanPath(path);
    if ((await this.at(path))?.type !== "blob") return void (await this.create(path, encodeText(text)));
    const doc = await this.doc(path);
    // As typed in the editor: it can be undone.
    if (doc.model) doc.model.pushEditOperations([], [{ range: doc.model.getFullModelRange(), text: text.replace(/^\ufeff/, "") }], () => null);
    else await this.create(path, encodeText(text));
    this.release(doc);
  }

  /** Gives any content to a file, made if it isn't there. */
  async put(path: string, data: Uint8Array) {
    const text = textOf(data);
    if (text === null) await this.create(path, encodeData(data));
    else await this.write(path, text);
  }

  /** What a directory has at all its levels, with the content of what is changed. */
  async files(dir = "") {
    const list = await this.walk(dir);
    return list.map(({ path, type, mode }) => {
      const doc = this.find(path);
      const mine = doc && (doc.changed || !doc.from);
      return { path, from: doc?.from ?? path, type: type === "blob" ? ("blob" as const) : ("tree" as const), mode, data: mine ? bytes(this.content(doc).content) : undefined };
    });
  }

  /** The files of a directory, at all its levels. */
  private async inside(dir: string) {
    const mine = this.docs.filter((d) => within(dir, d.path)).map((d) => d.path);
    const list = this.head
      ? await this.api.all<TreeEntry>(`${this.url}/tree`, { ref: this.head, path: dir, recursive: true }, MAX).catch((e: ApiError) => {
          if (e.status !== 404) throw e;
          return [];
        })
      : [];
    if (list.length >= MAX * 100) throw new Error(t("This folder has too many files"));
    const elsewhere = new Set(this.docs.map((d) => d.from));
    if (list.some((e) => e.type === "commit")) throw new Error(t("This folder has a submodule: it can only be changed with git"));
    return [...new Set([...mine, ...list.filter((e) => e.type !== "tree" && !elsewhere.has(e.path) && !this.removed.has(e.path)).map((e) => e.path)])];
  }

  // --- The open files ---

  private add(doc: Partial<Doc> & { path: string }) {
    const made: Doc = { base: "", changed: false, ...doc, id: ++ids };
    this.docs.push(made);
    return made;
  }

  /** The text as the editor gives it back: with a single kind of line endings. */
  private normal(text: string) {
    const model = monaco.editor.createModel(text);
    const out = model.getValue();
    model.dispose();
    return out;
  }

  private attach(doc: Doc, text: string) {
    if (text.startsWith("\ufeff")) {
      doc.bom = true;
      text = text.slice(1);
    }
    if (doc.model) {
      // Not changed by us: it takes the text of the branch.
      doc.base = this.normal(text);
      doc.model.setValue(text);
      return;
    }
    const model = monaco.editor.createModel(text, languageOf(doc.path, text));
    model.updateOptions({ tabSize: 2 });
    model.detectIndentation(!/(^|\/)(gnu)?makefile$|\.(go|mk)$/i.test(doc.path), 2);
    doc.model = model;
    if (!doc.changed) doc.base = model.getValue();
    model.onDidChangeContent(() => {
      const before = doc.changed;
      doc.changed = !doc.from || model.getValueLength() !== doc.base.length || model.getValue() !== doc.base;
      this.tabs.forEach((x) => x.doc === doc && (x.kept = true));
      if (before === doc.changed) return this.save();
      if (!doc.changed) this.staged.delete(doc.path);
      this.touch();
    });
  }

  private fill(doc: Doc, file: RepositoryFile) {
    const text = read(file.content);
    doc.last = file.last_commit_id;
    if (text === null) {
      doc.model?.dispose();
      doc.model = undefined;
      doc.data = file.content;
    } else {
      doc.data = undefined;
      this.attach(doc, text);
    }
  }

  private async load(doc: Doc) {
    if (doc.model || doc.data !== undefined) return doc;
    const file = doc.from ? await this.fetch(doc.from) : null;
    if (!file) throw new ApiError(t("This file doesn't exist"), 404);
    if (!doc.model && doc.data === undefined) this.fill(doc, file);
    return doc;
  }

  private find = (path: string) => this.docs.find((d) => d.path === path);

  /** The file of a path, read if it isn't already. */
  async doc(path: string) {
    const known = this.find(path);
    if (known) return this.load(known);
    const made = await this.load({ base: "", changed: false, path, from: path, id: ++ids });
    // Asked twice at the same time.
    const other = this.find(path);
    if (other) {
      made.model?.dispose();
      return this.load(other);
    }
    this.docs.push(made);
    return made;
  }

  private drop(doc: Doc) {
    this.docs = this.docs.filter((d) => d !== doc);
    this.tabs.filter((x) => x.doc === doc).forEach(this.close);
    doc.model?.dispose();
  }

  // --- The tabs ---

  private show(tab: Omit<Tab, "id">) {
    const same = this.tabs.find((x) => x.kind === tab.kind && x.doc === tab.doc && (tab.doc || x.path === tab.path));
    if (same) {
      if (tab.kept) same.kept = true;
      this.active = same;
    } else {
      const made = { ...tab, id: ++ids };
      const old = this.tabs.findIndex((x) => !x.kept);
      if (old >= 0) {
        const [left] = this.tabs.splice(old, 1, made);
        this.release(left.doc);
      } else this.tabs.splice(this.active ? this.tabs.indexOf(this.active) + 1 : this.tabs.length, 0, made);
      this.active = made;
    }
    if (tab.kept) this.focus.set(true);
    this.version.set((n) => n + 1);
  }

  async open(path: string, { kept = false, kind = "file" }: Partial<Pick<Tab, "kept" | "kind">> = {}) {
    const doc = await this.doc(path);
    this.show({ kind, doc, path, kept: kept || doc.changed });
    return doc;
  }

  /** Shows what a change is. */
  async compare(change: Change, kept = false) {
    if (change.state !== "D") return void (await this.open(change.path, { kind: "diff", kept }));
    this.show({ kind: "diff", path: change.path, kept });
  }

  activate = (tab: Tab) => {
    this.active = tab;
    this.version.set((n) => n + 1);
  };

  keep = (tab: Tab) => {
    tab.kept = true;
    this.version.set((n) => n + 1);
  };

  close = (tab: Tab) => {
    const i = this.tabs.indexOf(tab);
    if (i < 0) return;
    this.tabs.splice(i, 1);
    if (this.active === tab) this.active = this.tabs[Math.min(i, this.tabs.length - 1)];
    this.release(tab.doc);
    this.version.set((n) => n + 1);
  };

  /** Forgets a file which is neither open nor changed. */
  private release(doc?: Doc) {
    if (!doc || doc.changed || doc.from !== doc.path || this.tabs.some((x) => x.doc === doc)) return;
    this.docs = this.docs.filter((d) => d !== doc);
    // After the editor has left it.
    setTimeout(() => doc.model?.dispose());
  }

  // --- The changes ---

  async create(path: string, data?: string) {
    path = cleanPath(path);
    const there = await this.at(path);
    if (there && (data === undefined || there.type !== "blob")) throw new Error(t("{name} already exists", { name: path }));
    for (const dir of above(path)) if ((await this.at(dir))?.type === "blob") throw new Error(t("{name} already exists", { name: dir }));
    const text = data === undefined ? "" : read(data);
    let doc: Doc;
    if (there || this.removed.has(path)) {
      // The file of the branch, with another content.
      this.removed.delete(path);
      doc = await this.doc(path);
      if (doc.model && text !== null) doc.model.setValue(text.replace(/^\ufeff/, ""));
      else {
        doc.model?.dispose();
        doc.model = undefined;
        doc.data = data;
        if (text !== null) {
          doc.data = undefined;
          doc.changed = true;
          this.attach(doc, text);
        }
        doc.changed = true;
      }
    } else {
      doc = this.add({ path, changed: true });
      if (text === null) doc.data = data;
      else this.attach(doc, text);
    }
    this.touch();
    return doc;
  }

  async createFolder(path: string) {
    path = cleanPath(path);
    if (await this.at(path)) throw new Error(t("{name} already exists", { name: path }));
    this.folders.add(path);
    this.touch();
  }

  async rename(entry: Pick<Entry, "path" | "type">, to: string) {
    const { path, type } = entry;
    to = cleanPath(to);
    if (to === path) return;
    if (within(path, to)) throw new Error(t("A folder can't be moved inside itself"));
    if (await this.at(to)) throw new Error(t("{name} already exists", { name: to }));
    if (type === "commit") throw new Error(t("A submodule can only be changed with git"));
    const files = type === "tree" ? await this.inside(path) : [path];
    if (type === "tree") {
      const changed = [...this.folders].filter((x) => x === path || within(path, x));
      changed.forEach((x) => { this.folders.delete(x); this.folders.add(to + x.slice(path.length)); });
      if (!files.length) this.folders.add(to);
      this.gone.add(path);
    }
    for (const file of files) {
      const doc = this.find(file) || this.add({ path: file, from: file });
      this.staged.delete(file);
      doc.path = to + file.slice(path.length);
      this.tabs.forEach((x) => x.doc === doc && (x.path = doc.path));
      if (doc.model) monaco.editor.setModelLanguage(doc.model, languageOf(doc.path, doc.model.getLineContent(1)));
      if (doc.from && doc.from === doc.path) this.back(doc.path);
      this.release(doc);
    }
    this.touch();
  }

  /** The directories of a file which comes back come back too. */
  private back = (path: string) => above(path).forEach((x) => this.gone.delete(x));

  async remove({ path, type }: Pick<Entry, "path" | "type">) {
    if (type === "commit") throw new Error(t("A submodule can only be changed with git"));
    const files = type === "tree" ? await this.inside(path) : [path];
    for (const file of files) {
      const doc = this.find(file);
      this.staged.delete(file);
      if (!doc) this.removed.add(file);
      else {
        if (doc.from) this.removed.add(doc.from);
        this.drop(doc);
      }
    }
    if (type === "tree") {
      this.gone.add(path);
      [...this.folders].forEach((x) => (x === path || within(path, x)) && this.folders.delete(x));
    }
    this.touch();
  }

  changes(): Change[] {
    const list: Change[] = this.docs.filter((d) => d.changed || d.from !== d.path)
      .map((doc) => ({ path: doc.path, from: doc.from, doc, state: !doc.from ? "A" : doc.from !== doc.path ? "R" : "M" }));
    this.removed.forEach((path) => list.push({ path, from: path, state: "D" }));
    return list.sort((a, b) => a.path.localeCompare(b.path));
  }

  /** Puts a file back as it is in the branch. */
  async discard({ path, doc }: Change) {
    if (!doc) {
      this.removed.delete(path);
      this.back(path);
      this.tabs.filter((x) => !x.doc && x.path === path).forEach(this.close);
    } else if (!doc.from) this.drop(doc);
    else {
      if (doc.from !== doc.path) {
        if (await this.at(doc.from)) throw new Error(t("{name} already exists", { name: doc.from }));
        doc.path = doc.from;
        this.tabs.forEach((x) => x.doc === doc && (x.path = doc.path));
        this.back(doc.path);
      }
      if (doc.changed) {
        const file = await this.fetch(doc.from);
        doc.changed = false;
        if (file) this.fill(doc, file);
      }
      this.release(doc);
    }
    this.staged.delete(path);
    this.touch();
  }

  async discardAll(list = this.changes()) {
    // The new files first: they may be where a renamed one was.
    for (const change of [...list].sort((a, b) => Number(!!a.from) - Number(!!b.from))) await this.discard(change);
    if (!this.changes().length) {
      this.gone.clear();
      this.folders.clear();
      this.touch();
    }
  }

  stage = (paths: string[], on: boolean) => {
    paths.forEach((x) => (on ? this.staged.add(x) : this.staged.delete(x)));
    this.touch();
  };

  /** What the next commit takes: what is staged, or everything. */
  chosen() {
    const all = this.changes();
    const some = all.filter((x) => this.staged.has(x.path));
    return some.length ? some : all;
  }

  /** The text which the branch has, for a comparison. */
  async original(path: string) {
    const file = await this.fetch(path);
    return file ? read(file.content) : null;
  }

  private content(doc: Doc) {
    return { encoding: "base64", content: doc.model ? encodeText((doc.bom ? "\ufeff" : "") + doc.model.getValue()) : doc.data ?? "" };
  }

  /** Commits on the branch, or on a new one which then becomes the current one. */
  async commit(message: string, branch = this.branch) {
    const list = this.chosen();
    const rank = { D: 0, R: 1, M: 2, A: 3 };
    const texts = new Map(list.map((x) => [x.doc, x.doc?.model?.getValue()]));
    const actions = [...list].sort((a, b) => rank[a.state] - rank[b.state]).map(({ path, from, state, doc }) => {
      if (!doc) return { action: "delete", file_path: path };
      const last_commit_id = doc.last;
      if (state === "R") return { action: "move", file_path: path, previous_path: from, last_commit_id, ...(doc.changed && this.content(doc)) };
      if (state === "M") return { action: "update", file_path: path, last_commit_id, ...this.content(doc) };
      return { action: "create", file_path: path, ...this.content(doc) };
    });
    const other = branch !== this.branch;
    const commit = await this.api.post<Commit>(`${this.url}/commits`, { branch, commit_message: message, actions, ...(other && this.head && { start_sha: this.head }) });
    for (const { path, doc } of list) {
      this.staged.delete(path);
      if (!doc) {
        this.removed.delete(path);
        this.tabs.filter((x) => !x.doc && x.path === path).forEach(this.close);
        continue;
      }
      doc.from = doc.path;
      doc.last = commit.id;
      if (doc.model) {
        // What was typed while the commit was made is the next change.
        doc.base = texts.get(doc) ?? "";
        doc.changed = doc.model.getValue() !== doc.base;
      } else doc.changed = false;
      this.release(doc);
    }
    if (!this.changes().length) {
      this.gone.clear();
      this.folders.clear();
    }
    this.head = commit.id;
    if (this.project.empty_repo) this.project.empty_repo = false;
    if (other) await this.moveTo(branch);
    await this.relist();
    await this.list("");
    this.touch();
    return commit;
  }

  /** The changes follow to another branch, made from this one. */
  private async moveTo(branch: string) {
    const old = this.key;
    this.branch = branch;
    this.isBranch = this.canPush = true;
    this.key = `${this.user.id}:${this.project.id}:${branch}`;
    await drafts.remove(old).catch(() => {});
  }

  async createBranch(name: string) {
    await this.api.post(`${this.url}/branches`, { branch: name, ref: this.head });
    await this.moveTo(name);
    this.touch();
  }

  /** The names of the branches. */
  async branches(start = "") {
    if (this.project.empty_repo) return [];
    return (await this.api.all<Branch>(`${this.url}/branches`, start ? { search: `^${start}` } : {})).map((b) => b.name);
  }

  /** Tells if a branch exists. */
  hasBranch = async (name: string) => !!(await this.findBranch(name));

  // --- What the browser keeps ---

  /** False when the browser couldn't keep the last changes. */
  safe = store(true);
  /** The editor should take the keyboard: it says when it has. */
  focus = store(false);

  private save() {
    clearTimeout(this.timer);
    this.timer = window.setTimeout(this.keepDrafts, 400);
  }

  keepDrafts = async () => {
    clearTimeout(this.timer);
    if (this.closed || !this.editable || !this.key) return;
    const { key, head } = this;
    const docs = this.changes().filter((x) => x.doc).map(({ doc }) => {
      const { id: _, model, ...rest } = doc!;
      return { ...rest, text: model?.getValue() };
    });
    const draft: Draft = { head, docs, removed: [...this.removed], gone: [...this.gone], folders: [...this.folders], staged: [...this.staged] };
    try {
      if (docs.length || draft.removed.length || draft.folders.length) await drafts.write(key, draft);
      else await drafts.remove(key);
      if (!this.safe.get()) this.safe.set(true);
    } catch {
      this.safe.set(false);
    }
  };

  async leave() {
    await this.keepDrafts();
    this.closed = true;
    this.docs.forEach((d) => d.model?.dispose());
  }
}
