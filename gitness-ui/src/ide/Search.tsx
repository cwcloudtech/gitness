import { useEffect, useRef, useState } from "react";
import { VscCaseSensitive, VscChevronDown, VscChevronRight, VscWholeWord } from "react-icons/vsc";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import type { CodeMatch } from "../types";
import { Failure, Skeleton } from "../ui/bits";
import type { Problem } from "../lib/api";
import { FileIcon } from "../ui/FileIcon";
import { useDebounced } from "../ui/pickers";
import { dirOf, nameOf } from "./workspace";
import type { Workspace } from "./workspace";

export interface Query {
  text: string;
  match: boolean;
  word: boolean;
}
const MOST = 2000;

const pattern = ({ text, match, word }: Query) => {
  const plain = text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return new RegExp(word ? `(?<!\\w)${plain}(?!\\w)` : plain, match ? "" : "i");
};

/** What is found in the branch and in the changes which aren't committed. */
const look = async (ws: Workspace, query: Query, signal: AbortSignal) => {
  const re = pattern(query);
  const changes = ws.changes();
  // The branch has the former text and the former name of what is changed.
  const old = new Set(changes.map((x) => x.from));
  const found = ws.head ? await api.get<CodeMatch[]>(`/v1/projects/${ws.project.id}/code-search`, { search: query.text, ref: ws.head, match_case: query.match, whole_word: query.word }, { signal }) : [];
  const names = new Map(changes.filter((x) => x.state === "R" && !x.doc!.changed).map((x) => [x.from, x.path]));
  const files = new Map<string, CodeMatch[]>();
  const add = (m: CodeMatch) => files.set(m.path, [...(files.get(m.path) || []), m]);
  for (const m of found) {
    const moved = names.get(m.path);
    if (moved) add({ ...m, path: moved });
    else if (!old.has(m.path)) add(m);
  }
  for (const { path, doc } of changes) {
    if (!doc?.model || !doc.changed) continue;
    doc.model.getLinesContent().forEach((line, i) => {
      const at = line.search(re);
      if (at >= 0) add({ path, line: i + 1, text: line.slice(Math.max(0, at - 60), at + 180).trim() });
    });
  }
  return { re, full: found.length >= MOST, files: [...files].sort(([a], [b]) => a.localeCompare(b)) };
};

const Line = ({ text, re }: { text: string; re: RegExp }) => {
  const m = re.exec(text);
  if (!m) return <>{text}</>;
  // The beginning of a long line is hidden before what was found.
  const from = m.index > 24 ? m.index - 16 : 0;
  return <>{from > 0 && "…"}{text.slice(from, m.index)}<mark>{m[0]}</mark>{text.slice(m.index + m[0].length)}</>;
};

export function Search({ ws, query, setQuery, onOpen }: { ws: Workspace; query: Query; setQuery: (q: Query) => void; onOpen: (path: string, line: number, re: RegExp) => void }) {
  const input = useRef<HTMLInputElement>(null);
  const slow = useDebounced(query, 350);
  const [state, setState] = useState<{ busy?: boolean; error?: Problem; found?: Awaited<ReturnType<typeof look>> }>({});
  const [folded, setFolded] = useState<Set<string>>(new Set());
  const { head } = ws;
  useEffect(() => {
    if (slow.text.trim().length < 2) return setState({});
    const abort = new AbortController();
    setState((s) => ({ ...s, busy: true }));
    look(ws, slow, abort.signal).then((found) => !abort.signal.aborted && setState({ found }), (error) => !abort.signal.aborted && setState({ error }));
    return () => abort.abort();
  }, [slow, ws, head]);
  const { found, busy, error } = state;
  const lines = found?.files.reduce((n, [, l]) => n + l.length, 0) || 0;
  const flip = (path: string) => setFolded((s) => {
    const next = new Set(s);
    if (!next.delete(path)) next.add(path);
    return next;
  });
  return (
    <>
      <header><h2 className="grow">{t("Search")}</h2></header>
      <div className="ide-find">
        <input ref={input} id="ide-search" value={query.text} placeholder={t("Search in the files")} aria-label={t("Search in the files")} spellCheck={false} autoComplete="off" onChange={(e) => setQuery({ ...query, text: e.target.value })} />
        <button type="button" className="icon-btn" aria-pressed={query.match} title={t("Match case")} aria-label={t("Match case")} onClick={() => setQuery({ ...query, match: !query.match })}><VscCaseSensitive /></button>
        <button type="button" className="icon-btn" aria-pressed={query.word} title={t("Whole words")} aria-label={t("Whole words")} onClick={() => setQuery({ ...query, word: !query.word })}><VscWholeWord /></button>
      </div>
      <p className="ide-note" role="status">
        {found && !busy && (lines ? `${tn(lines, "{n} line", "{n} lines")}, ${tn(found.files.length, "{n} file", "{n} files")}` : t("Nothing found"))}
        {found?.full && ` ${t("There are more: make the search more precise.")}`}
        {!found && !busy && query.text.trim().length < 2 && t("Two characters at least. What you haven't committed yet is searched too.")}
      </p>
      {error ? <Failure error={error} /> : busy && !found ? <Skeleton lines={5} /> : (
        <div className="ide-found">
          {found?.files.map(([path, list]) => (
            <section key={path}>
              <button type="button" className="ide-row" title={path} aria-expanded={!folded.has(path)} onClick={() => flip(path)}>
                <span className="ide-fold">{folded.has(path) ? <VscChevronRight aria-hidden /> : <VscChevronDown aria-hidden />}</span><FileIcon path={path} /><span>{nameOf(path)}</span><small className="ellipsis grow">{dirOf(path)}</small><span className="count">{list.length}</span>
              </button>
              {!folded.has(path) && list.map((m) => <button type="button" className="ide-row ide-line" key={m.line} title={`${path}:${m.line}`} onClick={() => onOpen(path, m.line, found.re)}><span className="ellipsis"><Line text={m.text} re={found.re} /></span></button>)}
            </section>
          ))}
        </div>
      )}
    </>
  );
}
