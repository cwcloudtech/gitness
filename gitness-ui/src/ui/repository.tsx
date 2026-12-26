import { useMemo, useState } from "react";
import { FiFolder } from "react-icons/fi";
import { Link } from "react-router-dom";
import { locale, t } from "../i18n";
import { api, enc } from "../lib/api";
import type { PageInfo } from "../lib/api";
import { decodeText, encPath } from "../lib/format";
import { useLastCommits } from "../lib/refs";
import { useApi } from "../lib/useApi";
import type { Commit, Project, RepositoryFile, Someone, TreeEntry } from "../types";
import { Avatar, Empty, Loaded, Pager, Time } from "./bits";
import { CiIcon } from "./ci";
import { Button, CopyButton } from "./controls";
import { FileIcon } from "./FileIcon";
import { Markdown } from "./Markdown";

/** Who made a commit: `author` is their account, when they have one. */
export interface Authored {
  author?: (Someone & { username: string }) | null;
  author_name: string;
}
/** A commit, as far as a list needs. */
export type ListedCommit = Pick<Commit, "id" | "short_id" | "title" | "committed_date"> & Authored;
/** A directory, or a file, at a branch, a tag or a commit. */
interface PlaceProps {
  project: Project;
  gitRef: string;
  path: string;
  /** The address of the project. */
  at: string;
}

/** The picture of the author of a commit: the one of their account, whichever of its addresses they used. */
export const CommitAvatar = ({ commit, size }: { commit: Authored; size?: number }) => <Avatar of={commit.author || { name: commit.author_name }} size={size} />;

/** The name of the author of a commit, with a link to their account. */
export const CommitName = ({ commit }: { commit: Authored }) => (commit.author ? <Link to={`/${commit.author.username}`} title={`@${commit.author.username}`}>{commit.author_name}</Link> : commit.author_name);

export const CommitAuthor = ({ commit }: { commit: Authored }) => <span className="user-link"><CommitAvatar commit={commit} size={24} /> <strong><CommitName commit={commit} /></strong></span>;

export function LastCommit({ project, gitRef, path, at }: Omit<PlaceProps, "path"> & { path?: string }) {
  const list = useApi<Commit[]>(`/projects/${project.id}/repository/commits`, { ref_name: gitRef, path, per_page: 1 });
  const commit = list.data?.[0];
  const full = useApi<Commit>(commit && `/projects/${project.id}/repository/commits/${commit.id}`).data;
  if (!commit) return list.loading ? <div className="last-commit skeleton-line" /> : null;
  return (
    <div className="last-commit">
      <CommitAvatar commit={commit} size={32} />
      <div className="grow"><Link to={`${at}/commit/${commit.id}`}><strong>{commit.title}</strong></Link><p className="muted"><CommitName commit={commit} /> · <Time at={commit.committed_date} /></p></div>
      {full?.last_pipeline && <CiIcon status={full.last_pipeline.status} to={`${at}/pipelines/${full.last_pipeline.id}`} />}
      <span className="sha desktop-only"><Link className="mono" to={`${at}/commit/${commit.id}`}>{commit.short_id}</Link><CopyButton text={commit.id} title={t("Copy commit SHA")} /></span>
    </div>
  );
}

/** The next pages of a directory. */
interface More {
  rows: TreeEntry[];
  next?: number | null;
}

