import { useEffect, useMemo, useState } from "react";
import type { MouseEvent } from "react";
import { FiCode, FiDownload, FiEye } from "react-icons/fi";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER } from "../lib/access";
import { api, enc } from "../lib/api";
import { bytes, decodeText, encPath, ideUrl } from "../lib/format";
import { highlightLines, languageOf } from "../lib/highlight";
import { usePage } from "../lib/page";
import { useRefPath } from "../lib/refs";
import { useApi } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Branch, Commit, Project, RepositoryFile } from "../types";
import { Badge, Empty, Loaded, Skeleton, Time } from "../ui/bits";
import { Button, CopyButton, Modal } from "../ui/controls";
import { FileIcon } from "../ui/FileIcon";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import { RefPicker } from "../ui/pickers";
import { CommitAvatar, FileTable, LastCommit, Readme } from "../ui/repository";

interface PathBarProps {
  project: Project;
  gitRef: string;
  path?: string;
  at: string;
  /** The page of the other branches. */
  kind?: string;
}

/** Where we are in the repository, each directory being a link. */
export function PathBar({ project, gitRef, path, at, kind = "tree" }: PathBarProps) {
  const navigate = useNavigate();
  const parts = path ? path.split("/") : [];
  return (
    <div className="path-bar">
      <RefPicker project={project} value={/^[0-9a-f]{40}$/.test(gitRef) ? gitRef.slice(0, 8) : gitRef} onPick={(r) => navigate(`${at}/${kind}/${encPath(r)}${path && `/${encPath(path)}`}`)} />
      <h1 className="path mono">
        <Link to={`${at}/tree/${encPath(gitRef)}`}>{project.path}</Link>
        {parts.map((name, i) => <span key={i}> / {i === parts.length - 1 ? <strong>{name}</strong> : <Link to={`${at}/tree/${encPath(gitRef)}/${encPath(parts.slice(0, i + 1).join("/"))}`}>{name}</Link>}</span>)}
        {path && <CopyButton text={path} title={t("Copy file path")} />}
      </h1>
    </div>
  );
}

export function Tree({ project, at, name, level, rest = "" }: ProjectPage) {
  const where = useRefPath(project, rest);
  usePage([where?.path || t("Files"), where?.ref, name], { crumbs: [[t("Repository")]], index: project.visibility === "public" });
  if (!where) return <Skeleton />;
  const { ref, path } = where;
  const here = `${encPath(ref)}${path && `/${encPath(path)}`}`;
  return (
    <>
      <div className="toolbar">
        <PathBar project={project} gitRef={ref} path={path} at={at} />
        <span className="push" />
        <Button to={`${at}/commits/${here}`}>{t("History")}</Button>
        {level >= DEVELOPER && <Button to={`${at}/new/${here}`}>{t("New file")}</Button>}
        {level >= DEVELOPER && <Button to={ideUrl(name, ref)}>{t("Web IDE")}</Button>}
        <Button icon={FiDownload} title={t("Download source code")} aria-label={t("Download source code")} href={`${at}/archive/${encPath(ref)}/${project.path}-${ref.replaceAll("/", "-")}.zip`} download />
      </div>
      <LastCommit project={project} gitRef={ref} path={path} at={at} />
      <FileTable project={project} gitRef={ref} path={path} at={at} />
      <Readme project={project} gitRef={ref} path={path} />
    </>
  );
}

const hashLines = (hash: string) => {
  const m = /^#L(\d+)(?:-L?(\d+))?$/.exec(hash);
  return m ? [Number(m[1]), Number(m[2] || m[1])] : [0, 0];
};

