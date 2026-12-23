import { useEffect, useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { api, enc } from "../lib/api";
import { decodeText, encPath, encodeText, slug } from "../lib/format";
import { usePage } from "../lib/page";
import { useRefPath } from "../lib/refs";
import { useApi } from "../lib/useApi";
import { Failure, PageHead, Skeleton } from "../ui/bits";
import { Button } from "../ui/controls";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";

/** A text area with line numbers. Tab writes a tab, except after Escape, so that the keyboard can leave. */
export function CodeArea({ value, onChange, label }) {
  const gutter = useRef(null);
  const leaving = useRef(false);
  const key = (e) => {
    if (e.key === "Escape") leaving.current = true;
    else if (e.key === "Tab" && !leaving.current && !e.shiftKey) {
      e.preventDefault();
      const indent = /^ {2,}/m.test(value) || !/^\t/m.test(value) ? "  " : "\t";
      e.target.setRangeText(indent, e.target.selectionStart, e.target.selectionEnd, "end");
      onChange(e.target.value);
    } else if (e.key !== "Shift") leaving.current = false;
  };
  return (
    <div className="code-area">
      <pre ref={gutter} aria-hidden>{Array.from({ length: value.split("\n").length }, (_, i) => i + 1).join("\n")}</pre>
      <textarea value={value} aria-label={label} spellCheck={false} autoCapitalize="off" wrap="off" onKeyDown={key} onChange={(e) => onChange(e.target.value)} onScroll={(e) => (gutter.current.scrollTop = e.target.scrollTop)} />
    </div>
  );
}

function Editor({ project, at, name, gitRef, user, file, path: first, initial }) {
  const navigate = useNavigate();
  const [path, setPath] = useState(first);
  const [text, setText] = useState(initial);
  const [preview, setPreview] = useState(false);
  const isMarkdown = /\.(md|markdown)$/i.test(path);
  const changed = text !== initial || path !== first;
  useEffect(() => {
    if (!changed) return undefined;
    const warn = (e) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [changed]);
  const title = file ? t("Edit file") : t("New file");
  const verb = file ? "Update" : "Add";
  const save = async ({ commit_message, branch, merge_request }) => {
    if (!path || path.endsWith("/")) throw new Error(t("The name of the file is missing"));
    const other = branch !== gitRef && !project.empty_repo;
    const action = file ? (path === first ? "update" : "move") : "create";
    await api.post(`/projects/${project.id}/repository/commits`, {
      branch, ...(other && { start_branch: gitRef }), commit_message: commit_message || `${verb} ${path.split("/").pop()}`,
      actions: [{ action, file_path: path, ...(action === "move" && { previous_path: first }), content: encodeText(text), encoding: "base64", ...(file && { last_commit_id: file.last_commit_id }) }],
    });
    if (other && merge_request) navigate(`${at}/merge_requests/new?source_branch=${enc(branch)}&target_branch=${enc(gitRef)}`);
    else navigate(`${at}/blob/${encPath(branch)}/${encPath(path)}`);
  };
  return (
    <>
      <PageHead title={title} />
      <section className="file">
        <header>
          <label className="grow joined"><span className="muted mono">{gitRef} /</span><input className="mono" value={path} onChange={(e) => setPath(e.target.value)} placeholder={t("File name")} aria-label={t("File name")} autoFocus={!file} required /></label>
          {isMarkdown && <Button small kind="ghost" onClick={() => setPreview(!preview)}>{preview ? t("Write") : t("Preview")}</Button>}
        </header>
        {preview && isMarkdown ? <div className="file-body"><Markdown text={text} context={{ project: name, projectId: project.id, ref: gitRef, dir: path.split("/").slice(0, -1).join("/") }} /></div> : <CodeArea value={text} onChange={setText} label={t("Contents")} />}
      </section>
      <Form submit={t("Commit changes")} onSubmit={save} onCancel={() => navigate(-1)} values={{ branch: gitRef, merge_request: true }}
        fields={(form) => [
          { name: "commit_message", label: t("Commit message"), type: "textarea", rows: 2, placeholder: `${verb} ${path.split("/").pop() || "…"}` },
          { name: "branch", label: t("Target branch"), required: true, hint: t("Another name creates a branch, for example {name}.", { name: `${user.username}-${slug(path.split("/").pop() || "patch")}` }) },
          form.branch !== gitRef && !project.empty_repo && { name: "merge_request", label: t("Start a new merge request with these changes"), type: "checkbox" },
        ]} />
    </>
  );
}

export function EditFile({ rest = "", ...props }) {
  const where = useRefPath(props.project, rest);
  usePage([t("Edit"), where?.path, props.name], { crumbs: [[t("Repository"), `${props.at}/tree/${encPath(where?.ref || "")}`], [t("Edit file")]] });
  const file = useApi(where && `/projects/${props.project.id}/repository/files/${enc(where.path)}`, { ref: where?.ref });
  if (file.error) return <Failure error={file.error} />;
  if (!file.data) return <Skeleton />;
  const text = decodeText(file.data.content);
  if (text == null) return <Failure error={{ message: t("This file isn't a text") }} />;
  return <Editor key={file.data.last_commit_id} {...props} gitRef={where.ref} path={where.path} file={file.data} initial={text} />;
}

export function NewFile({ rest = "", ...props }) {
  const empty = props.project.empty_repo;
  const where = useRefPath(empty ? { ...props.project, default_branch: rest || "main" } : props.project, rest);
  usePage([t("New file"), props.name], { crumbs: [[t("Repository")], [t("New file")]] });
  if (!where) return <Skeleton />;
  return <Editor {...props} gitRef={where.ref} path={where.path && `${where.path}/`} initial="" />;
}
