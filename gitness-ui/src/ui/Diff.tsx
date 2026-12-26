import { Fragment, memo, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";
import { FiArrowDown, FiArrowUp, FiChevronDown, FiChevronRight, FiMaximize2, FiMessageSquare } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { api, enc } from "../lib/api";
import { countDiff, parseDiff, opening, sideBySide, STEP, unfold } from "../lib/diff";
import type { DiffLine, Opened } from "../lib/diff";
import { encPath } from "../lib/format";
import { highlight, languageOf } from "../lib/highlight";
import { stored } from "../lib/store";
import type { Diff, With } from "../types";
import { Badge, Empty } from "./bits";
import { CopyButton } from "./controls";
import { FileIcon } from "./FileIcon";
import { attempt } from "./toast";

/** A changed file, as the API gives it. */
export type FileDiff = With<Diff, { collapsed?: boolean }>;
export interface DiffsProps {
  files: FileDiff[];
  at: string;
  scope?: string;
  sha?: string | null;
  onComment?: (file: FileDiff, line: DiffLine) => void;
  below?: (file: FileDiff, line: DiffLine) => ReactNode;
  pins?: (file: FileDiff) => number[];
  extra?: (file: FileDiff) => ReactNode;
}
type OnLine = (line: DiffLine) => void;
type OnMore = (gap: number, start: number, end: number) => void;

const view = stored("diff.view", "inline");
const sign: Record<string, string | undefined> = { add: "+", del: "-" };
const Line = memo(({ text, language }: { text: string; language: string | null }) => <span dangerouslySetInnerHTML={{ __html: text.length < 2000 ? highlight(text, language) || "\n" : text.replace(/&/g, "&amp;").replace(/</g, "&lt;") }} />);

/** The key of a line, shared by the diff and the discussions put on it. */
export const lineKey = (o?: number | null, n?: number | null) => `${o || ""}_${n || ""}`;

const Num = ({ n, line, onComment }: { n?: number; line?: DiffLine | null; onComment?: OnLine | null }) => (
  <td className={`line-number ${line?.kind || "none"}`}>
    {onComment && line && line.kind !== "hunk" && line.kind !== "note" && <button type="button" className="comment-here" onClick={() => onComment(line)} title={t("Comment on this line")} aria-label={t("Comment on line {n}", { n: (line.new ?? line.old)! })}><FiMessageSquare /></button>}
    {n}
  </td>
);

/** Shows more of the lines around a hunk. */
const More = ({ row, onMore }: { row: DiffLine; onMore?: OnMore | null }) => {
  const { gap, hidden } = row;
  if (!onMore || gap === undefined || hidden === undefined || hidden === 0) return null;
  const button = (Icon: IconType, label: string, start: number, end: number) => <button type="button" className="icon-btn" title={label} aria-label={label} onClick={() => onMore(gap, start, end)}><Icon /></button>;
  if (hidden <= STEP) return button(FiMaximize2, tn(hidden, "Show {n} hidden line", "Show the {n} hidden lines"), hidden, 0);
  return <>{gap > 0 && button(FiArrowDown, t("Show the next lines"), STEP, 0)}{!row.last && button(FiArrowUp, t("Show the previous lines"), 0, STEP)}</>;
};

/** The lines of a file. `below(line)` gives what goes under a line: the discussions, the form. */
interface LinesProps {
  lines: DiffLine[];
  language: string | null;
  onComment?: OnLine;
  below?: (line: DiffLine) => ReactNode;
  onMore?: OnMore | null;
}
function Lines({ lines, language, onComment, below, onMore }: LinesProps) {
  const mode = view.use();
  const under = (line: DiffLine | undefined, cols: number) => {
    const inside = line && below?.(line);
    return inside ? <tr className="diff-notes"><td colSpan={cols}>{inside}</td></tr> : null;
  };
  if (mode === "inline")
    return (
      <table className="diff inline">
        <tbody>
          {lines.map((l, i) => (
            <Fragment key={i}>
              {l.kind === "hunk" || l.kind === "note" ? <tr className={l.kind}><td colSpan={2} className="line-number"><More row={l} onMore={onMore} /></td><td>{l.text}</td></tr> : (
                <tr className={l.kind}><Num n={l.old} line={l} onComment={onComment} /><Num n={l.new} line={null} /><td data-sign={sign[l.kind] || " "}><Line text={l.text} language={language} /></td></tr>
              )}
              {under(l, 3)}
            </Fragment>
          ))}
        </tbody>
      </table>
    );
  return (
    <table className="diff split">
      <colgroup><col className="num" /><col /><col className="num" /><col /></colgroup>
      <tbody>
        {sideBySide(lines).map(([a, b], i) => (
          <Fragment key={i}>
            {a && (a.kind === "hunk" || a.kind === "note") ? <tr className={a.kind}><td className="line-number"><More row={a} onMore={onMore} /></td><td colSpan={3}>{a.text}</td></tr> : (
              <tr>
                {([[a, a?.old], [b, b?.new]] as const).map(([l, n], side) => (
                  <Fragment key={side}>
                    <Num n={n} line={l} onComment={l && (l.kind !== "same" || side === 1) ? onComment : null} />
                    <td className={l?.kind || "none"} data-sign={(l && sign[l.kind]) || " "}>{l && <Line text={l.text} language={language} />}</td>
                  </Fragment>
                ))}
              </tr>
            )}
            {under(a, 4)}{b !== a && under(b, 4)}
          </Fragment>
        ))}
      </tbody>
    </table>
  );
}

interface DiffFileProps extends Omit<DiffsProps, "files" | "extra"> {
  file: FileDiff;
  id: string;
  open: boolean;
  extra?: ReactNode;
}
const DiffFile = memo(function DiffFile({ file, id, at, scope, sha, onComment, below, pins, open: start, extra }: DiffFileProps) {
  const parsed = useMemo(() => parseDiff(file.diff), [file.diff]);
  const [content, setContent] = useState<string[] | null>(null);
  const [shown, setShown] = useState<Opened>({});
  const canUnfold = !!sha && !!scope && parsed.length > 0 && !file.new_file && !file.deleted_file;
  const lines = useMemo(() => (canUnfold ? unfold(parsed, content, shown) : parsed), [canUnfold, parsed, content, shown]);
  const readFile = async () => {
    const read = (await api.text(`${scope}/repository/files/${enc(file.new_path)}/raw`, { ref: sha })).split("\n");
    if (read.at(-1) === "") read.pop();
    setContent(read);
  };
  // The discussions on lines which the diff leaves out.
  const pinned = pins?.(file).join();
  useEffect(() => {
    const wanted = canUnfold && pinned ? opening(parsed, pinned.split(",").map(Number)) : {};
    if (!Object.keys(wanted).length) return;
    readFile().then(() => setShown((old) => ({ ...wanted, ...old })), () => {}); // They're in the overview too.
  }, [canUnfold, pinned, parsed]);
  const more = async (gap: number, start: number, end: number) => {
    if (!content && !(await attempt(readFile))) return;
    setShown((old) => ({ ...old, [gap]: [(old[gap]?.[0] || 0) + start, (old[gap]?.[1] || 0) + end] }));
  };
  const big = parsed.length > 1500;
  const [open, setOpen] = useState(start && !big);
  const { add, del } = useMemo(() => countDiff(file.diff), [file.diff]);
  const language = languageOf(file.new_path);
  return (
    <section className="file diff-file" id={id}>
      <header>
        <button type="button" className="icon-btn" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={open ? t("Collapse") : t("Expand")}>{open ? <FiChevronDown /> : <FiChevronRight className="flip" />}</button>
        <FileIcon path={file.new_path} />
        <strong className="mono ellipsis">{file.renamed_file && file.old_path !== file.new_path ? `${file.old_path} → ${file.new_path}` : file.new_path}</strong>
        <CopyButton text={file.new_path} title={t("Copy file path")} />
        {file.new_file && <Badge kind="success">{t("new")}</Badge>}{file.deleted_file && <Badge kind="danger">{t("deleted")}</Badge>}
        {file.a_mode !== file.b_mode && !file.new_file && !file.deleted_file && <span className="muted mono desktop-only">{file.a_mode} → {file.b_mode}</span>}
        <span className="push" />
        <span className="diff-count"><b className="plus">+{add}</b> <b className="minus">−{del}</b></span>
        {sha && !file.deleted_file && <Link className="desktop-only" to={`${at}/blob/${sha}/${encPath(file.new_path)}`}>{t("View file")}</Link>}
      </header>
      {extra}
      {open && (file.too_large || file.collapsed && !file.diff ? <p className="muted pad">{t("This diff is too large to be shown.")}</p>
        : lines.length ? <div className="diff-scroll"><Lines lines={lines} language={language} onMore={canUnfold ? more : null} onComment={onComment && ((l) => onComment(file, l))} below={below && ((l) => below(file, l))} /></div>
        : <p className="muted pad">{file.renamed_file ? t("File renamed without changes.") : t("No text to compare: an empty or a binary file, or a change of its mode.")}</p>)}
      {!open && big && <p className="muted pad">{t("{n} lines", { n: parsed.length })} · <button type="button" className="link" onClick={() => setOpen(true)}>{t("Show the diff")}</button></p>}
    </section>
  );
});

/**
 * With `scope` and `sha`, the version of the new files, the lines around the changes can be shown, and
 * those which `pins(file)` gives are from the start.
 */
export default function Diffs({ files, at, scope, sha, onComment, below, pins, extra }: DiffsProps) {
  const mode = view.use();
  const [shown, setShown] = useState(50);
  const total = useMemo(() => files.reduce((sum, f) => {
    const { add, del } = countDiff(f.diff);
    return { add: sum.add + add, del: sum.del + del };
  }, { add: 0, del: 0 }), [files]);
  if (!files.length) return <Empty title={t("There are no changes")} />;
  return (
    <div className="diffs">
      <div className="toolbar">
        <details className="diff-files">
          <summary>{tn(files.length, "{n} changed file", "{n} changed files")} <b className="plus">+{total.add}</b> <b className="minus">−{total.del}</b></summary>
          <ul>{files.map((f, i) => <li key={i}><FileIcon path={f.new_path} /> <a href={`#diff-${i}`} className="mono" onClick={() => i >= shown && setShown(files.length)}>{f.new_path}</a></li>)}</ul>
        </details>
        <span className="push" />
        <div className="segmented" role="group" aria-label={t("Diff view")}>
          {[["inline", t("Inline")], ["split", t("Side-by-side")]].map(([k, label]) => <button key={k} type="button" aria-pressed={mode === k} onClick={() => view.set(k)}>{label}</button>)}
        </div>
      </div>
      {files.slice(0, shown).map((f, i) => <DiffFile key={`${f.old_path}:${f.new_path}`} id={`diff-${i}`} file={f} at={at} scope={scope} sha={sha} onComment={onComment} below={below} pins={pins} open extra={extra?.(f)} />)}
      {files.length > shown && <button type="button" className="btn btn-default" onClick={() => setShown(shown + 50)}><span>{t("Show more")}</span></button>}
    </div>
  );
}
