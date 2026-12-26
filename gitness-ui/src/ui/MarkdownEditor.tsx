import { useRef, useState } from "react";
import type { IconType } from "react-icons";
import { FiBold, FiCheckSquare, FiCode, FiFilePlus, FiItalic, FiLink, FiList, FiPaperclip } from "react-icons/fi";
import { t } from "../i18n";
import { api } from "../lib/api";
import type { Project, Upload } from "../types";
import { Highlighted } from "./CodeArea";
import { Markdown } from "./Markdown";
import { attempt } from "./toast";

/** The project where the files go, and which the references are about. */
export type EditorProject = Pick<Project, "id" | "path_with_namespace">;
export interface MarkdownEditorProps {
  value: string;
  onChange: (value: string) => void;
  /** Without it, no file can be sent. */
  project?: EditorProject | null;
  label?: string;
  rows?: number;
  onSubmit?: () => void;
  autoFocus?: boolean;
  line?: string;
  placeholder?: string;
  id?: string;
}
type Tool = [icon: IconType, title: string, run: () => void];

/** A text area for Markdown: a tool bar, a preview, and the files dropped or pasted. `line`: the line of code to suggest a change for. */
export default function MarkdownEditor({ value, onChange, project, label = t("Comment"), rows = 5, onSubmit, autoFocus, line, placeholder = t("Write a comment or drag your files here…"), id }: MarkdownEditorProps) {
  const [preview, setPreview] = useState(false);
  const [uploading, setUploading] = useState(false);
  const area = useRef<HTMLTextAreaElement>(null);
  const file = useRef<HTMLInputElement>(null);
  const current = useRef(value);
  current.current = value;

  const insert = (before: string, after = "", line = false) => {
    const el = area.current!;
    const { selectionStart: from, selectionEnd: to } = el;
    const picked = value.slice(from, to);
    const text = line ? (picked || "").split("\n").map((l) => before + l).join("\n") : before + picked + after;
    onChange(value.slice(0, from) + text + value.slice(to));
    requestAnimationFrame(() => {
      el.focus();
      const at = from + (picked ? text.length : before.length);
      el.setSelectionRange(at, at);
    });
  };
  const upload = async (files: File[]) => {
    if (!project || !files.length) return;
    setUploading(true);
    for (const f of files) {
      const body = new FormData();
      body.append("file", f);
      const res = await attempt(() => api.post<Upload>(`/projects/${project.id}/uploads`, body), t("{name} is uploaded", { name: f.name }));
      if (res) onChange(`${current.current}${current.current && !current.current.endsWith("\n") ? "\n" : ""}${res.value.markdown}\n`);
    }
    setUploading(false);
  };
  const tools = ([
    [FiBold, t("Bold"), () => insert("**", "**")],
    [FiItalic, t("Italic"), () => insert("_", "_")],
    [FiCode, t("Code"), () => insert("`", "`")],
    [FiLink, t("Link"), () => insert("[", "](url)")],
    [FiList, t("List"), () => insert("- ", "", true)],
    [FiCheckSquare, t("Task list"), () => insert("- [ ] ", "", true)],
    line !== undefined && [FiFilePlus, t("Insert suggestion"), () => insert(`\`\`\`suggestion:-0+0\n${line}\n\`\`\`\n`)],
  ] as (Tool | false)[]).filter((x) => !!x);
  return (
    <div className="md-editor">
      <div className="md-bar">
        <button type="button" className={preview ? "" : "active"} onClick={() => setPreview(false)}>{t("Write")}</button>
        <button type="button" className={preview ? "active" : ""} onClick={() => setPreview(true)}>{t("Preview")}</button>
        <span className="push" />
        {!preview && tools.map(([Icon, title, run]) => <button key={title} type="button" className="icon-btn" title={title} aria-label={title} onClick={run}><Icon /></button>)}
        {!preview && project && <button type="button" className="icon-btn" title={t("Attach a file")} aria-label={t("Attach a file")} onClick={() => file.current!.click()}><FiPaperclip /></button>}
        <input ref={file} type="file" multiple hidden onChange={(e) => { upload([...e.target.files!]); e.target.value = ""; }} />
      </div>
      {preview ? <div className="md-preview">{value ? <Markdown text={value} context={{ project: project?.path_with_namespace, projectId: project?.id }} /> : <p className="muted">{t("Nothing to preview.")}</p>}</div> : (
        <Highlighted ref={area} id={id} language="markdown" value={value} rows={rows} aria-label={label} placeholder={placeholder} autoFocus={autoFocus} spellCheck autoCapitalize="sentences" onChange={onChange}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey) && onSubmit) {
              e.preventDefault();
              onSubmit();
            }
          }}
          onPaste={(e) => {
            if (!e.clipboardData.files.length) return;
            e.preventDefault();
            upload([...e.clipboardData.files]);
          }}
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            if (!e.dataTransfer.files.length) return;
            e.preventDefault();
            upload([...e.dataTransfer.files]);
          }} />
      )}
      {uploading && <p className="muted pad" role="status">{t("Uploading")}…</p>}
    </div>
  );
}
