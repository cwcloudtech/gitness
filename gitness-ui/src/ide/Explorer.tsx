import { useEffect, useRef, useState } from "react";
import type { DragEvent, KeyboardEvent, MouseEvent } from "react";
import { VscChevronDown, VscChevronRight, VscCloudUpload, VscCollapseAll, VscFolder, VscFolderOpened, VscNewFile, VscNewFolder, VscRefresh } from "react-icons/vsc";
import { t } from "../i18n";
import { copy } from "../ui/controls";
import { FileIcon } from "../ui/FileIcon";
import { attempt, toast } from "../ui/toast";
import { Popup } from "./Popup";
import type { Item } from "./Popup";
import { dirOf, join, nameOf } from "./workspace";
import type { Entry, State, Workspace } from "./workspace";

interface Row extends Entry {
  depth: number;
  open?: boolean;
}
/** What is being typed in the tree: the name of something new in `dir`, or another one for `entry`. */
export interface Naming {
  dir: string;
  folder?: boolean;
  entry?: Entry;
}
export interface Tree {
  /** The directories which are unfolded. */
  opened: Set<string>;
  chosen: string;
  naming: Naming | null;
}
interface ExplorerProps {
  ws: Workspace;
  tree: Tree;
  setTree: (change: Partial<Tree>) => void;
  onUpload: (dir: string, files: Iterable<File>) => void;
  onPickFiles: (dir: string) => void;
  onDelete: (entry: Entry) => void;
  onSync: () => void;
}

const base64 = (file: File) => new Promise<string>((done, fail) => {
  const reader = new FileReader();
  reader.onload = () => done(String(reader.result).split(",")[1] || "");
  reader.onerror = () => fail(reader.error);
  reader.readAsDataURL(file);
});

export const upload = (ws: Workspace, dir: string, files: Iterable<File>) => attempt(async () => {
  let last = "";
  for (const file of files) {
    last = (await ws.create(join(dir, file.name), await base64(file))).path;
    ws.stage([last], false);
  }
  if (last) await ws.open(last, { kept: true });
}, "");

function NameField({ first, onDone }: { first: string; onDone: (name: string | null) => void }) {
  const ref = useRef<HTMLInputElement>(null);
  const over = useRef(false);
  useEffect(() => {
    const dot = first.lastIndexOf(".");
    ref.current!.focus();
    ref.current!.setSelectionRange(0, dot > 0 ? dot : first.length);
  }, []);
  const end = (name: string | null) => {
    if (over.current) return;
    over.current = true;
    onDone(name?.trim() || null);
  };
  return <input ref={ref} defaultValue={first} aria-label={t("Name")} spellCheck={false} autoComplete="off" onClick={(e) => e.stopPropagation()} onBlur={(e) => end(e.target.value)}
    onKeyDown={(e) => {
      e.stopPropagation();
      if (e.key === "Enter") end(e.currentTarget.value);
      if (e.key === "Escape") end(null);
    }} />;
}

