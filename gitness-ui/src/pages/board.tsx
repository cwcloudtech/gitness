import { useEffect, useMemo, useState } from "react";
import type { Dispatch, MouseEvent, SetStateAction } from "react";
import { FiMoreVertical, FiPlus, FiTrash2 } from "react-icons/fi";
import { Link, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER, REPORTER } from "../lib/access";
import { api, getPage } from "../lib/api";
import type { Problem } from "../lib/api";
import { day } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi, useQuery } from "../lib/useApi";
import type { Board as BoardData, BoardList, Issue, Label as LabelData, With } from "../types";
import { Empty, Label, Loaded, Members, PageHead } from "../ui/bits";
import { Action, Button, Dropdown, MenuItem, Modal, Select } from "../ui/controls";
import { Form } from "../ui/form";
import { Filters, filtersOf } from "../ui/items";
import { labelName } from "../ui/lists";
import type { Item } from "../ui/lists";
import { LabelPicker } from "../ui/pickers";
import { attempt } from "../ui/toast";
import { JsonFiles } from "../ui/json-files";
import type { ProjectPage } from "../routes";
import { IssuePanel } from "./issues";

type BoardIssue = With<Issue, { labels: Item["labels"] }>;
interface Column {
  id: number | "open" | "closed";
  title: string;
  state: string;
  label?: LabelData;
}
/** The issues of a list. */
interface Content {
  items: BoardIssue[];
  total?: number | null;
  next?: number | null;
  error?: Problem;
}
type Contents = Record<string, Content>;
type BoardFilters = Omit<ReturnType<typeof filtersOf>, "state" | "order_by" | "sort">;

const columnsOf = (lists: BoardList[]): Column[] => [
  { id: "open", title: t("Open"), state: "opened" },
  ...lists.filter((l) => l.label).sort((a, b) => a.position - b.position).map((l) => ({ id: l.id, title: l.label!.name, label: l.label!, state: "opened" })),
  { id: "closed", title: t("Closed"), state: "closed" },
];

/** What an issue has to change to go from a list to another. */
const moveTo = (from: Column, to: Column) => ({
  ...(from.label && to.id !== "closed" && { remove_labels: from.label.name }),
  ...(to.label && { add_labels: to.label.name }),
  ...(to.id === "closed" && { state_event: "close" }),
  ...(from.id === "closed" && { state_event: "reopen" }),
});

/** The total of a list after a move. It stays unknown on the huge lists. */
const plus = (total: number | null | undefined, n: number) => (total == null ? total : total + n);

/** The issues of each list: {id: {items, total, next, page}}. */
function useColumns(scope: string, columns: Column[], filters: BoardFilters): [Contents, Dispatch<SetStateAction<Contents>>, (c: Column, page?: number) => Promise<void>, (iid: number) => Promise<void>] {
  const [state, setState] = useState<Contents>({});
  const key = JSON.stringify([columns, filters]);
  const labels = columns.filter((c) => c.label).map((c) => c.label!.name);
  const read = (c: Column, page = 1) =>
    getPage<BoardIssue[]>(`${scope}/issues`, {
      with_labels_details: true,
      ...filters, state: c.state, page, per_page: 20,
      order_by: c.id === "closed" ? "updated_at" : "relative_position", sort: c.id === "closed" ? "desc" : "asc",
      labels: [filters.labels, c.label?.name].filter(Boolean).join(","),
      ...(c.id === "open" && labels.length && { not: { labels: labels.join(",") } }),
    });
  const load = async (c: Column, page = 1) => {
    const res = await attempt(() => read(c, page));
    if (res) setState((s) => ({ ...s, [c.id]: { items: page > 1 ? [...s[c.id].items, ...res.value.data] : res.value.data, total: res.value.page.total, next: res.value.page.next } }));
  };
  /** Puts an issue which changed where it goes now, and out of the lists where the filters don't keep it. */
  const refresh = async (iid: number) => {
    const res = await attempt(() => api.get<BoardIssue[]>(`${scope}/issues`, { with_labels_details: true, ...filters, state: "all", iids: [iid] }));
    if (!res) return;
    const x = res.value.find((one) => one.iid === iid);
    const names = x?.labels.map(labelName) || [];
    const wants = (c: Column) => !!x && x.state === c.state && (c.label ? names.includes(c.label.name) : c.id === "closed" || !names.some((n) => labels.includes(n)));
    setState((s) => Object.fromEntries(columns.filter((c) => s[c.id]).map((c) => {
      const old = s[c.id];
      const has = old.items.some((one) => one.iid === iid);
      return [c.id, !has ? old : wants(c) ? { ...old, items: old.items.map((one) => (one.iid === iid ? x! : one)) } : { ...old, items: old.items.filter((one) => one.iid !== iid), total: plus(old.total, -1) }];
    })));
    for (const c of columns) if (wants(c) && !state[c.id]?.items.some((one) => one.iid === iid)) load(c);
  };
  useEffect(() => {
    let left = false;
    setState({});
    for (const c of columns) read(c).then((res) => !left && setState((s) => ({ ...s, [c.id]: { items: res.data, total: res.page.total, next: res.page.next } })), (error) => !left && setState((s) => ({ ...s, [c.id]: { items: [], error } })));
    return () => void (left = true);
  }, [scope, key]);
  return [state, setState, load, refresh];
}

