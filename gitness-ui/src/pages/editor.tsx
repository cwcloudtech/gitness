import { lazy, Suspense, useEffect, useState } from "react";
import type { ReactNode } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import { api, enc } from "../lib/api";
import { decodeText, encPath, encodeText } from "../lib/format";
import { usePage } from "../lib/page";
import { useRefPath } from "../lib/refs";
import { useApi } from "../lib/useApi";
import { useCiFile } from "../lib/ci";
import type { Branch, LintResult, MergeRequest, RepositoryFile, With } from "../types";
import { Alert, Card, Failure, PageHead, Skeleton } from "../ui/bits";
import { Action, Button } from "../ui/controls";
import type { Option } from "../ui/controls";
import { RefPicker } from "../ui/pickers";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import type { ProjectPage } from "../routes";

const CodeEditor = lazy(() => import("../ui/CodeEditor"));

interface EditorProps extends Pick<ProjectPage, "project" | "at" | "name" | "user"> {
  gitRef: string;
  file?: RepositoryFile;
  path: string;
  initial: string;
  title?: string;
  message?: string;
  above?: ReactNode;
  below?: (text: string) => ReactNode;
}
interface CommitForm {
  commit_message: string;
  how: "direct" | "request";
  branch: string;
}
function Editor({ project, at, name, gitRef, user, file, path: first, initial, title = file ? t("Edit file") : t("New file"), message = file ? `Edit ${file.file_name}` : "Add new file", above, below }: EditorProps) {
  const navigate = useNavigate();
  const [path, setPath] = useState(first);
  const [text, setText] = useState(initial);
  const [preview, setPreview] = useState(false);
  const isMarkdown = /\.(md|markdown)$/i.test(path);
  const changed = text !== initial || path !== first;
  useEffect(() => {
    if (!changed) return undefined;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [changed]);
  // A tag or a commit can't be changed, nor a protected branch by everyone: a merge request can always be opened.
  const branches = useApi<Branch[]>(!project.empty_repo && `/projects/${project.id}/repository/branches`, { search: `^${gitRef}$` });
  const own = branches.data?.find((b) => b.name === gitRef);
  const direct = project.empty_repo || (own && own.can_push !== false);
  const requests = !project.empty_repo && project.merge_requests_enabled !== false;
  const [temporary] = useState(() => `${user!.username}-${gitRef}-patch-${String(Date.now()).slice(-5)}`);
  const save = async ({ commit_message, how, branch }: CommitForm) => {
    if (!path || path.endsWith("/")) throw new Error(t("The name of the file is missing"));
    const request = how === "request";
    const action = file ? (path === first ? "update" : "move") : "create";
    await api.post(`/projects/${project.id}/repository/commits`, {
      branch: request ? branch : gitRef, ...(request && { start_branch: gitRef }), commit_message,
      actions: [{ action, file_path: path, ...(action === "move" && { previous_path: first }), content: encodeText(text), encoding: "base64", ...(file && { last_commit_id: file.last_commit_id }) }],
    });
    if (!request) return navigate(`${at}/blob/${encPath(gitRef)}/${encPath(path)}`);
    const target = own ? gitRef : project.default_branch;
    const [subject, ...details] = commit_message.trim().split("\n");
    try {
      const mr = await api.post<MergeRequest>(`/projects/${project.id}/merge_requests`, { source_branch: branch, target_branch: target, title: subject, description: details.join("\n").trim(), remove_source_branch: true });
      return navigate(`${at}/merge_requests/${mr.iid}`);
    } catch (e) {
      // The commit is made: what is left is its merge request.
      navigate(`${at}/merge_requests/new?source_branch=${enc(branch)}&target_branch=${enc(target)}`);
      throw e;
    }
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
        {preview && isMarkdown ? <div className="file-body"><Markdown text={text} context={{ project: name, projectId: project.id, ref: gitRef, dir: path.split("/").slice(0, -1).join("/") }} /></div> : <Suspense fallback={<Skeleton lines={14} />}><CodeEditor path={path} value={text} onChange={setText} label={t("Contents")} /></Suspense>}
      </section>
      {below?.(text)}
      {(project.empty_repo || branches.data || branches.error) && (
        <Form submit={({ how }) => (how === "request" ? t("Create merge request") : t("Commit changes"))} onSubmit={save} onCancel={() => navigate(-1)} values={{ commit_message: message, how: direct || !requests ? "direct" : "request", branch: temporary }}
          fields={(form) => [
            { name: "commit_message", label: t("Commit message"), type: "textarea", rows: 2, required: true },
            requests && { name: "how", label: t("Where to commit"), type: "radio", options: ([
              direct && ["direct", t("Commit directly to the {branch} branch", { branch: gitRef })],
              ["request", t("Create a merge request"), t("The change is committed to a temporary branch, which is deleted once merged.")],
            ] as (Option | false | undefined)[]).filter((x) => !!x) },
            form.how === "request" && { name: "branch", label: t("Temporary branch"), required: true, className: "mono" },
          ]} />
      )}
    </>
  );
}

export function EditFile({ rest = "", ...props }: ProjectPage) {
  const where = useRefPath(props.project, rest);
  usePage([t("Edit"), where?.path, props.name], { crumbs: [[t("Repository"), `${props.at}/tree/${encPath(where?.ref || "")}`], [t("Edit file")]] });
  const file = useApi<RepositoryFile>(where && `/projects/${props.project.id}/repository/files/${enc(where.path)}`, { ref: where?.ref });
  if (props.level < DEVELOPER) return <Failure error={{ status: 403 }} />;
  if (file.error) return <Failure error={file.error} />;
  if (!file.data) return <Skeleton />;
  const text = decodeText(file.data.content);
  if (text == null) return <Failure error={{ message: t("This file isn't a text") }} />;
  return <Editor key={file.data.last_commit_id} {...props} gitRef={where!.ref} path={where!.path} file={file.data} initial={text} />;
}

export function NewFile({ rest = "", ...props }: ProjectPage) {
  const empty = props.project.empty_repo;
  const where = useRefPath(empty ? { ...props.project, default_branch: rest || "main" } : props.project, rest);
  usePage([t("New file"), props.name], { crumbs: [[t("Repository")], [t("New file")]] });
  if (props.level < DEVELOPER) return <Failure error={{ status: 403 }} />;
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

type Checked = With<LintResult, { jobs: { name: string; stage: string }[] | null }>;

/** What the API finds in a configuration. */
function Lint({ project, gitRef, text }: Pick<ProjectPage, "project"> & { gitRef: string; text: string }) {
  const [state, setState] = useState<{ text: string; res: Checked } | null>(null);
  // A result is only about the text it was asked for.
  const res = state?.text === text ? state.res : null;
  return (
    <>
      <div className="toolbar"><Action done="" run={async () => setState({ text, res: await api.post<Checked>(`/projects/${project.id}/ci/lint`, { content: text, ref: gitRef, include_jobs: true }) })}>{t("Validate")}</Action></div>
      {res && (res.valid ? <Alert kind="success">{t("The configuration is valid.")}</Alert> : <Alert kind="danger"><ul>{res.errors.map((e) => <li key={e}>{e}</li>)}</ul></Alert>)}
      {!!res?.warnings?.length && <Alert kind="warning"><ul>{res.warnings.map((w) => <li key={w}>{w}</li>)}</ul></Alert>}
      {!!res?.jobs?.length && <Card title={t("Jobs")} count={res.jobs.length} flush><ul className="rows tight">{res.jobs.map((j) => <li className="row" key={j.name}><strong className="grow">{j.name}</strong><span className="muted">{j.stage}</span></li>)}</ul></Card>}
      {res?.merged_yaml && <details><summary>{t("Full configuration")}</summary><pre className="commands">{res.merged_yaml}</pre></details>}
    </>
  );
}

export function CiEditor({ project, at, name, level, ...props }: ProjectPage) {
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
      {!ci.file && <Alert>{t("This branch has no CI/CD configuration yet. Here is an example to start from, in {file}.", { file: ci.path! })}</Alert>}
    </>
  );
  return <Editor key={`${ref}:${ci.file?.last_commit_id}`} {...props} project={project} at={at} name={name} title={title} gitRef={ref} path={ci.path!} file={ci.file} message={`Update ${ci.path} file`} initial={text} above={above} below={(value) => <Lint project={project} gitRef={ref} text={value} />} />;
}