export function Explorer({ ws, tree, setTree, onUpload, onPickFiles, onDelete, onSync }: ExplorerProps) {
  const { opened, chosen, naming } = tree;
  const list = useRef<HTMLDivElement>(null);
  const [menu, setMenu] = useState<{ x: number; y: number; row?: Row } | null>(null);
  const [over, setOver] = useState<string | null>(null);
  const changes = ws.changes();
  const states = new Map(changes.map((x) => [x.path, x.state]));
  const dirty = new Set<string>();
  for (const { path } of changes) for (let dir = dirOf(path); dir; dir = dirOf(dir)) dirty.add(dir);

  const rows: (Row | Naming)[] = [];
  const walk = (dir: string, depth: number) => {
    if (naming && !naming.entry && naming.dir === dir) rows.push(naming);
    for (const entry of ws.children(dir)) {
      const open = entry.type === "tree" ? opened.has(entry.path) : undefined;
      rows.push({ ...entry, depth, open });
      if (open) walk(entry.path, depth + 1);
    }
  };
  walk("", 0);
  // What is unfolded is read, after a synchronization too.
  useEffect(() => {
    for (const dir of opened) if (!ws.isListed(dir)) ws.list(dir).catch(toast.error);
  }, [opened, ws, ws.version.get()]);
  // The recent browsers give a promise, which React would take for the function that cleans up.
  useEffect(() => void list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" }), [chosen]);

  const entries = rows.filter((x): x is Row => "path" in x);
  const fold = (path: string, open: boolean) => {
    const next = new Set(opened);
    if (open) next.add(path);
    else next.delete(path);
    setTree({ opened: next, chosen: path });
  };
  const show = (row: Row, kept = false) => {
    if (row.type === "tree") return fold(row.path, !row.open);
    setTree({ chosen: row.path });
    if (row.type === "commit") return toast.error(new Error(t("A submodule can only be changed with git")));
    return attempt(() => ws.open(row.path, { kept }), "");
  };
  const place = (row?: Row) => (!row ? "" : row.type === "tree" ? row.path : dirOf(row.path));
  const ask = (dir: string, folder: boolean) => {
    const next = new Set(opened);
    if (dir) next.add(dir);
    setTree({ opened: next, naming: { dir, folder } });
  };
  const chosenRow = entries.find((x) => x.path === chosen);
  const named = (name: string | null) => {
    setTree({ naming: null });
    if (!name || !naming) return;
    attempt(async () => {
      const { entry, dir, folder } = naming;
      const to = join(dir, name);
      if (entry) {
        await ws.rename(entry, to);
        if (opened.has(entry.path)) setTree({ opened: new Set([...opened].map((x) => (x === entry.path || x.startsWith(`${entry.path}/`) ? to + x.slice(entry.path.length) : x))) });
      } else if (folder) await ws.createFolder(to);
      else await ws.open((await ws.create(to)).path, { kept: true });
      setTree({ chosen: to });
    }, "");
  };

  const keys = (e: KeyboardEvent) => {
    const at = entries.findIndex((x) => x.path === chosen);
    const row = entries[at];
    const go = (i: number) => entries[i] && setTree({ chosen: entries[i].path });
    const moves: Record<string, () => unknown> = {
      ArrowDown: () => go(Math.min(at + 1, entries.length - 1)),
      ArrowUp: () => go(Math.max(at - 1, 0)),
      Home: () => go(0),
      End: () => go(entries.length - 1),
      ArrowRight: () => row?.type === "tree" && (row.open ? go(at + 1) : fold(row.path, true)),
      ArrowLeft: () => row && (row.open ? fold(row.path, false) : dirOf(row.path) && setTree({ chosen: dirOf(row.path) })),
      Enter: () => row && show(row, true),
      " ": () => row && show(row),
      F2: () => row && ws.editable && setTree({ naming: { dir: dirOf(row.path), entry: row } }),
      Delete: () => row && ws.editable && onDelete(row),
    };
    if (!moves[e.key] || e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault();
    moves[e.key]();
  };

  const context = (e: MouseEvent, row?: Row) => {
    e.preventDefault();
    e.stopPropagation();
    if (row) setTree({ chosen: row.path });
    setMenu({ x: e.clientX, y: e.clientY, row });
  };
  const items = (row?: Row): Item[] => {
    const change = row && changes.find((x) => x.path === row.path);
    const dir = place(row);
    const writes: Item[] = ws.editable ? [
      { label: t("New file…"), run: () => ask(dir, false) },
      { label: t("New folder…"), run: () => ask(dir, true) },
      { label: t("Upload files…"), run: () => onPickFiles(dir) },
    ] : [];
    if (!row) return writes;
    return [
      ...(row.type === "blob" ? [{ label: t("Open the file"), run: () => show(row, true) }] : []),
      ...(change ? [{ label: t("Open the changes"), run: () => attempt(() => ws.compare(change), "") }] : []),
      ...(row.type === "blob" || change ? [null] : []),
      ...writes,
      ...(writes.length ? [null] : []),
      { label: t("Copy the path"), run: () => copy(row.path) },
      ...(ws.editable && row.type !== "commit" ? [null,
        { label: t("Rename…"), keys: "f2", inner: true, run: () => setTree({ naming: { dir: dirOf(row.path), entry: row } }) },
        ...(change ? [{ label: t("Discard the changes"), run: () => attempt(() => ws.discard(change), "") }] : []),
        { label: t("Delete"), keys: "delete", inner: true, danger: true, run: () => onDelete(row) }] : []),
    ];
  };

  const drag = (dir: string) => ws.editable && ({
    onDragOver: (e: DragEvent) => { e.preventDefault(); e.stopPropagation(); if (over !== dir) setOver(dir); },
    onDragLeave: () => setOver(null),
    onDrop: (e: DragEvent) => {
      e.preventDefault();
      e.stopPropagation();
      setOver(null);
      const moved = entries.find((x) => x.path === e.dataTransfer.getData("text/x-gitness-path"));
      if (moved && dirOf(moved.path) !== dir) attempt(() => ws.rename(moved, join(dir, moved.name)), "");
      else if (e.dataTransfer.files.length) onUpload(dir, [...e.dataTransfer.files]);
    },
  });

  return (
    <>
      <header>
        <h2 className="grow">{t("Explorer")}</h2>
        {ws.editable && <>
          <button type="button" className="icon-btn" title={t("New file")} aria-label={t("New file")} onClick={() => ask(place(chosenRow), false)}><VscNewFile /></button>
          <button type="button" className="icon-btn" title={t("New folder")} aria-label={t("New folder")} onClick={() => ask(place(chosenRow), true)}><VscNewFolder /></button>
          <button type="button" className="icon-btn" title={t("Upload files")} aria-label={t("Upload files")} onClick={() => onPickFiles(place(chosenRow))}><VscCloudUpload /></button>
        </>}
        <button type="button" className="icon-btn" title={t("Synchronize with the branch")} aria-label={t("Synchronize with the branch")} onClick={onSync}><VscRefresh /></button>
        <button type="button" className="icon-btn" title={t("Fold everything")} aria-label={t("Fold everything")} onClick={() => setTree({ opened: new Set() })}><VscCollapseAll /></button>
      </header>
      <div ref={list} className={`ide-tree${over === "" ? " over" : ""}`} role="tree" aria-label={ws.project.path} tabIndex={0} onKeyDown={keys} onContextMenu={(e) => context(e)} {...drag("")}>
        {rows.map((row) => {
          const depth = "path" in row ? row.depth : row.dir ? row.dir.split("/").length : 0;
          const pad = { paddingInlineStart: 8 + depth * 12 };
          if (!("path" in row)) return <div key="new" className="ide-row" style={pad}><span className="ide-fold" />{row.folder ? <VscFolder className="file-icon" aria-hidden /> : <FileIcon path="" />}<NameField first="" onDone={named} /></div>;
          const state: State | undefined = states.get(row.path);
          const renaming = naming?.entry?.path === row.path;
          return (
            <div key={row.path} className={`ide-row${state ? ` state-${state}` : dirty.has(row.path) ? " state-M" : ""}${over === row.path ? " over" : ""}`} style={pad} title={row.path} role="treeitem" aria-level={depth + 1} aria-selected={chosen === row.path} aria-expanded={row.open}
              draggable={ws.editable && !renaming && row.type !== "commit"} onDragStart={(e) => e.dataTransfer.setData("text/x-gitness-path", row.path)} {...drag(place(row))}
              onClick={() => show(row)} onDoubleClick={() => row.type === "blob" && show(row, true)} onContextMenu={(e) => context(e, row)}>
              <span className="ide-fold">{row.type === "tree" && (row.open ? <VscChevronDown aria-hidden /> : <VscChevronRight aria-hidden />)}</span>
              {row.type === "tree" ? row.open ? <VscFolderOpened className="file-icon" aria-hidden /> : <VscFolder className="file-icon" aria-hidden /> : <FileIcon path={row.path} type={row.type} mode={row.mode} />}
              {renaming ? <NameField first={nameOf(row.path)} onDone={named} /> : <span className="ellipsis grow">{row.name}</span>}
              {state ? <span className="ide-state">{state}</span> : dirty.has(row.path) && <span className="ide-dot" aria-hidden />}
            </div>
          );
        })}
        {!rows.length && ws.isListed("") && <p className="muted pad">{t("No files yet")}</p>}
      </div>
      {menu && !!items(menu.row).length && <Popup label={menu.row?.name || t("Explorer")} x={menu.x} y={menu.y} items={items(menu.row)} onClose={() => setMenu(null)} />}
    </>
  );
}