interface CardViewProps {
  issue: BoardIssue;
  at: string;
  columns: Column[];
  column: Column;
  can: boolean;
  /** The issue is in the panel. */
  shown: boolean;
  onShow: (issue: BoardIssue) => void;
  onMove: (issue: BoardIssue, from: Column, to: Column) => void;
  onDrag: (issue: BoardIssue) => void;
  onDrop: (before: BoardIssue) => void;
}
function CardView({ issue: x, at, columns, column, can, shown, onShow, onMove, onDrag, onDrop }: CardViewProps) {
  const [over, setOver] = useState(false);
  // Ctrl or cmd opens a tab, as everywhere. The panels of the buttons are out of the card, but their clicks come here.
  const show = (e: MouseEvent<HTMLElement>) => {
    const from = e.target as Element;
    const link = from.closest("a");
    if (e.defaultPrevented || e.button || e.ctrlKey || e.metaKey || e.shiftKey || from.closest("button, .panel, dialog") || (link && !link.matches(".board-card-title")) || window.getSelection()?.toString()) return;
    e.preventDefault();
    onShow(x);
  };
  return (
    <li className={`board-card${over ? " over" : ""}${shown ? " shown" : ""}`} onClick={show} draggable={can} onDragStart={(e) => { e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", x.title); onDrag(x); }}
      onDragOver={(e) => { e.preventDefault(); setOver(true); }} onDragLeave={() => setOver(false)} onDrop={(e) => { e.stopPropagation(); e.preventDefault(); setOver(false); onDrop(x); }}>
      <div className="board-card-head"><Link className="board-card-title" id={`card-${x.iid}`} to={`${at}/issues/${x.iid}`} draggable={false} onClick={show} aria-current={shown || undefined}>{x.title}</Link>
        {can && <Dropdown small kind="ghost" icon={FiMoreVertical} caret={false} align="right" title={t("Move {name}", { name: x.title })}>
          {columns.filter((c) => c.id !== column.id).map((c) => <MenuItem key={c.id} onClick={() => onMove(x, column, c)}>{t("Move to {name}", { name: c.title })}</MenuItem>)}
        </Dropdown>}
      </div>
      {x.labels.length > 0 && <div className="badges">{x.labels.filter((l) => labelName(l) !== column.label?.name).map((l) => <Label key={labelName(l)} label={l} />)}</div>}
      <div className="board-card-foot muted"><span>#{x.iid}</span>{x.due_date && <span>{day(x.due_date)}</span>}<span className="push" />{x.assignees?.length > 0 && <Members list={x.assignees} size={20} />}</div>
    </li>
  );
}

interface ColumnsProps {
  /** The page of the project. */
  page: ProjectPage;
  /** The number of the issue in the panel. */
  shown: number;
  onShow: (iid?: number) => void;
  board: BoardData;
  lists: BoardList[];
  can: boolean;
  /** Moving an issue changes its labels. */
  canMove: boolean;
  reload: () => void;
  filters: BoardFilters;
}
function Columns({ page, shown, onShow, board, lists, can, canMove, reload, filters }: ColumnsProps) {
  const { scope, at } = page;
  const columns = useMemo(() => columnsOf(lists), [lists]);
  const [state, setState, load, refresh] = useColumns(scope, columns, filters);
  const [drag, setDrag] = useState<{ issue: BoardIssue; from: Column } | null>(null);
  const [adding, setAdding] = useState<Column | null>(null);
  const [stamp, setStamp] = useState(0);
  const close = () => {
    onShow();
    document.getElementById(`card-${shown}`)?.focus();
  };

  const move = async (issue: BoardIssue, from: Column, to: Column, before?: BoardIssue) => {
    setDrag(null);
    if (from.id === to.id && !before) return;
    const old = state;
    const target = (state[to.id]?.items || []).filter((x) => x.id !== issue.id);
    const index = before ? target.findIndex((x) => x.id === before.id) : target.length;
    const labels = issue.labels.filter((l) => labelName(l) !== from.label?.name || to.id === "closed").concat(to.label || []);
    const moved = { ...issue, labels: from.id === to.id ? issue.labels : labels };
    setState((s) => {
      const next = { ...s, [from.id]: { ...s[from.id], items: s[from.id].items.filter((x) => x.id !== issue.id), total: plus(s[from.id].total, -1) } };
      next[to.id] = { ...next[to.id], items: target.toSpliced(index, 0, moved), total: plus(next[to.id]?.total, 1) };
      return next;
    });
    const res = await attempt(async () => {
      if (from.id !== to.id) await api.put(`${scope}/issues/${issue.iid}`, moveTo(from, to));
      if (to.id !== "closed" && target.length) await api.put(`${scope}/issues/${issue.iid}/reorder`, before ? { move_before_id: before.id, ...(index > 0 && { move_after_id: target[index - 1].id }) } : { move_after_id: target.at(-1)!.id });
    });
    if (!res) setState(old);
    else if (issue.iid === shown) setStamp((n) => n + 1);
  };
  return (
    <>
      <div className="board">
        {columns.map((c) => {
          const { items, total, next, error }: Partial<Content> = state[c.id] || {};
          return (
            <section key={c.id} className={`board-list${drag && drag.from.id !== c.id ? " target" : ""}`} aria-label={c.title} onDragOver={(e) => drag && e.preventDefault()} onDrop={(e) => { e.preventDefault(); if (drag) move(drag.issue, drag.from, c); }}>
              <header>{c.label ? <Label label={c.label} /> : <strong>{c.title}</strong>}<span className="muted">{total ?? ""}</span><span className="push" />
                {(c.label ? canMove : can) && c.id !== "closed" && <Button small kind="ghost" icon={FiPlus} title={t("New issue")} aria-label={t("New issue in {name}", { name: c.title })} onClick={() => setAdding(c)} />}
                {can && c.label && <Action small kind="ghost" icon={FiTrash2} title={t("Remove list")} aria-label={t("Remove list {name}", { name: c.title })} confirm={t("The list is removed from the board. Its issues stay as they are.")} confirmLabel={t("Remove list")} run={async () => { await api.del(`${scope}/boards/${board.id}/lists/${c.id}`); reload(); }} />}
              </header>
              <ul>
                {!items && <li className="skeleton"><span /><span /></li>}
                {error && <li className="muted pad">{t("This can't be shown")}</li>}
                {items?.map((x) => <CardView key={x.id} issue={x} at={at} column={c} columns={columns} can={canMove} shown={x.iid === shown} onShow={(one) => (one.iid === shown ? close() : onShow(one.iid))} onMove={move} onDrag={(issue) => setDrag({ issue, from: c })} onDrop={(before) => drag && drag.issue.id !== before.id && move(drag.issue, drag.from, c, before)} />)}
                {next && <li><Button small onClick={() => load(c, next)}>{t("Show more")}</Button></li>}
              </ul>
            </section>
          );
        })}
      </div>
      {adding && (
        <Modal title={t("New issue in {name}", { name: adding.title })} onClose={() => setAdding(null)}>
          <Form submit={t("Create issue")} onCancel={() => setAdding(null)} fields={[{ name: "title", label: t("Title"), required: true, autoFocus: true }]} onSubmit={async ({ title }) => { const { iid } = await api.post<Issue>(`${scope}/issues`, { title, labels: adding.label?.name }); await load(adding); setAdding(null); onShow(iid); }} />
        </Modal>
      )}
      {shown > 0 && <IssuePanel key={shown} {...page} iid={String(shown)} stamp={stamp} onChange={() => refresh(shown)} onClose={close} />}
    </>
  );
}

export function Board(page: ProjectPage) {
  const { project, scope, at, name, id, level } = page;
  usePage([t("Issue boards"), name], { crumbs: [[t("Issue boards")]] });
  const navigate = useNavigate();
  const [query, setQuery] = useQuery();
  const boards = useApi<BoardData[]>(`${scope}/boards`, { per_page: 100 });
  const [creating, setCreating] = useState(false);
  const can = level >= REPORTER && !project.archived;
  const board = boards.data?.find((b) => b.id === Number(id)) || boards.data?.[0];
  const { state, order_by, sort, ...filters } = filtersOf(query, "issues");
  const addList = async (label: Partial<LabelData>) => {
    if (await attempt(() => api.post(`${scope}/boards/${board!.id}/lists`, { label_id: label.id }))) boards.reload();
  };
  return (
    <>
      <PageHead title={board?.name || t("Issue boards")}>
        {boards.data && boards.data.length > 1 && <Select aria-label={t("Switch board")} value={board!.id} onChange={(id) => navigate(`${at}/boards/${id}`)} options={boards.data.map((b) => [b.id, b.name])} />}
        {can && board && <LabelPicker scope={scope} label={t("Add list")} align="right" value={board.lists.map((l) => l.label?.name)} onPick={(l) => !board.lists.some((x) => x.label?.id === l.id) && addList(l)} />}
        <JsonFiles path={`/v1${scope}/boards`} name="boards" some={!!boards.data?.length} title={t("Import boards")} wrong={t("This isn't an export of boards.")} onDone={level >= DEVELOPER && !project.archived ? () => boards.reload() : undefined}
          told={(r) => t("Boards added: {created}, replaced: {replaced}, labels created: {labels}, refused: {errors}", { created: r.created.length, replaced: r.replaced.length, labels: r.labels?.length ?? 0, errors: r.errors.length })} />
        {can && <Button onClick={() => setCreating(true)}>{t("New board")}</Button>}
      </PageHead>
      <Filters scope={scope} kind="issues" query={query} setQuery={setQuery} sortable={false} />
      <Loaded from={boards}>
        {() => (board ? <Columns key={board.id} page={page} shown={Number(query.get("show")) || 0} onShow={(iid) => setQuery({ show: iid }, { replace: false })} board={board} lists={board.lists} can={can} canMove={level >= DEVELOPER && !project.archived} reload={boards.reload} filters={filters} />
          : <Empty title={t("No board yet")} action={can && <Button kind="confirm" onClick={() => setCreating(true)}>{t("New board")}</Button>}>{t("A board shows the issues in lists, one per label: drag them from a step to the next.")}</Empty>)}
      </Loaded>
      {creating && <Modal title={t("New board")} onClose={() => setCreating(false)}><Form submit={t("Create board")} onCancel={() => setCreating(false)} fields={[{ name: "name", label: t("Name"), required: true, autoFocus: true }]} onSubmit={async (form) => { const b = await api.post<BoardData>(`${scope}/boards`, form); boards.reload(); setCreating(false); navigate(`${at}/boards/${b.id}`); }} /></Modal>}
    </>
  );
}
