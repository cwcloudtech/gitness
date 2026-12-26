import { Extension } from "@tiptap/core";
import type { ChainedCommands, Editor } from "@tiptap/core";
import { TaskItem, TaskList } from "@tiptap/extension-list";
import { TableKit } from "@tiptap/extension-table";
import { Markdown } from "@tiptap/markdown";
import { EditorContent, useEditor, useEditorState } from "@tiptap/react";
import StarterKit from "@tiptap/starter-kit";
import { useEffect, useRef, useState } from "react";
import type { SyntheticEvent } from "react";
import type { IconType } from "react-icons";
import { FiBold, FiCheckSquare, FiCode, FiCornerUpLeft, FiCornerUpRight, FiGrid, FiItalic, FiLink, FiList, FiMinus, FiTerminal, FiTrash2 } from "react-icons/fi";
import { MdFormatListNumbered, MdFormatQuote, MdStrikethroughS } from "react-icons/md";
import { t } from "../i18n";
import { renderMarkdown } from "../lib/markdown";
import { Button, Select } from "./controls";
import type { Option } from "./controls";

interface RichTextProps {
  value: string;
  onChange: (value: string) => void;
  onUnfit?: () => void;
  onSubmit?: () => void;
  label: string;
}
type Mark = "bold" | "italic" | "strike" | "code" | "link" | "bulletList" | "orderedList" | "taskList" | "blockquote" | "codeBlock";
type Command = "toggleBold" | "toggleItalic" | "toggleStrike" | "toggleCode" | "toggleBulletList" | "toggleOrderedList" | "toggleTaskList" | "toggleBlockquote" | "toggleCodeBlock"
  | "insertTable" | "deleteTable" | "addRowAfter" | "addColumnAfter" | "setHorizontalRule" | "setParagraph" | "setHeading" | "undo" | "redo";
type Level = Parameters<ChainedCommands["setHeading"]>[0]["level"];
type Tool = [icon: IconType, title: string, run: () => void, active?: boolean, disabled?: boolean];

const plain = (markdown: string) => new DOMParser().parseFromString(renderMarkdown(markdown), "text/html").body.textContent!.replace(/\s+/g, "");

/** What the editor can't hold (HTML, comments, notes) would be lost: these texts stay in Markdown. */
const keeps = (before: string, after: string) => plain(before) === plain(after) && !/<!--|^\s*<\/?\w+[^>]*>|\[\^/m.test(before.replace(/```[\s\S]*?```|`[^`\n]*`/g, ""));

/** The Markdown of the editor, without the escapes which nothing needs: an AI agent reads the file as it is written. */
const written = (editor: Editor) => {
  const raw = editor.getMarkdown();
  const clean = raw.split(/(```[\s\S]*?\n```|`[^`\n]*`)/).map((part, i) => (i % 2 ? part : part.replace(/&lt;(?=[\w/!?])/g, "\\<").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;(?!#?\w+;)/g, "&")
    .replace(/(\w)\\_(?=\w)/g, "$1_").replace(/ \\\*(?= )/g, " *").replace(/\[(https?:[^\]\s]+)\]\(\1\)/g, "<$1>").replace(/\n{3,}/g, "\n\n"))).join("");
  return plain(clean) === plain(raw) ? clean : raw;
};

const blocks = (): Option[] => [["0", t("Text")], ["1", t("Heading {level}", { level: 1 })], ["2", t("Heading {level}", { level: 2 })], ["3", t("Heading {level}", { level: 3 })], ["4", t("Heading {level}", { level: 4 })]];

