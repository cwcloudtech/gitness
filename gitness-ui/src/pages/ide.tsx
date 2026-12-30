import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { CSSProperties, PointerEvent, ReactNode } from "react";
import { VscArrowLeft, VscClose, VscDiff, VscFile, VscFiles, VscGitCommit, VscLock, VscOpenPreview, VscRepo, VscSearch, VscSourceControl, VscSymbolMethod, VscSync, VscTerminal, VscWarning } from "react-icons/vsc";
import { flushSync } from "react-dom";
import { Link, Navigate, useLocation, useNavigate } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, projectLevel } from "../lib/access";
import { api, enc, getPage } from "../lib/api";
import { encPath, ideUrl } from "../lib/format";
import { project as onScreen, usePage } from "../lib/page";
import { useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import { Changes, proposed } from "../ide/Changes";
import type { Form } from "../ide/Changes";
import { Editor, Welcome, canPreview } from "../ide/Editor";
import type { CodeEditor } from "../ide/Editor";
import { Explorer, upload } from "../ide/Explorer";
import type { Tree } from "../ide/Explorer";
import { pressed, shown } from "../ide/keys";
import { Menubar } from "../ide/Menubar";
import type { Menu } from "../ide/Menubar";
import { options } from "../ide/options";
import type { View } from "../ide/options";
import type { Command, Item } from "../ide/Popup";
import { QuickBox } from "../ide/Quick";
import type { Pick, Quick } from "../ide/Quick";
import { Search } from "../ide/Search";
import type { Query } from "../ide/Search";
import { Workspace, dirOf, nameOf } from "../ide/workspace";
import type { Change, Entry, Tab } from "../ide/workspace";
import type { Branch, Diff, MergeRequest, Project, TreeEntry, User } from "../types";
import { Failure, Skeleton } from "../ui/bits";
import { Button, Modal, copy } from "../ui/controls";
import { FileIcon } from "../ui/FileIcon";
import { monaco } from "../ui/monaco";
import { attempt, toast } from "../ui/toast";
import "../ide/ide.css";

/** Only read when it opens. */
const Terminal = lazy(() => import("../ide/Terminal"));

/** The addresses of GitLab: group/project/edit/branch/-/path, and group/project/merge_requests/1. */
export function Ide({ rest = "" }: { rest?: string }) {
  const user = useUser()!;
  const [, name, iid] = /^(.+)\/merge_requests\/(\d+)$/.exec(rest) || [];
  const [, full, tail = ""] = /^(.+?\/.+?)(?:\/(?:edit|tree|blob)(?:\/(.*))?)?$/.exec(rest) || [];
  const path = name || full || rest;
  const { data: project, error } = useApi<Project>(path ? `/projects/${enc(path)}` : null);
  if (!path) return <Navigate replace to="/dashboard/projects" />;
  if (error) return <Frame><Failure error={error} /></Frame>;
  if (!project) return <Frame><Skeleton /></Frame>;
  if (iid) return <OfRequest project={project} iid={iid} />;
  const cut = `${tail}/`.indexOf("/-/");
  const branch = (cut < 0 ? tail : tail.slice(0, cut)).replace(/\/$/, "") || project.default_branch || "main";
  return <Loader key={project.id} project={project} user={user} branch={branch} file={cut < 0 ? "" : tail.slice(cut + 3)} />;
}

const Frame = ({ children }: { children: ReactNode }) => <div className="ide ide-wait">{children}</div>;

/** A merge request opens its branch, which may be the one of a fork, with the files which change the most. */
function OfRequest({ project, iid }: { project: Project; iid: string }) {
  const [to, setTo] = useState<{ url: string; files: string[] } | null>(null);
  const [error, setError] = useState<Error | null>(null);
  useEffect(() => {
    const url = `/projects/${project.id}/merge_requests/${iid}`;
    Promise.all([api.get<MergeRequest>(url), getPage<Diff[]>(`${url}/diffs`, { per_page: 100 })]).then(async ([mr, { data }]) => {
      const source = mr.source_project_id === project.id ? project : await api.get<Project>(`/projects/${mr.source_project_id}`);
      const size = (d: Diff) => (d.diff.match(/^[+-]/gm) || []).length;
      const files = data.filter((d) => !d.deleted_file).sort((a, b) => size(b) - size(a)).slice(0, 10).map((d) => d.new_path);
      setTo({ url: ideUrl(source.path_with_namespace, mr.source_branch), files });
    }).catch(setError);
  }, [project, iid]);
  if (error) return <Frame><Failure error={error} /></Frame>;
  return to ? <Navigate replace to={to.url} state={{ files: to.files }} /> : <Frame><Skeleton /></Frame>;
}

interface LoaderProps {
  project: Project;
  user: User;
  branch: string;
  file: string;
}
function Loader({ project, user, branch, file }: LoaderProps) {
  const { state } = useLocation();
  const [ws, setWs] = useState<Workspace | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [conflicts, setConflicts] = useState<string[]>([]);
  const current = useRef<Workspace | null>(null);
  useEffect(() => {
    // A commit on a new branch has already moved there.
    if (current.current?.branch === branch) return;
    current.current?.leave();
    const made = new Workspace(project, user, branch, projectLevel(project, user) >= DEVELOPER);
    current.current = made;
    setWs(null);
    setError(null);
    (async () => {
      const found = await made.start();
      for (const path of (state as { files?: string[] } | null)?.files || []) await made.open(path, { kept: true }).catch(() => {});
      if (file) await made.open(file, { kept: true }).catch(toast.error);
      else if (made.tabs[0]) made.activate(made.tabs[0]);
      if (current.current !== made) return;
      setConflicts(found);
      setWs(made);
    })().catch((e) => current.current === made && setError(e));
  }, [branch]);
  useEffect(() => () => {
    current.current?.leave();
    current.current = null;
  }, []);
  if (error) return <Frame><Failure error={error} /></Frame>;
  return ws ? <Desk key={ws.id} ws={ws} first={conflicts} /> : <Frame><Skeleton /></Frame>;
}

const lineOf = (text: string) => /^:(\d+)(?:[:,](\d+))?$/.exec(text.trim());

function Desk({ ws, first }: { ws: Workspace; first: string[] }) {
  ws.version.use();
  const { project, branch, active } = ws;
  const navigate = useNavigate();
  const layout = options.use();
  const safe = ws.safe.use();
  const at = `/${project.path_with_namespace}/-`;
  const [code, setCode] = useState<CodeEditor | null>(null);
  const [quick, setQuick] = useState<Quick | null>(null);
  const [asking, setAsking] = useState<{ title: string; text: string; label: string; run: () => unknown } | null>(null);
  const [syncing, setSyncing] = useState(false);
  const [query, setQuery] = useState<Query>({ text: "", match: false, word: false });
  const [form, setForm] = useState<Form>(() => ({ message: "", how: "direct", branch: proposed(ws), request: true }));
  const [tree, setTree] = useState<Tree>({ opened: new Set(), chosen: "", naming: null });
  const picker = useRef<HTMLInputElement>(null);
  const uploadTo = useRef("");
  const changeTree = useCallback((change: Partial<Tree>) => setTree((x) => ({ ...x, ...change })), []);
  const changeForm = useCallback((change: Partial<Form>) => setForm((x) => ({ ...x, ...change })), []);
  const changes = ws.changes();
  const path = active?.path || "";
  usePage([path ? nameOf(path) : t("Web IDE"), branch, project.path_with_namespace]);

  useEffect(() => {
    onScreen.set(project.path_with_namespace);
    return () => onScreen.set("");
  }, [project]);
  // The address is the one of the file on screen.
  useEffect(() => {
    const url = ideUrl(project.path_with_namespace, branch, path);
    if (window.location.pathname !== new URL(url, window.location.href).pathname) navigate(url, { replace: true });
    // On a phone, the side bar is over the file.
    if (path && window.matchMedia("(max-width: 860px)").matches && options.get().view !== "changes") options.set((o) => ({ ...o, side: false }));
    if (path) setTree((x) => {
      const opened = new Set(x.opened);
      for (let dir = dirOf(path); dir; dir = dirOf(dir)) opened.add(dir);
      return { ...x, chosen: path, opened };
    });
  }, [path, branch]);
  useEffect(() => {
    // Hiding a page is the last thing which a phone tells.
    const hide = () => document.visibilityState === "hidden" && ws.keepDrafts();
    const warn = (e: BeforeUnloadEvent) => {
      ws.keepDrafts();
      if (!ws.safe.get()) e.preventDefault();
    };
    document.addEventListener("visibilitychange", hide);
    window.addEventListener("beforeunload", warn);
    return () => {
      document.removeEventListener("visibilitychange", hide);
      window.removeEventListener("beforeunload", warn);
    };
  }, [ws]);

  const view = (v: View, only = false) => {
    // Again on the same view: it folds.
    // At once: the next key typed is for it.
    flushSync(() => options.set((o) => ({ ...o, view: v, side: only || o.view !== v || !o.side })));
    document.querySelector<HTMLElement>({ files: ".ide-tree", search: "#ide-search", changes: "#ide-message" }[v])?.focus();
  };
  const toldConflicts = (paths: string[]) => {
    toast.error(new Error(tn(paths.length, "{n} file you changed has also changed in the branch. Compare it before you commit: your version would replace the other one.", "{n} files you changed have also changed in the branch. Compare them before you commit: your versions would replace the others.")));
    view("changes", true);
    attempt(async () => {
      for (const change of ws.changes().filter((x) => paths.includes(x.path)).reverse()) await ws.compare(change, true);
    }, "");
  };
  useEffect(() => {
    if (first.length) setTimeout(toldConflicts, 0, first);
  }, []);
  const sync = () => attempt(async () => {
    setSyncing(true);
    try {
      const found = await ws.sync();
      if (found?.length) toldConflicts(found);
      else toast.ok(found ? t("The latest version of the branch is here") : t("Already up to date"));
    } finally {
      setSyncing(false);
    }
  }, "");
  const discard = (list: Change[]) => setAsking({
    title: t("Discard the changes?"), label: t("Discard"),
    text: list.length === 1 ? t("{name} goes back to what the branch has.", { name: list[0].path }) : tn(list.length, "{n} file goes back to what the branch has.", "{n} files go back to what the branch has."),
    run: () => ws.discardAll(list),
  });
  const remove = (entry: Entry) => {
    const doc = ws.docs.find((d) => d.path === entry.path);
    const lost = entry.type === "tree" || (doc && doc.changed);
    if (!lost) return void attempt(() => ws.remove(entry), "");
    setAsking({ title: t("Delete {name}?", { name: entry.name }), label: t("Delete"), text: entry.type === "tree" ? t("With everything inside. The branch keeps it until you commit.") : t("What you changed in it is lost."), run: () => ws.remove(entry) });
  };
  const pickFiles = (dir: string) => {
    uploadTo.current = dir;
    picker.current!.click();
  };
  const here = tree.chosen && ws.children(dirOf(tree.chosen)).find((x) => x.path === tree.chosen)?.type === "tree" ? tree.chosen : dirOf(tree.chosen);
  const name = (folder: boolean) => {
    view("files", true);
    changeTree({ naming: { dir: here, folder }, opened: new Set([...tree.opened, ...(here ? [here] : [])]) });
  };

  const openAt = (file: string, line: number, column = 1, re?: RegExp) => attempt(async () => {
    const doc = await ws.open(file);
    // The editor takes the file first.
    setTimeout(() => {
      const editor = monaco.editor.getEditors().find((x) => x.getModel() === doc.model);
      if (!editor || !doc.model) return;
      const n = Math.min(line, doc.model.getLineCount());
      const found = re?.exec(doc.model.getLineContent(n));
      const from = found ? found.index + 1 : column;
      editor.setSelection({ startLineNumber: n, startColumn: from, endLineNumber: n, endColumn: from + (found?.[0].length || 0) });
      editor.revealLineInCenter(n);
    }, 30);
  }, "");
  const goLine = (text: string) => {
    const m = lineOf(text);
    if (!m || !code) return;
    const position = { lineNumber: Number(m[1]), column: Number(m[2] || 1) };
    code.setPosition(position);
    code.revealLineInCenter(position.lineNumber);
    code.focus();
  };
  /** An action of the editor. */
  const act = (label: string, id: string, keys?: string, edits = false): Command => ({ label, keys, inner: true, off: !code || (edits && !ws.editable), run: () => { code!.focus(); code!.trigger("menu", id, null); } });
  const flip = (key: "wrap" | "minimap" | "side" | "split") => options.set((o) => ({ ...o, [key]: !o[key] }));
  const step = (by: number) => {
    const i = ws.tabs.indexOf(active!);
    if (i >= 0) ws.activate(ws.tabs[(i + by + ws.tabs.length) % ws.tabs.length]);
  };
  // It opens with the keyboard in it, and gives it back to the editor.
  const wanted = useRef(false);
  const terminal = () => {
    const box = document.querySelector<HTMLElement>("#ide-shell");
    if (box && document.activeElement !== box) return box.focus();
    wanted.current = !box;
    options.set((o) => ({ ...o, terminal: !box }));
    if (box) code?.focus();
    return undefined;
  };
  const change = changes.find((x) => x.path === path);
  const readOnly = !ws.editable;

  const c: Record<string, Command> = {
    newFile: { label: t("New file…"), keys: "alt+n", off: readOnly, run: () => name(false) },
    newFolder: { label: t("New folder…"), off: readOnly, run: () => name(true) },
    upload: { label: t("Upload files…"), off: readOnly, run: () => pickFiles(here) },
    openFile: { label: t("Go to a file…"), keys: "mod+p", run: () => setQuick(files("")) },
    commit: { label: t("Commit…"), keys: "mod+s", run: () => view("changes", true) },
    discard: { label: t("Discard the changes of the file"), off: !change, run: () => discard([change!]) },
    discardAll: { label: t("Discard all the changes"), off: !changes.length, run: () => discard(changes) },
    close: { label: t("Close the tab"), keys: "alt+w", off: !active, run: () => ws.close(active!) },
    closeAll: { label: t("Close all the tabs"), off: !active, run: () => [...ws.tabs].forEach(ws.close) },
    exit: { label: t("Back to the project"), run: () => navigate(path && ws.isBranch && active?.doc?.from ? `${at}/blob/${encPath(branch)}/${encPath(active.doc.from)}` : `/${project.path_with_namespace}`) },
    findIn: { label: t("Search in the files"), keys: "mod+shift+f", run: () => {
      const text = code?.getModel()?.getValueInRange(code.getSelection()!);
      if (text && !text.includes("\n")) setQuery((q) => ({ ...q, text }));
      view("search", true);
    } },
    palette: { label: t("Command palette…"), keys: "mod+shift+p", run: () => setQuick(files(">")) },
    files: { label: t("Explorer"), keys: "mod+shift+e", run: () => view("files") },
    changes: { label: t("Source control"), keys: "mod+shift+g", run: () => view("changes") },
    side: { label: t("Side bar"), keys: "mod+b", checked: layout.side, run: () => flip("side") },
    terminal: { label: t("Terminal"), keys: "mod+j", checked: !!layout.terminal, run: terminal },
    newTerminal: { label: t("New terminal"), keys: "alt+t", run: async () => {
      (await import("../ide/shell/shell")).addTerminal(ws);
      options.set((o) => ({ ...o, terminal: true }));
    } },
    wrap: { label: t("Word wrap"), keys: "alt+z", checked: layout.wrap, run: () => flip("wrap") },
    minimap: { label: t("Minimap"), checked: layout.minimap, run: () => flip("minimap") },
    split: { label: t("Changes side by side"), checked: layout.split, run: () => flip("split") },
    compare: { label: t("Open the changes"), off: !change || active?.kind === "diff", run: () => attempt(() => ws.compare(change!, true), "") },
    file: { label: t("Open the file"), off: !active?.doc || active.kind === "file", run: () => attempt(() => ws.open(path, { kept: true }), "") },
    preview: { label: t("Open the preview"), keys: "mod+shift+v", off: !active?.doc?.model || !canPreview(path), run: () => attempt(() => ws.open(path, { kind: active!.kind === "preview" ? "file" : "preview", kept: true }), "") },
    line: { label: t("Go to a line…"), off: !code, keys: "ctrl+g", inner: true, run: () => setQuick(files(":")) },
    next: { label: t("Next tab"), keys: "alt+pagedown", off: ws.tabs.length < 2, run: () => step(1) },
    before: { label: t("Previous tab"), keys: "alt+pageup", off: ws.tabs.length < 2, run: () => step(-1) },
    branch: { label: t("Change of branch…"), run: () => setQuick(branches()) },
    sync: { label: t("Synchronize with the branch"), run: sync },
    language: { label: t("Change the language of the file…"), off: !active?.doc?.model, run: () => setQuick(languages()) },
    copyPath: { label: t("Copy the path"), off: !active, run: () => copy(path) },
    docs: { label: t("Documentation"), run: () => window.open("https://www.gitness.tech/docs/web-ide", "_blank", "noopener") },
  };
  const line: Item = null;
  const menus: Menu[] = [
    [t("File"), [c.newFile, c.newFolder, c.upload, line, c.openFile, c.commit, line, c.discard, c.discardAll, line, c.close, c.closeAll, line, c.exit]],
    [t("Edit"), [
      act(t("Undo"), "undo", "mod+z", true), act(t("Redo"), "redo", "mod+shift+z", true), line,
      act(t("Cut"), "editor.action.clipboardCutAction", "mod+x", true), act(t("Copy"), "editor.action.clipboardCopyAction", "mod+c"), act(t("Paste"), "editor.action.clipboardPasteAction", "mod+v", true), line,
      act(t("Find"), "actions.find", "mod+f"), act(t("Replace"), "editor.action.startFindReplaceAction", "mod+h", true), c.findIn, line,
      act(t("Comment the line"), "editor.action.commentLine", "mod+/", true), act(t("Comment the block"), "editor.action.blockComment", "shift+alt+a", true), act(t("Remove the spaces at the ends"), "editor.action.trimTrailingWhitespace", undefined, true),
    ]],
    [t("Selection"), [
      act(t("Select all"), "editor.action.selectAll", "mod+a"), act(t("Expand the selection"), "editor.action.smartSelect.expand"), act(t("Shrink the selection"), "editor.action.smartSelect.shrink"), line,
      act(t("Copy the line up"), "editor.action.copyLinesUpAction", "shift+alt+↑", true), act(t("Copy the line down"), "editor.action.copyLinesDownAction", "shift+alt+↓", true), act(t("Move the line up"), "editor.action.moveLinesUpAction", "alt+↑", true), act(t("Move the line down"), "editor.action.moveLinesDownAction", "alt+↓", true), line,
      act(t("Add a cursor above"), "editor.action.insertCursorAbove", undefined, true), act(t("Add a cursor below"), "editor.action.insertCursorBelow", undefined, true), act(t("Add the next occurrence"), "editor.action.addSelectionToNextFindMatch", "mod+d"), act(t("Select all the occurrences"), "editor.action.selectHighlights", "mod+shift+l"),
    ]],
    [t("View"), [c.palette, line, c.files, { ...c.findIn, label: t("Search"), run: () => view("search") }, c.changes, line, c.terminal, c.newTerminal, line, c.side, c.wrap, c.minimap, c.split, line, c.compare, c.file, c.preview, c.language]],
    [t("Go"), [c.openFile, c.line, act(t("Go to a symbol…"), "editor.action.quickOutline", "mod+shift+o"), act(t("Go to the bracket"), "editor.action.jumpToBracket"), line, c.next, c.before, line, c.branch, c.sync]],
    [t("Help"), [c.palette, c.docs]],
  ];

  // --- The box at the top ---

  const files = (text: string): Quick => ({
    text, placeholder: t("Name of a file. > for the commands, : for a line"),
    slow: (x) => !!x && !/^[>:]/.test(x),
    find: async (typed) => {
      if (typed.startsWith(">")) {
        const words = typed.slice(1).toLowerCase().split(/\s+/).filter(Boolean);
        const own = Object.entries(c).filter(([, x]) => !x.off).map(([key, x]): Pick & { text: string } => ({ key, text: x.label, label: x.label.replace(/…$/, ""), hint: x.keys && shown(x.keys), icon: <VscSymbolMethod aria-hidden />, run: x.run }));
        const more = (code?.getSupportedActions() || []).filter((x) => x.label && x.isSupported()).map((x) => ({ key: x.id, text: x.label, label: x.label, icon: <VscSymbolMethod aria-hidden />, run: () => { code!.focus(); return x.run(); } }));
        const seen = new Set(own.map((x) => x.text));
        return [...own, ...more.filter((x) => !seen.has(x.text)).sort((a, b) => a.text.localeCompare(b.text))].filter((x) => words.every((w) => x.text.toLowerCase().includes(w)));
      }
      if (typed.startsWith(":")) {
        const m = lineOf(typed);
        return m && code ? [{ key: "line", label: t("Go to line {n}", { n: m[1] }), run: () => goLine(typed) }] : [];
      }
      // "main.go:12" opens the file at its line.
      const [, wanted, n] = /^(.*?)(?::(\d+))?:?$/.exec(typed.trim())!;
      const pick = (file: string): Pick => ({ key: file, label: nameOf(file), hint: dirOf(file), icon: <FileIcon path={file} />, run: () => (n ? openAt(file, Number(n)) : attempt(() => ws.open(file, { kept: true }), "")) });
      if (!wanted) return ws.tabs.filter((x, i, all) => x.doc && all.findIndex((y) => y.path === x.path) === i).map((x) => pick(x.path));
      const words = wanted.toLowerCase().split(/\s+/);
      const mine = ws.changes().filter((x) => x.doc && words.every((w) => x.path.toLowerCase().includes(w))).map((x) => x.path);
      const old = new Set(ws.changes().filter((x) => x.state !== "M").map((x) => x.from));
      const found = ws.head ? (await getPage<TreeEntry[]>(`/projects/${project.id}/repository/tree`, { ref: ws.head, search: wanted, per_page: 60 })).data : [];
      return [...new Set([...mine, ...found.map((x) => x.path).filter((x) => !old.has(x))])].map(pick);
    },
  });
  const go = (to: string) => navigate(ideUrl(project.path_with_namespace, to));
  const branches = (): Quick => ({
    text: "", placeholder: t("Name of a branch, or of a new one"), slow: () => true,
    find: async (typed) => {
      const wanted = typed.trim();
      const { data } = project.empty_repo ? { data: [] } : await getPage<Branch[]>(`/projects/${project.id}/repository/branches`, { search: wanted, per_page: 50 });
      const list = data.map((b): Pick => ({ key: b.name, label: b.name, hint: b.name === branch ? t("current") : b.default ? t("default") : b.protected ? t("protected") : "", icon: <VscSourceControl aria-hidden />, run: () => b.name !== branch && go(b.name) }));
      const make: Pick = { key: "+", label: t("Create the branch {name} from here, with the changes", { name: wanted }), icon: <VscSourceControl aria-hidden />, run: () => attempt(() => ws.createBranch(wanted), t("Branch created")) };
      return wanted && ws.editable && ws.head && !data.some((b) => b.name === wanted) ? [...list, make] : list;
    },
  });
  const languages = (): Quick => ({
    text: "", placeholder: t("Language"),
    find: (typed) => {
      const seen = new Map(monaco.languages.getLanguages().map((x) => [x.id, x.aliases?.[0] || x.id]));
      return [...seen].filter(([id, label]) => `${id} ${label}`.toLowerCase().includes(typed.trim().toLowerCase())).sort(([, a], [, b]) => a.localeCompare(b))
        .map(([id, label]): Pick => ({ key: id, label, hint: id === active?.doc?.model?.getLanguageId() ? t("current") : "", run: () => { monaco.editor.setModelLanguage(active!.doc!.model!, id); ws.activate(active!); } }));
    },
  });

  const latest = useRef(c);
  latest.current = c;
  useEffect(() => {
    const press = (e: KeyboardEvent) => {
      if (e.isComposing || document.querySelector("dialog[open]")) return;
      // Ctrl+` and Ctrl+Shift+` too, as in VS Code.
      const keys = e.key === "F1" ? "mod+shift+p" : e.ctrlKey && e.shiftKey && e.code === "Backquote" ? "alt+t" : e.ctrlKey && e.key === "`" ? "mod+j" : pressed(e);
      const found = Object.values(latest.current).find((x) => !x.inner && x.keys === keys);
      if (!found) return;
      // A program has the keyboard of the terminal: only the keys of the terminal itself aren't for it.
      if (!["alt+t", "mod+j"].includes(keys) && (e.target as Element | null)?.closest?.("[data-grabbed]")) return;
      // Even when it can't run now: the browser would print or save the page.
      e.preventDefault();
      e.stopPropagation();
      if (!found.off) found.run();
    };
    window.addEventListener("keydown", press, true);
    return () => window.removeEventListener("keydown", press, true);
  }, []);

  const resize = (e: PointerEvent<HTMLDivElement>) => {
    const from = e.clientX;
    const { width } = options.get();
    const way = document.documentElement.dir === "rtl" ? -1 : 1;
    const target = e.currentTarget;
    target.setPointerCapture(e.pointerId);
    target.onpointermove = (m) => options.set((o) => ({ ...o, width: Math.round(Math.max(180, Math.min(640, width + (m.clientX - from) * way))) }));
    target.onpointerup = () => (target.onpointermove = null);
  };

  const raise = (e: PointerEvent<HTMLDivElement>) => {
    const from = e.clientY;
    const height = options.get().height || 240;
    const target = e.currentTarget;
    target.setPointerCapture(e.pointerId);
    target.onpointermove = (m) => options.set((o) => ({ ...o, height: Math.round(Math.max(90, Math.min(window.innerHeight - 220, height + from - m.clientY))) }));
    target.onpointerup = () => (target.onpointermove = null);
  };

  const activity = (v: View, label: string, Icon: typeof VscFiles, count = 0) => (
    <button type="button" aria-pressed={layout.side && layout.view === v} title={label} aria-label={label} onClick={() => view(v)}><Icon aria-hidden />{count > 0 && <span className="count">{count > 99 ? "99+" : count}</span>}</button>
  );

  return (
    <div className="ide" style={{ "--ide-side": `${layout.width}px` } as CSSProperties}>
      <header className="ide-top">
        <Link to={`/${project.path_with_namespace}`} className="icon-btn" title={t("Back to the project")} aria-label={t("Back to the project")}><VscArrowLeft /></Link>
        <Menubar menus={menus} />
        <button type="button" className="ide-center" onClick={c.openFile.run}><VscSearch aria-hidden /><span className="ellipsis">{project.path_with_namespace}</span></button>
        <span className="ide-end">{!safe && <span className="ide-warn" title={t("The browser can't keep your changes: commit them before you leave this page.")}><VscWarning aria-hidden /> <span>{t("Changes not kept")}</span></span>}</span>
      </header>
      <div className={`ide-body${layout.side ? "" : " folded"}`}>
        <nav className="ide-activity" aria-label={t("Views")}>
          {activity("files", `${t("Explorer")} (${shown("mod+shift+e")})`, VscFiles)}
          {activity("search", `${t("Search")} (${shown("mod+shift+f")})`, VscSearch)}
          {activity("changes", `${t("Source control")} (${shown("mod+shift+g")})`, VscSourceControl, changes.length)}
          <Link to={`/${project.path_with_namespace}`} title={project.path_with_namespace} aria-label={t("Back to the project")}><VscRepo aria-hidden /></Link>
        </nav>
        {layout.side && (
          <>
            <aside className="ide-side">
              {layout.view === "files" && <Explorer ws={ws} tree={tree} setTree={changeTree} onUpload={(dir, list) => upload(ws, dir, list)} onPickFiles={pickFiles} onDelete={remove} onSync={sync} />}
              {layout.view === "search" && <Search ws={ws} query={query} setQuery={setQuery} onOpen={(file, n, re) => openAt(file, n, 1, re)} />}
              {layout.view === "changes" && <Changes ws={ws} form={form} setForm={changeForm} onDiscard={discard} onConflicts={toldConflicts} />}
            </aside>
            <div className="ide-grip" role="separator" aria-orientation="vertical" onPointerDown={resize} onDoubleClick={() => options.set((o) => ({ ...o, width: 270 }))} />
          </>
        )}
        <main className="ide-main">
          {!!ws.tabs.length && <Tabs ws={ws} tools={<>
            {!c.compare.off && active?.doc?.from && <button type="button" className="icon-btn" title={c.compare.label} aria-label={c.compare.label} onClick={c.compare.run}><VscDiff /></button>}
            {!c.file.off && <button type="button" className="icon-btn" title={c.file.label} aria-label={c.file.label} onClick={c.file.run}><VscFile /></button>}
            {!c.preview.off && active?.kind === "file" && <button type="button" className="icon-btn" title={`${c.preview.label} (${shown("mod+shift+v")})`} aria-label={c.preview.label} onClick={c.preview.run}><VscOpenPreview /></button>}
          </>} />}
          {active && <nav className="ide-path" aria-label={t("Path")}><FileIcon path={path} />{path.split("/").map((x, i) => <span key={i}>{x}</span>)}</nav>}
          <div className="ide-view">{active ? <Editor ws={ws} tab={active} onEditor={setCode} /> : <Welcome actions={[c.openFile, c.palette, c.findIn, ...(readOnly ? [] : [c.newFile])].map((x) => ({ ...x, keys: x.keys && shown(x.keys) }))} />}</div>
          {layout.terminal && (
            <>
              <div className="ide-grip across" role="separator" aria-orientation="horizontal" onPointerDown={raise} onDoubleClick={() => options.set((o) => ({ ...o, height: 240 }))} />
              <div className="ide-panel" style={{ height: layout.height || 240 }}>
                <Suspense fallback={null}>
                  <Terminal ws={ws} desk={{ go, conflicts: toldConflicts }} onClose={() => options.set((o) => ({ ...o, terminal: false }))} onReady={() => { if (wanted.current) document.querySelector<HTMLElement>("#ide-shell")?.focus(); wanted.current = false; }} />
                </Suspense>
              </div>
            </>
          )}
        </main>
      </div>
      <footer className="ide-status">
        <button type="button" className="ide-branch" title={t("Change of branch…")} onClick={c.branch.run}>{ws.isBranch ? <VscSourceControl aria-hidden /> : <VscGitCommit aria-hidden />}<span className="ellipsis">{branch}</span>{changes.length > 0 && "*"}</button>
        <button type="button" title={t("Synchronize with the branch")} aria-label={t("Synchronize with the branch")} disabled={syncing} onClick={sync}><VscSync className={syncing ? "ide-turn" : ""} aria-hidden /></button>
        {changes.length > 0 && <button type="button" onClick={() => view("changes", true)}>{tn(changes.length, "{n} change", "{n} changes")}</button>}
        {readOnly && <span><VscLock aria-hidden /> {t("Read only")}</span>}
        <span className="push" />
        <button type="button" title={`${t("Terminal")} (${shown("mod+j")})`} aria-label={t("Terminal")} aria-pressed={!!layout.terminal} onClick={terminal}><VscTerminal aria-hidden /></button>
        {code && active?.doc?.model && <Place key={active.id} code={code} onLine={c.line.run} onLanguage={c.language.run} />}
      </footer>
      <input ref={picker} type="file" multiple hidden aria-label={t("Upload files")} onChange={(e) => { upload(ws, uploadTo.current, [...e.target.files!]); e.target.value = ""; }} />
      {quick && <QuickBox quick={quick} onClose={() => setQuick(null)} />}
      {asking && <Modal title={asking.title} onClose={() => setAsking(null)} footer={<><Button onClick={() => setAsking(null)}>{t("Cancel")}</Button><Button kind="danger" autoFocus onClick={() => { setAsking(null); attempt(asking.run, ""); }}>{asking.label}</Button></>}><p>{asking.text}</p></Modal>}
    </div>
  );
}

function Tabs({ ws, tools }: { ws: Workspace; tools: ReactNode }) {
  const list = useRef<HTMLDivElement>(null);
  const { tabs, active } = ws;
  useEffect(() => void list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest", inline: "nearest" }), [active]);
  const title = (x: Tab) => (x.kind === "diff" ? t("{name} (changes)", { name: nameOf(x.path) }) : x.kind === "preview" ? t("{name} (preview)", { name: nameOf(x.path) }) : nameOf(x.path));
  return (
    <div className="ide-tabs">
      <div ref={list} className="ide-tablist" role="tablist" aria-label={t("Open files")}>
        {tabs.map((x) => {
          const dirty = !x.doc || x.doc.changed || x.doc.from !== x.doc.path;
          // Two files of the same name need their directory.
          const twin = tabs.some((y) => y.path !== x.path && nameOf(y.path) === nameOf(x.path));
          return (
            <div key={x.id} className={`ide-tab${x.kept ? "" : " passing"}${dirty ? " dirty" : ""}`} title={x.path} onAuxClick={(e) => { if (e.button === 1) { e.preventDefault(); ws.close(x); } }}>
              <button type="button" role="tab" aria-selected={x === active} onClick={() => ws.activate(x)} onDoubleClick={() => ws.keep(x)}><FileIcon path={x.path} /><span className="ellipsis">{title(x)}</span>{twin && <small>{dirOf(x.path)}</small>}</button>
              <button type="button" className="icon-btn" aria-label={`${t("Close")} ${x.path}`} title={`${t("Close")} (${shown("alt+w")})`} onClick={() => ws.close(x)}><VscClose /></button>
            </div>
          );
        })}
      </div>
      <div className="ide-tools">{tools}</div>
    </div>
  );
}

/** Where the cursor is, and how the file is written. */
function Place({ code, onLine, onLanguage }: { code: CodeEditor; onLine: () => void; onLanguage: () => void }) {
  const [, draw] = useState(0);
  useEffect(() => {
    const again = () => draw((n) => n + 1);
    const all = [code.onDidChangeCursorSelection(again), code.onDidChangeModel(again), code.onDidChangeModelLanguage(again), code.onDidChangeModelOptions(again)];
    again();
    return () => all.forEach((x) => x.dispose());
  }, [code]);
  const model = code.getModel();
  const languages = useMemo(() => new Map(monaco.languages.getLanguages().map((x) => [x.id, x.aliases?.[0] || x.id])), []);
  if (!model) return null;
  const at = code.getPosition() || { lineNumber: 1, column: 1 };
  const selection = code.getSelection();
  const size = selection && !selection.isEmpty() ? model.getValueLengthInRange(selection) : 0;
  const { insertSpaces, tabSize } = model.getOptions();
  return (
    <>
      <button type="button" title={t("Go to a line…")} onClick={onLine}>{t("Ln {line}, Col {column}", { line: at.lineNumber, column: at.column })}{size > 0 && ` (${tn(size, "{n} selected", "{n} selected")})`}</button>
      <span className="ide-wide">{insertSpaces ? t("Spaces: {n}", { n: tabSize }) : t("Tabs: {n}", { n: tabSize })}</span>
      <span className="ide-wide">UTF-8</span>
      <button type="button" className="ide-wide" title={t("End of the lines")} onClick={() => model.pushEOL(model.getEOL() === "\n" ? monaco.editor.EndOfLineSequence.CRLF : monaco.editor.EndOfLineSequence.LF)}>{model.getEOL() === "\n" ? "LF" : "CRLF"}</button>
      <button type="button" title={t("Change the language of the file…")} onClick={onLanguage}>{languages.get(model.getLanguageId()) || model.getLanguageId()}</button>
    </>
  );
}
