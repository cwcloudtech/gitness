import { useEffect, useState } from "react";
import type { Commit, Project } from "../types";
import { getAll, getPage } from "./api";

export interface RefPath {
  ref: string;
  path: string;
}

/**
 * Splits "feature/x/src/main.go" into {ref: "feature/x", path: "src/main.go"}: the names of the branches
 * may have slashes. git forbids both "a" and "a/b" as branches, so a single one can match.
 */
export function useRefPath(project: Project, rest: string): RefPath | null {
  const guess = quick(project, rest);
  const [found, setFound] = useState<{ rest?: string; value?: RefPath }>({});
  const pending = guess === null;
  useEffect(() => {
    if (!pending) return undefined;
    let left = false;
    slow(project, rest).then((value) => !left && setFound({ rest, value }));
    return () => void (left = true);
  }, [pending, project, rest]);
  return guess || (found.rest === rest && found.value) || null;
}

const split = (rest: string, ref: string): RefPath => ({ ref, path: rest.slice(ref.length + 1) });
const starts = (rest: string, ref: string) => rest === ref || rest.startsWith(`${ref}/`);

const quick = ({ default_branch }: Project, rest: string) => {
  const first = rest.split("/")[0];
  if (!rest) return { ref: default_branch || "HEAD", path: "" };
  if (default_branch && starts(rest, default_branch)) return split(rest, default_branch);
  if (/^[0-9a-f]{40}$/.test(first) || first === "HEAD" || first === rest) return split(rest, first);
  return null;
};

const slow = async (project: Project, rest: string) => {
  const first = rest.split("/")[0];
  for (const kind of ["branches", "tags"]) {
    const list = await getAll<{ name: string }>(`/projects/${project.id}/repository/${kind}`, { search: `^${first}` }, 5).catch(() => []);
    const names = list.map((x) => x.name).filter((name) => starts(rest, name)).sort((a, b) => b.length - a.length);
    if (names[0]) return split(rest, names[0]);
  }
  return split(rest, first);
};

/** The last commit of each entry of a directory: {path: commit}, filled a few at a time. */
export function useLastCommits(project: Project, ref: string, entries?: { path: string }[]) {
  const [commits, setCommits] = useState<Record<string, Commit>>({});
  useEffect(() => {
    if (!entries) return undefined;
    const abort = new AbortController();
    const queue = entries.slice(0, 60).map((e) => e.path);
    setCommits({});
    const work = async () => {
      for (let path = queue.shift(); path && !abort.signal.aborted; path = queue.shift()) {
        const target = path;
        try {
          const { data } = await getPage<Commit[]>(`/projects/${project.id}/repository/commits`, { ref_name: ref, path, per_page: 1 }, { signal: abort.signal });
          setCommits((c) => ({ ...c, [target]: data[0] }));
        } catch {
          return;
        }
      }
    };
    for (let i = 0; i < 4; i++) work();
    return () => abort.abort();
  }, [project.id, ref, entries]);
  return commits;
}
