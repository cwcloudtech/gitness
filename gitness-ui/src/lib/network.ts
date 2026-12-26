import type { NetworkCommit } from "../types";

export interface Row {
  commit: NetworkCommit;
  lane: number;
}
export interface Link {
  from: number;
  to: number | null;
  lane: number;
  start: number;
  end: number;
}

/**
 * Places the commits of a repository in lanes, the latest first and each one before its parents.
 * Gives {rows: [{commit, lane}], links: [{from, to, lane, start, end}], lanes}: a link goes from the row `from`, on the
 * lane `start`, to the row of the parent `to`, on the lane `end`, and follows the lane `lane` in between. `to` is null
 * for a parent which isn't loaded. `main` is the commit whose history keeps the first lane.
 */
export const place = (commits: NetworkCommit[], main?: string | null) => {
  const waiting: (string | null)[] = main ? [main] : []; // the commit each lane goes to, null for a free one
  const open = new Map<string, Link[]>(); // the links to each commit not met yet
  const rows: Row[] = [];
  const links: Link[] = [];
  let lanes = 1;
  const free = () => {
    const i = waiting.indexOf(null);
    return i < 0 ? waiting.length : i;
  };
  commits.forEach((commit, row) => {
    const found = waiting.indexOf(commit.id);
    const lane = found < 0 ? free() : found;
    waiting.forEach((id, i) => {
      if (id === commit.id) waiting[i] = null;
    });
    for (const link of open.get(commit.id) || []) Object.assign(link, { to: row, end: lane });
    open.delete(commit.id);
    commit.parent_ids.forEach((parent, i) => {
      let by = i ? waiting.indexOf(parent) : lane;
      if (by < 0) by = free();
      waiting[by] = parent;
      const link: Link = { from: row, to: null, lane: by, start: lane, end: by };
      links.push(link);
      if (!open.has(parent)) open.set(parent, []);
      open.get(parent)!.push(link);
    });
    if (!commit.parent_ids.length) waiting[lane] = null;
    lanes = Math.max(lanes, lane + 1, waiting.length);
    rows.push({ commit, lane });
  });
  return { rows, links, lanes };
};