/** Numbered lines: a click on a number, then another with Shift, gives the address of a range. */
function Code({ text, path }: { text: string; path: string }) {
  const { hash } = useLocation();
  const navigate = useNavigate();
  const lines = useMemo(() => highlightLines(text.replace(/\n$/, ""), languageOf(path)), [text, path]);
  const [from, to] = hashLines(hash);
  useEffect(() => {
    if (from) document.getElementById(`L${from}`)?.scrollIntoView({ block: "center" });
    // Only when arriving: a click on a number doesn't move the page.
  }, [lines]);
  const pick = (e: MouseEvent, n: number) => {
    e.preventDefault();
    navigate({ hash: e.shiftKey && from ? `#L${Math.min(from, n)}-${Math.max(from, n)}` : `#L${n}` }, { replace: true, preventScrollReset: true });
  };
  return (
    <div className="code">
      <table>
        <tbody>
          {lines.map((html, i) => {
            const n = i + 1;
            return (
              <tr key={n} id={`L${n}`} className={n >= from && n <= to ? "picked" : ""}>
                <td className="line-number"><a href={`#L${n}`} onClick={(e) => pick(e, n)} aria-label={t("Line {n}", { n })}>{n}</a></td>
                <td dangerouslySetInnerHTML={{ __html: html || "\n" }} />
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

const images: Record<string, string | undefined> = Object.assign(Object.create(null), { png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", ico: "image/x-icon", bmp: "image/bmp", avif: "image/avif", svg: "image/svg+xml" });

function DeleteFile({ project, gitRef, path, at, onClose }: { project: Project; gitRef: string; path: string; at: string; onClose: () => void }) {
  const navigate = useNavigate();
  return (
    <Modal title={t("Delete {name}?", { name: path.split("/").pop()! })} onClose={onClose}>
      <Form danger submit={t("Delete file")} onCancel={onClose} values={{ commit_message: `Delete ${path.split("/").pop()}` }}
        fields={[{ name: "commit_message", label: t("Commit message"), type: "textarea", rows: 2, required: true }]}
        onSubmit={async (form) => {
          await api.del(`/projects/${project.id}/repository/files/${enc(path)}`, { ...form, branch: gitRef });
          navigate(`${at}/tree/${encPath([gitRef, ...path.split("/").slice(0, -1)].join("/"))}`);
        }} />
    </Modal>
  );
}

export function Blob({ project, at, name, level, rest = "" }: ProjectPage) {
  const where = useRefPath(project, rest);
  const path = where?.path || "";
  const ref = where?.ref || "";
  usePage([path, ref, name], { crumbs: [[t("Repository"), `${at}/tree/${encPath(ref)}`], [path.split("/").pop()!]], index: project.visibility === "public" });
  const file = useApi<RepositoryFile>(where && `/projects/${project.id}/repository/files/${enc(path)}`, { ref });
  const [query] = useSearchParams();
  const { hash } = useLocation();
  const isMarkdown = /\.(md|markdown|mdown)$/i.test(path);
  const [plain, setPlain] = useState<boolean | null>(null);
  const [deleting, setDeleting] = useState(false);
  // Only a branch can be changed: directly, or by a merge request when it is protected.
  const branch = useApi<Branch[]>(where && level >= DEVELOPER && !/^[0-9a-f]{40}$/.test(where.ref) && `/projects/${project.id}/repository/branches`, { search: `^${ref}$` });
  const own = branch.data?.find((b) => b.name === ref);
  const canEdit = !!own && (own.can_push !== false || project.merge_requests_enabled !== false);
  if (!where) return <Skeleton />;
  const here = `${encPath(ref)}/${encPath(path)}`;
  const raw = `${at}/raw/${here}`;
  const source = plain ?? (!isMarkdown || query.get("plain") === "1" || hash.startsWith("#L"));
  return (
    <>
      <div className="toolbar">
        <PathBar project={project} gitRef={ref} path={path} at={at} kind="blob" />
        <span className="push" />
        <Button to={`${at}/commits/${here}`}>{t("History")}</Button>
        <Button to={`${at}/blame/${here}`}>{t("Blame")}</Button>
        <Button to={`${at}/blob/${file.data?.commit_id || encPath(ref)}/${encPath(path)}${hash}`} className="desktop-only">{t("Permalink")}</Button>
      </div>
      <LastCommit project={project} gitRef={ref} path={path} at={at} />
      <Loaded from={file} lines={14}>
        {(f) => {
          const ext = path.split(".").pop()!.toLowerCase();
          const image = images[ext];
          const text = image && ext !== "svg" ? null : decodeText(f.content);
          const lfs = text?.startsWith("version https://git-lfs.github.com/spec/v1") && /size (\d+)/.exec(text);
          return (
            <section className="file">
              <header>
                <FileIcon path={path} /><strong className="ellipsis">{f.file_name}</strong><span className="muted nowrap">{bytes(f.size)}</span>{lfs && <Badge>LFS</Badge>}{f.execute_filemode && <Badge>{t("executable")}</Badge>}
                <span className="push" />
                {isMarkdown && text != null && <Button small kind="ghost" icon={source ? FiEye : FiCode} onClick={() => setPlain(!source)}>{source ? t("Preview") : t("Source")}</Button>}
                {canEdit && text != null && !lfs && <Button small to={`${at}/edit/${here}`}>{t("Edit")}</Button>}
                {canEdit && !lfs && <Button small to={ideUrl(name, ref, path)}>{t("Web IDE")}</Button>}
                {own && own.can_push !== false && <Button small onClick={() => setDeleting(true)}>{t("Delete")}</Button>}
                {text != null && !lfs && <CopyButton text={text} title={t("Copy file contents")} />}
                <Button small kind="ghost" href={raw} title={t("Open raw")}>{t("Raw")}</Button>
                <Button small kind="ghost" icon={FiDownload} href={`${raw}?inline=false`} download={f.file_name} title={t("Download")} aria-label={t("Download")} />
              </header>
              {lfs ? <Empty title={t("This file is stored in Git LFS")} action={<Button href={raw} icon={FiDownload}>{`${t("Download")} (${bytes(Number(lfs[1]))})`}</Button>} />
                : image && !(ext === "svg" && plain) ? <div className="image-view"><img src={`data:${image};base64,${f.content}`} alt={f.file_name} /></div>
                : text == null ? <Empty title={t("This file can't be shown")} action={<Button href={`${raw}?inline=false`} icon={FiDownload}>{`${t("Download")} (${bytes(f.size)})`}</Button>} />
                : !text ? <p className="muted pad">{t("Empty file")}</p>
                : source ? <Code text={text} path={path} />
                : <div className="file-body"><Markdown text={text} context={{ project: name, projectId: project.id, ref, dir: path.split("/").slice(0, -1).join("/") }} /></div>}
            </section>
          );
        }}
      </Loaded>
      {deleting && <DeleteFile project={project} gitRef={ref} path={path} at={at} onClose={() => setDeleting(false)} />}
    </>
  );
}

export function Blame({ project, at, name, rest = "" }: ProjectPage) {
  const where = useRefPath(project, rest);
  usePage([t("Blame"), where?.path, name], { crumbs: [[t("Repository"), `${at}/tree/${encPath(where?.ref || "")}`], [t("Blame")]] });
  const blame = useApi<BlameGroup[]>(where && `/projects/${project.id}/repository/files/${enc(where.path)}/blame`, { ref: where?.ref });
  if (!where) return <Skeleton />;
  const { ref, path } = where;
  return (
    <>
      <div className="toolbar"><PathBar project={project} gitRef={ref} path={path} at={at} kind="blame" /><span className="push" /><Button to={`${at}/blob/${encPath(ref)}/${encPath(path)}`}>{t("Normal view")}</Button></div>
      <Loaded from={blame} lines={14}>{(groups) => <BlameTable groups={groups} path={path} at={at} />}</Loaded>
    </>
  );
}

interface BlameGroup {
  commit: Commit;
  lines: string[];
}

function BlameTable({ groups, path, at }: { groups: BlameGroup[]; path: string; at: string }) {
  const lines = useMemo(() => highlightLines(groups.flatMap((g) => g.lines).join("\n"), languageOf(path)), [groups, path]);
  let n = 0;
  return (
    <section className="file code blame">
      <table>
        <tbody>
          {groups.flatMap(({ commit, lines: own }, g) => own.map((_, i) => {
            const at0 = n++;
            return (
              <tr key={at0} className={i === 0 && g ? "blame-start" : ""}>
                {i === 0 && (
                  <td className="blame-commit" rowSpan={own.length}>
                    <div><CommitAvatar commit={commit} size={20} /><Link to={`${at}/commit/${commit.id}`} title={commit.title}>{commit.title || commit.message}</Link><span className="muted nowrap"><Time at={commit.committed_date || commit.authored_date} /></span></div>
                  </td>
                )}
                <td className="line-number">{at0 + 1}</td>
                <td dangerouslySetInnerHTML={{ __html: lines[at0] || "\n" }} />
              </tr>
            );
          }))}
        </tbody>
      </table>
    </section>
  );
}
