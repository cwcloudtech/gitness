import { t } from "../i18n";
import type { Epic } from "../types";
import { day, localPath } from "./format";

export interface EpicNode {
  epic: Epic;
  children: EpicNode[];
}

/** The epics under their parent. The one whose parent isn't in the list comes first. */
export const treeOf = (epics: Epic[]): EpicNode[] => {
  const nodes = new Map(epics.map((epic): [number, EpicNode] => [epic.id, { epic, children: [] }]));
  const top: EpicNode[] = [];
  for (const n of nodes.values()) (nodes.get(n.epic.parent_id || 0)?.children || top).push(n);
  const first = (n: EpicNode) => n.epic.start_date || n.epic.due_date || "9999";
  const sort = (list: EpicNode[]) => list.sort((a, b) => first(a).localeCompare(first(b)) || a.epic.id - b.epic.id).forEach((n) => sort(n.children));
  sort(top);
  return top;
};

/** How many of the epics and the issues below an epic are closed. */
export const progressOf = ({ descendant_counts: n }: Epic) => {
  const done = n.closed_epics + n.closed_issues;
  const total = done + n.opened_epics + n.opened_issues;
  return { done, total, pct: total ? Math.round((done * 100) / total) : 0 };
};

export const whenOf = (e: Pick<Epic, "start_date" | "due_date">) => {
  if (e.start_date && e.due_date) return `${day(e.start_date)} – ${day(e.due_date)}`;
  if (e.start_date) return t("From {date}", { date: day(e.start_date) });
  return e.due_date ? t("Until {date}", { date: day(e.due_date) }) : "";
};

export const epicPath = (e: Pick<Epic, "web_url">) => localPath(e.web_url);