/** The text as it will look. `onChange` gives its Markdown, only once it's changed. `onUnfit`: this text can only be written in Markdown. */
export default function RichText({ value, onChange, onUnfit, onSubmit, label }: RichTextProps) {
  const [address, setAddress] = useState<string | null>(null);
  const calls = useRef<Pick<RichTextProps, "onChange" | "onSubmit">>({ onChange, onSubmit });
  calls.current = { onChange, onSubmit };
  const editor = useEditor({
    extensions: [
      StarterKit.configure({ link: { openOnClick: false } }), TaskList, TaskItem.configure({ nested: true }), TableKit, Markdown,
      Extension.create({ name: "submit", addKeyboardShortcuts: () => ({ "Mod-Enter": () => { calls.current.onSubmit?.(); return true; } }) }),
    ],
    content: value,
    contentType: "markdown",
    editorProps: { attributes: { class: "markdown", role: "textbox", "aria-multiline": "true", "aria-label": label, dir: "auto" } },
    onUpdate: ({ editor: e }) => calls.current.onChange(written(e)),
  });
  const on = useEditorState({
    editor,
    selector: ({ editor: e }) => ({
      level: String(e.getAttributes("heading").level || 0), table: e.isActive("table"), undo: e.can().undo(), redo: e.can().redo(),
      ...(Object.fromEntries(["bold", "italic", "strike", "code", "link", "bulletList", "orderedList", "taskList", "blockquote", "codeBlock"].map((k) => [k, e.isActive(k)])) as Record<Mark, boolean>),
    }),
  });
  useEffect(() => {
    if (value && !keeps(value, written(editor))) onUnfit?.();
  }, [editor]);
  const run = <K extends Command>(name: K, ...args: Parameters<ChainedCommands[K]>) => () => (editor.chain().focus()[name] as (...args: Parameters<ChainedCommands[K]>) => ChainedCommands)(...args).run();
  const link = (e: SyntheticEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const chain = editor.chain().focus().extendMarkRange("link");
    if (!address!.trim()) chain.unsetLink().run();
    else if (editor.state.selection.empty && !on.link) chain.insertContent({ type: "text", text: address!, marks: [{ type: "link", attrs: { href: address } }] }).run();
    else chain.setLink({ href: address! }).run();
    setAddress(null);
  };
  const tools: Tool[] = [
    [FiBold, t("Bold"), run("toggleBold"), on.bold], [FiItalic, t("Italic"), run("toggleItalic"), on.italic], [MdStrikethroughS, t("Strikethrough"), run("toggleStrike"), on.strike], [FiCode, t("Code"), run("toggleCode"), on.code],
    [FiLink, t("Link"), () => setAddress(address === null ? editor.getAttributes("link").href || "" : null), on.link],
    [FiList, t("Bulleted list"), run("toggleBulletList"), on.bulletList], [MdFormatListNumbered, t("Numbered list"), run("toggleOrderedList"), on.orderedList], [FiCheckSquare, t("Checklist"), run("toggleTaskList"), on.taskList],
    [MdFormatQuote, t("Quote"), run("toggleBlockquote"), on.blockquote], [FiTerminal, t("Code block"), run("toggleCodeBlock"), on.codeBlock],
    on.table ? [FiTrash2, t("Delete the table"), run("deleteTable")] : [FiGrid, t("Table"), run("insertTable", { rows: 3, cols: 3, withHeaderRow: true })],
    [FiMinus, t("Horizontal line"), run("setHorizontalRule")],
    [FiCornerUpLeft, t("Undo"), run("undo"), false, !on.undo], [FiCornerUpRight, t("Redo"), run("redo"), false, !on.redo],
  ];
  return (
    <>
      <div className="md-bar rich-bar" role="toolbar" aria-label={t("Formatting")}>
        <Select value={on.level} options={blocks()} onChange={(v) => (v === "0" ? run("setParagraph") : run("setHeading", { level: Number(v) as Level }))()} aria-label={t("Text style")} />
        {tools.map(([Icon, title, go, active, disabled]) => <button key={title} type="button" className="icon-btn" title={title} aria-label={title} aria-pressed={!!active} disabled={disabled} onClick={go}><Icon /></button>)}
        {on.table && <><Button small onClick={run("addRowAfter")}>{t("Add a row")}</Button><Button small onClick={run("addColumnAfter")}>{t("Add a column")}</Button></>}
      </div>
      {address !== null && (
        <div className="rich-link">
          <input value={address} onChange={(e) => setAddress(e.target.value)} onKeyDown={(e) => (e.key === "Enter" ? link(e) : e.key === "Escape" && setAddress(null))} placeholder="https://…" aria-label={t("Address of the link")} autoFocus />
          <Button small onClick={link}>{t("OK")}</Button>
        </div>
      )}
      <EditorContent editor={editor} className="rich-text" />
    </>
  );
}