export function FileTable({ project, gitRef, path, at }: PlaceProps) {
  const [more, setMore] = useState<More & { key: string }>({ key: "", rows: [], next: null });
  const key = `${gitRef}:${path}`;
  const list = useApi<TreeEntry[]>(`/projects/${project.id}/repository/tree`, { ref: gitRef, path, per_page: 100 });
  const extra: More = more.key === key ? more : { rows: [], next: list.page?.next };
  const entries = useMemo(() => list.data && [...list.data, ...extra.rows], [list.data, extra.rows]);
  const commits = useLastCommits(project, gitRef, list.data);
  const load = async () => {
    const rows = await api.get<TreeEntry[]>(`/projects/${project.id}/repository/tree`, { ref: gitRef, path, per_page: 100, page: extra.next });
    setMore({ key, rows: [...extra.rows, ...rows], next: rows.length === 100 ? extra.next! + 1 : null });
  };
  const url = (e: TreeEntry) => `${at}/${e.type}/${encPath(gitRef)}/${encPath(e.path)}`;
  return (
    <Loaded from={list} empty={<Empty title={t("This directory is empty")} />}>
      {() => (
        <div className="file-table">
          <table>
            <thead><tr><th>{t("Name")}</th><th className="desktop-only">{t("Last commit")}</th><th>{t("Last update")}</th></tr></thead>
            <tbody>
              {path && <tr><td colSpan={3}><Link to={`${at}/tree/${encPath([gitRef, ...path.split("/").slice(0, -1)].join("/"))}`} aria-label={t("Parent directory")}>..</Link></td></tr>}
              {entries!.map((e) => {
                const commit = commits[e.path];
                return (
                  <tr key={e.path}>
                    <td className={`file-name ${e.type}`}><FileIcon path={e.path} type={e.type} mode={e.mode} /> {e.type === "commit" ? <span>{e.name} @ <span className="mono">{e.id.slice(0, 8)}</span></span> : <Link to={url(e)}>{e.name}</Link>}</td>
                    <td className="desktop-only file-commit">{commit && <Link to={`${at}/commit/${commit.id}`}>{commit.title}</Link>}</td>
                    <td className="muted nowrap">{commit && <Time at={commit.committed_date} />}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {extra.next && <div className="pad"><Button small onClick={load}>{t("Show more")}</Button></div>}
        </div>
      )}
    </Loaded>
  );
}

/** The README of a directory, when it has one. */
export function Readme({ project, gitRef, path }: Omit<PlaceProps, "at">) {
  const tree = useApi<TreeEntry[]>(`/projects/${project.id}/repository/tree`, { ref: gitRef, path, per_page: 100 });
  const names = (tree.data || []).filter((e) => e.type === "blob" && /^readme(\.|$)/i.test(e.name));
  const entry = names.find((e) => /\.(md|markdown)$/i.test(e.name)) || names[0];
  const file = useApi<RepositoryFile>(entry && `/projects/${project.id}/repository/files/${enc(entry.path)}`, { ref: gitRef });
  if (!entry || !file.data) return null;
  const text = decodeText(file.data.content);
  return (
    <section className="file">
      <header><FileIcon path={entry.name} /> <strong>{entry.name}</strong></header>
      <div className="file-body">{/\.(md|markdown)$/i.test(entry.name) ? <Markdown text={text} context={{ project: project.path_with_namespace, projectId: project.id, ref: gitRef, dir: path }} /> : <pre>{text}</pre>}</div>
    </section>
  );
}

/** Commits, grouped by day. */
export function CommitList({ commits, at, page }: { commits: ListedCommit[]; at: string; page?: PageInfo | null }) {
  const days = Object.groupBy ? Object.groupBy(commits, (c) => c.committed_date.slice(0, 10)) : { "": commits };
  return (
    <>
      {Object.entries(days).map(([date, list]) => (
        <section key={date} className="commit-day">
          {date && <h2>{new Date(`${date}T00:00`).toLocaleDateString(locale, { dateStyle: "long" })}</h2>}
          <ul className="rows">
            {list!.map((c) => (
              <li className="row" key={c.id}>
                <CommitAvatar commit={c} size={32} />
                <div className="grow"><div className="row-title"><Link to={`${at}/commit/${c.id}`}>{c.title}</Link></div><div className="muted"><CommitName commit={c} /> · <Time at={c.committed_date} /></div></div>
                <span className="sha"><Link className="mono" to={`${at}/commit/${c.id}`}>{c.short_id}</Link><CopyButton className="desktop-only" text={c.id} title={t("Copy commit SHA")} /><Button className="desktop-only" small icon={FiFolder} kind="ghost" to={`${at}/tree/${c.id}`} title={t("Browse files")} aria-label={t("Browse files")} /></span>
              </li>
            ))}
          </ul>
        </section>
      ))}
      <Pager page={page} />
    </>
  );
}
