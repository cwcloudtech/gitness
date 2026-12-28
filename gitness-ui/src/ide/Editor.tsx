import { useEffect, useRef, useState } from "react";
import type { editor } from "monaco-editor/editor/editor.api";
import { t } from "../i18n";
import { Empty, Skeleton } from "../ui/bits";
import { Button } from "../ui/controls";
import { Markdown } from "../ui/Markdown";
import { languageOf, monaco, useMonacoTheme } from "../ui/monaco";
import { toast } from "../ui/toast";
import { dirOf, nameOf } from "./workspace";
import type { Doc, Tab, Workspace } from "./workspace";
import { options } from "./options";

const images: Record<string, string | undefined> = { png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", ico: "image/x-icon", bmp: "image/bmp", avif: "image/avif" };
const ending = (path: string) => nameOf(path).split(".").pop()!.toLowerCase();
export const canPreview = (path: string) => /\.(md|markdown|mdown|svg)$/i.test(path);

/** The text of a file, as it's typed. */
const useText = (doc?: Doc) => {
  const [text, setText] = useState(() => doc?.model?.getValue() ?? "");
  useEffect(() => {
    if (!doc?.model) return undefined;
    const { model } = doc;
    let timer = 0;
    setText(model.getValue());
    const listener = model.onDidChangeContent(() => {
      clearTimeout(timer);
      timer = window.setTimeout(() => setText(model.getValue()), 200);
    });
    return () => {
      clearTimeout(timer);
      listener.dispose();
    };
  }, [doc?.model]);
  return text;
};

function Preview({ ws, doc }: { ws: Workspace; doc: Doc }) {
  const text = useText(doc);
  if (ending(doc.path) === "svg") return <div className="ide-image"><img src={`data:image/svg+xml,${encodeURIComponent(text)}`} alt={nameOf(doc.path)} /></div>;
  return <div className="ide-preview"><Markdown text={text} context={{ project: ws.project.path_with_namespace, projectId: ws.project.id, ref: ws.branch, dir: dirOf(doc.path) }} /></div>;
}

function NoText({ doc }: { doc: Doc }) {
  const type = images[ending(doc.path)];
  if (type) return <div className="ide-image"><img src={`data:${type};base64,${doc.data}`} alt={nameOf(doc.path)} /></div>;
  return <Empty title={t("This file isn't a text in UTF-8")}>{t("It can be renamed, replaced or deleted, not edited here.")}</Empty>;
}

export type CodeEditor = editor.IStandaloneCodeEditor;
interface EditorProps {
  ws: Workspace;
  tab: Tab;
  onEditor: (code: CodeEditor | null) => void;
}

const views = new WeakMap<Tab, editor.ICodeEditorViewState | null>();

const settings = (ws: Workspace): editor.IEditorOptions & editor.IGlobalEditorOptions => {
  const { wrap, minimap } = options.get();
  return {
    // Without it, the menu of the right click has no background.
    useShadowDOM: false, automaticLayout: true, fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--mono"), fontSize: 13, fixedOverflowWidgets: true, scrollBeyondLastLine: false, padding: { top: 6 },
    minimap: { enabled: minimap }, wordWrap: wrap ? "on" : "off", readOnly: !ws.editable, tabSize: 2, bracketPairColorization: { enabled: true }, stickyScroll: { enabled: true }, renderWhitespace: "selection",
  } as editor.IEditorOptions & editor.IGlobalEditorOptions;
};

function Code({ ws, tab, onEditor }: EditorProps) {
  const box = useRef<HTMLDivElement>(null);
  const code = useRef<CodeEditor>(null);
  const now = options.use();
  useEffect(() => {
    const made = monaco.editor.create(box.current!, { ...settings(ws), model: null });
    code.current = made;
    onEditor(made);
    return () => {
      onEditor(null);
      made.dispose();
    };
  }, []);
  useEffect(() => code.current!.updateOptions(settings(ws)), [now, ws.editable]);
  const model = tab.doc!.model!;
  useEffect(() => {
    const made = code.current!;
    made.setModel(model);
    made.updateOptions({ ariaLabel: tab.path });
    const view = views.get(tab);
    if (view) made.restoreViewState(view);
    // The box at the top gives the focus back when it closes.
    if (!document.querySelector("dialog[open]") && !document.activeElement?.closest(".ide-side")) made.focus();
    // A single click in the side bar leaves the keyboard there, as in VS Code.
    return () => {
      views.set(tab, made.saveViewState());
      if (!model.isDisposed()) made.setModel(null);
    };
  }, [tab, model]);
  const focus = ws.focus.use();
  useEffect(() => {
    if (!focus) return;
    ws.focus.set(false);
    code.current!.focus();
  }, [focus, tab, model]);
  return <div className="ide-code" dir="ltr" ref={box} />;
}

function Diff({ ws, tab, onEditor }: EditorProps) {
  const box = useRef<HTMLDivElement>(null);
  const diff = useRef<editor.IStandaloneDiffEditor>(null);
  const [old, setOld] = useState<string | null>();
  const now = options.use();
  const { doc, path } = tab;
  const base = doc?.base;
  useEffect(() => {
    if (doc) return setOld(doc.from ? base : "");
    let left = false;
    setOld(undefined);
    ws.original(path).then((text) => !left && setOld(text), toast.error);
    return () => void (left = true);
  }, [doc, path, base, ws]);
  useEffect(() => {
    if (typeof old !== "string") return undefined;
    const made = monaco.editor.createDiffEditor(box.current!, { ...settings(ws), originalEditable: false, renderSideBySide: options.get().split, useInlineViewWhenSpaceIsLimited: true, ignoreTrimWhitespace: false, readOnly: !ws.editable || !doc });
    diff.current = made;
    const language = languageOf(path, old);
    const original = monaco.editor.createModel(old, language);
    const empty = doc?.model ? null : monaco.editor.createModel("", language);
    made.setModel({ original, modified: doc?.model || empty! });
    const first = made.onDidUpdateDiff(() => {
      first.dispose();
      const [change] = made.getLineChanges() || [];
      if (change) made.revealLineInCenter(change.modifiedStartLineNumber || 1);
    });
    onEditor(made.getModifiedEditor() as CodeEditor);
    return () => {
      onEditor(null);
      made.dispose();
      original.dispose();
      empty?.dispose();
    };
  }, [old, doc, doc?.model, path, now]);
  if (old === null) return <Empty title={t("This file isn't a text in UTF-8")} />;
  return old === undefined ? <Skeleton lines={8} /> : <div className="ide-code" dir="ltr" ref={box} />;
}

/** What the open tab shows. */
export function Editor({ ws, tab, onEditor }: EditorProps) {
  const theme = useMonacoTheme();
  useEffect(() => monaco.editor.setTheme(theme === "light" ? "vs" : theme), [theme]);
  const { doc, kind } = tab;
  if (doc && !doc.model) return <NoText doc={doc} />;
  if (kind === "diff") return <Diff key={tab.id} ws={ws} tab={tab} onEditor={onEditor} />;
  return kind === "preview" ? <Preview key={tab.id} ws={ws} doc={doc!} /> : <Code ws={ws} tab={tab} onEditor={onEditor} />;
}

export function Welcome({ actions }: { actions: { label: string; keys?: string; run: () => unknown }[] }) {
  return <div className="ide-welcome">{actions.map((a) => <p key={a.label}><Button kind="ghost" onClick={a.run}>{a.label}</Button>{a.keys && <kbd>{a.keys}</kbd>}</p>)}</div>;
}
