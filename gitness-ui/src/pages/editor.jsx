import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { api, enc } from "../lib/api";
import { decodeText, encPath, encodeText, slug } from "../lib/format";
import { usePage } from "../lib/page";
import { useRefPath } from "../lib/refs";
import { useApi } from "../lib/useApi";
import { useCiFile } from "../lib/ci";
import { Alert, Card, Failure, PageHead, Skeleton } from "../ui/bits";
import { Action, Button } from "../ui/controls";
import { RefPicker } from "../ui/pickers";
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

function Editor({ project, at, name, gitRef, user, file, path: first, initial, title = file ? t("Edit file") : t("New file"), above, below }) {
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
      {above}
      <section className="file">
        <header>
          <label className="grow joined"><span className="muted mono">{gitRef} /</span><input className="mono" value={path} onChange={(e) => setPath(e.target.value)} placeholder={t("File name")} aria-label={t("File name")} autoFocus={!file} required /></label>
          {isMarkdown && <Button small kind="ghost" onClick={() => setPreview(!preview)}>{preview ? t("Write") : t("Preview")}</Button>}
        </header>
        {preview && isMarkdown ? <div className="file-body"><Markdown text={text} context={{ project: name, projectId: project.id, ref: gitRef, dir: path.split("/").slice(0, -1).join("/") }} /></div> : <CodeArea value={text} onChange={setText} label={t("Contents")} />}
      </section>
      {below?.(text)}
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

const starter = `stages:
  - build
  - test
  - deploy

build-job:
  stage: build
  script:
    - echo "Compiling the code"

unit-test-job:
  stage: test
  script:
    - echo "Running the tests"

deploy-job:
  stage: deploy
  script:
    - echo "Deploying"
  environment: production
  rules:
    - if: $CI_COMMIT_BRANCH == $CI_DEFAULT_BRANCH
`;

/** What the API finds in a configuration. */
function Lint({ project, gitRef, text }) {
  const [state, setState] = useState(null);
  // A result is only about the text it was asked for.
  const res = state?.text === text ? state.res : null;
  return (
    <>
      <div className="toolbar"><Action done="" run={async () => setState({ text, res: await api.post(`/projects/${project.id}/ci/lint`, { content: text, ref: gitRef, include_jobs: true }) })}>{t("Validate")}</Action></div>
      {res && (res.valid ? <Alert kind="success">{t("The configuration is valid.")}</Alert> : <Alert kind="danger"><ul>{res.errors.map((e) => <li key={e}>{e}</li>)}</ul></Alert>)}
      {res?.warnings?.length > 0 && <Alert kind="warning"><ul>{res.warnings.map((w) => <li key={w}>{w}</li>)}</ul></Alert>}
      {res?.jobs?.length > 0 && <Card title={t("Jobs")} count={res.jobs.length} flush><ul className="rows tight">{res.jobs.map((j) => <li className="row" key={j.name}><strong className="grow">{j.name}</strong><span className="muted">{j.stage}</span></li>)}</ul></Card>}
      {res?.merged_yaml && <details><summary>{t("Full configuration")}</summary><pre className="commands">{res.merged_yaml}</pre></details>}
    </>
  );
}

export function CiEditor({ project, at, name, level, ...props }) {
  const [query, setQuery] = useSearchParams();
  const ref = query.get("branch_name") || project.default_branch || "main";
  usePage([t("Pipeline editor"), name], { crumbs: [[t("Pipelines"), `${at}/pipelines`], [t("Pipeline editor")]] });
  const ci = useCiFile(project, ref);
  if (level < DEVELOPER) return <Failure error={{ status: 403 }} />;
  const title = t("Pipeline editor");
  if (ci.external) {
    const url = /^https?:/.test(ci.external);
    const [, path, other, branch = "HEAD"] = /^(.+?)@([^:]+)(?::(.+))?$/.exec(url ? "" : ci.external) || [];
    return (
      <>
        <PageHead title={title} />
        <Alert>{t("The settings of the project take its CI/CD configuration from another place:")} {url ? <a href={ci.external} target="_blank" rel="noopener noreferrer">{ci.external}</a> : <Link to={`/${other}/-/blob/${encPath(branch)}/${encPath(path)}`}>{ci.external}</Link>}</Alert>
        {level >= MAINTAINER && <Button to={`${at}/settings/ci_cd`}>{t("CI/CD settings")}</Button>}
      </>
    );
  }
  if (ci.error) return <Failure error={ci.error} />;
  if (ci.loading) return <Skeleton />;
  const text = ci.file ? decodeText(ci.file.content) : starter;
  if (text == null) return <Failure error={{ message: t("This file isn't a text") }} />;
  const above = (
    <>
      {!project.empty_repo && <div className="toolbar"><RefPicker project={project} tags={false} value={ref} onPick={(branch_name) => setQuery({ branch_name })} /></div>}
      {!ci.file && <Alert>{t("This branch has no CI/CD configuration yet. Here is an example to start from, in {file}.", { file: ci.path })}</Alert>}
    </>
  );
  return <Editor key={`${ref}:${ci.file?.last_commit_id}`} {...props} project={project} at={at} name={name} title={title} gitRef={ref} path={ci.path} file={ci.file} initial={text} above={above} below={(value) => <Lint project={project} gitRef={ref} text={value} />} />;
}
