import { lazy, memo, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ComponentType, KeyboardEvent, MouseEvent, ReactNode, WheelEvent } from "react";
import { t } from "../../i18n";
import { partClass } from "../../lib/ansi";
import type { LogLine } from "../../lib/ansi";
import { Button, Modal } from "../../ui/controls";
import type { Block, Console, Prompt as PromptOf } from "./console";
import { partsOf } from "./grid";
import type { Row } from "./grid";
import "../ide.css";

const CodeEditor = lazy(() => import("../../ui/CodeEditor"));

/** Shows a file with the colors of its language. */
type CodeView = ComponentType<{ path: string; code: string }>;

const LINK = /(https?:\/\/[^\s"'<>]+[^\s"'<>.,;:)])/;
const linked = (text: string): ReactNode => (text.includes("://") ? text.split(LINK).map((x, i) => (i % 2 ? <a key={i} href={x} target="_blank" rel="noopener noreferrer">{x}</a> : x)) : text);

const Text = ({ lines }: { lines: LogLine[] }) => (
  <>
    {lines.map((line, n) => (n === lines.length - 1 && !line.parts.length ? null : (
      <div key={n}>{line.parts.length ? line.parts.map(({ text, style }, i) => {
        const name = partClass(style);
        return name || style.fgRgb || style.bgRgb ? <span key={i} className={name} style={{ color: style.fgRgb || undefined, background: style.bgRgb || undefined }}>{linked(text)}</span> : <span key={i}>{linked(text)}</span>;
      }) : "\n"}</div>
    )))}
  </>
);

/** What is typed, with its colors: a known command, the options, the quotes. */
const typed = (line: string, shell: Console) => {
  let first = true;
  return line.split(/("(?:[^"\\]|\\.)*"?|'[^']*'?|&&|\|\||[|;<>]+|\s+)/).filter(Boolean).map((x, i) => {
    if (/^\s+$/.test(x)) return x;
    const kind = /^["']/.test(x) ? "fg-3" : /^[|;&]/.test(x) ? "fg-5" : /^[<>]/.test(x) ? "fg-5" : first ? (shell.knows(x) ? "fg-2" : "fg-1") : x.startsWith("-") ? "fg-6" : "";
    first = /^(\||;|&&)/.test(x);
    return <span key={i} className={kind}>{x}</span>;
  });
};

const Prompt = ({ of }: { of: PromptOf }) => (
  <span className="ide-prompt"><b className="fg-2">{of.user}</b>{of.branch && <> on <b className="fg-5">{of.branch}</b></>}{of.dirty && <b className="fg-1"> *</b>} <b className="fg-4">{of.dir}</b> $ </span>
);

const Past = memo(({ block, shell, code: Code }: { block: Block; version: number; shell: Console; code?: CodeView }) => (
  <div>
    {block.prompt && <div className="ide-line"><Prompt of={block.prompt} /><span>{typed(block.line!, shell)}</span></div>}
    {block.parts.map((x, i) => ("log" in x ? <Text key={i} lines={x.log.lines} /> : Code && <Code key={i} {...x} />))}
    {block.note && <div className="dim">{block.note}</div>}
  </div>
));

const GridRow = memo(({ row }: { row: Row; version: number }) => (
  <div>
    {partsOf(row).map(({ text, style, width }, i) => (
      <span key={i} className={`${partClass(style)}${style.reverse ? " rev" : ""}` || undefined} style={{ color: style.fgRgb || undefined, background: style.bgRgb || undefined, ...(width && { display: "inline-block", width: `${width}ch` }) }}>{linked(text)}</span>
    ))}
  </div>
));

/** A text that a program asks to change. Closed without saving, what was typed goes back to the program all the same. */
function Editing({ name, text, done }: NonNullable<Console["editing"]>) {
  const [value, setValue] = useState(text);
  const save = () => done(value, true);
  const keys = (e: KeyboardEvent) => {
    if (!(e.ctrlKey || e.metaKey) || e.key.toLowerCase() !== "s") return;
    e.preventDefault();
    save();
  };
  return (
    <Modal wide stay title={name} onClose={() => done(value, false)} footer={<><Button onClick={() => done(value, false)}>{t("Cancel")}</Button><Button kind="confirm" onClick={save}>{t("Save changes")}</Button></>}>
      <div onKeyDown={keys}><Suspense fallback={null}><CodeEditor path={name} value={value} onChange={setValue} label={name} focus /></Suspense></div>
    </Modal>
  );
}

/** The height of a row on the whole screen, in pixels: the lines of the frames touch. ide.css has it too. */
const ROW = 15;
const KEYS = /^(Escape|Enter|Tab|Backspace|Delete|Insert|Arrow\w+|Home|End|Page\w+|F\d+)$/;

/** The text of a terminal, and the line which is typed. focus: it gets the keyboard when it's drawn. */
export function Screen({ shell, group, labelledBy, code }: { shell: Console; group: { focus: boolean }; labelledBy?: string; code?: CodeView }) {
  shell.version.use();
  const [line, setLine] = useState(shell.line);
  shell.line = line;
  // Where it is in the history: 0 is what is being typed.
  const [back, setBack] = useState(0);
  const draft = useRef("");
  const screen = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const measure = useRef<HTMLSpanElement>(null);
  const caret = useRef<number | null>(null);
  const wheel = useRef(0);
  const { ask, full, grabbed } = shell;
  const busy = shell.busy && !ask;
  const history = ask ? shell.answers : shell.history;

  const bottom = () => {
    if (screen.current) screen.current.scrollTop = screen.current.scrollHeight;
  };
  useLayoutEffect(bottom, [shell.version.get(), line]);
  useLayoutEffect(() => {
    if (caret.current !== null) input.current?.setSelectionRange(caret.current, caret.current);
    caret.current = null;
  }, [line]);
  // The window of a text had the keyboard.
  const editing = !!shell.editing;
  useEffect(() => {
    if (!editing) return undefined;
    return () => input.current?.focus();
  }, [editing]);
  useEffect(() => {
    const look = new ResizeObserver(() => {
      if (!measure.current || !screen.current) return;
      const one = measure.current.getBoundingClientRect().width / 10;
      if (!one) return; // hidden
      shell.resize({ columns: Math.max(20, Math.floor((screen.current.clientWidth - 24) / one)), rows: Math.max(8, Math.floor((screen.current.clientHeight - 16) / ROW)) });
    });
    look.observe(screen.current!);
    shell.token().catch((e: Error) => shell.fail(e));
    return () => look.disconnect();
  }, [shell]);

  useLayoutEffect(() => {
    const box = input.current!;
    if (group.focus) box.focus();
    group.focus = false;
    // The branch changes under a command: the keyboard comes back here.
    return () => void (group.focus ||= document.activeElement === box);
  }, [group]);

  const type = (text: string, at = text.length) => {
    caret.current = at;
    setLine(text);
  };
  const enter = () => {
    setLine("");
    setBack(0);
    if (ask) return shell.answer([line]);
    // The commands move the focus only when they open something.
    shell.run(line);
  };
  const walk = (by: number) => {
    const next = Math.max(0, Math.min(history.length, back + by));
    if (next === back) return;
    if (!back) draft.current = line;
    setBack(next);
    type(next ? history[history.length - next] : draft.current);
  };
  const complete = async () => {
    const at = input.current!.selectionStart;
    const start = line.slice(0, at);
    const { from, found } = await shell.complete(start).catch(() => ({ from: 0, found: [] as string[] }));
    if (!found.length || input.current?.value !== line) return;
    let common = found[0];
    for (const x of found) while (!x.startsWith(common)) common = common.slice(0, -1);
    const one = found.length === 1;
    const text = start.slice(0, from) + common + (one && !/[/=]$/.test(common) ? " " : "");
    if (text !== start) type(text + line.slice(at), text.length);
    else if (!one) shell.offer(line, found);
  };
  const press = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing) return;
    const ctrl = e.ctrlKey && !e.metaKey && !e.altKey;
    const key = e.key.toLowerCase();
    const only = (run: () => void) => {
      e.preventDefault();
      run();
    };
    const { selectionStart: from, selectionEnd: to } = e.currentTarget;
    if (e.key === "Enter" && !e.shiftKey) only(() => !busy && enter());
    else if (e.key === "ArrowUp") only(() => walk(1));
    else if (e.key === "ArrowDown") only(() => walk(-1));
    else if (e.key === "Tab" && !e.shiftKey && ask) only(() => type(`${line.slice(0, from)}    ${line.slice(to)}`, from + 4));
    else if (ctrl && key === "d" && ask && !line) only(() => shell.answer(["exit()"]));
    else if (ctrl && key === "d" && !shell.busy && !line && shell.leave) only(shell.leave);
    // An empty line lets the keyboard go to the next button.
    else if (e.key === "Tab" && !e.shiftKey && line.trim()) only(() => !busy && complete());
    else if (ctrl && key === "c" && from === to && !window.getSelection()?.toString()) only(() => { shell.stop(line, false); setLine(""); setBack(0); });
    else if (ctrl && key === "l") only(shell.clear);
    else if (ctrl && key === "u") only(() => type(line.slice(from), 0));
    else if (ctrl && key === "w") only(() => { const kept = line.slice(0, from).replace(/\S+\s*$/, ""); type(kept + line.slice(from), kept.length); });
    else if (ctrl && key === "a") only(() => input.current!.setSelectionRange(0, 0));
    else if (ctrl && key === "e") only(() => input.current!.setSelectionRange(line.length, line.length));
  };

  // --- The program has the keyboard: every key goes to it ---

  const selected = () => !!window.getSelection()?.toString();
  const send = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    const one = [...e.key].length === 1;
    const ctrl = e.ctrlKey && !e.altKey; // both are AltGr
    const key = e.key.toLowerCase();
    // The browser copies, pastes, and has its own keys.
    if (e.nativeEvent.isComposing || e.metaKey || (!one && !KEYS.test(e.key)) || (ctrl && (key === "v" || (key === "c" && (e.shiftKey || selected()))))) return;
    e.preventDefault();
    e.stopPropagation();
    if (one && !ctrl) shell.press("text", e.key);
    else shell.press("key", one ? key : e.key, e.ctrlKey, e.altKey, e.shiftKey);
  };
  const click = (e: MouseEvent<HTMLDivElement>) => {
    if (selected() || (e.target as Element).closest("a")) return;
    const at = e.currentTarget.getBoundingClientRect();
    shell.press("click", Math.floor((e.clientX - at.left) / (measure.current!.getBoundingClientRect().width / 10)), Math.floor((e.clientY - at.top) / ROW));
  };
  const roll = (e: WheelEvent) => {
    wheel.current += e.deltaMode ? e.deltaY * ROW : e.deltaY;
    const lines = Math.trunc(wheel.current / (3 * ROW));
    wheel.current -= lines * 3 * ROW;
    for (let i = 0; i < Math.min(Math.abs(lines), 10); i++) shell.press("wheel", lines);
  };

  return (
    <>
      <div ref={screen} role={labelledBy && "tabpanel"} aria-labelledby={labelledBy} className={`log ide-screen${full ? " ide-full" : ""}`} data-grabbed={grabbed || undefined} onClick={() => !window.getSelection()?.toString() && input.current?.focus()}>
        <span ref={measure} className="ide-measure" aria-hidden>MMMMMMMMMM</span>
        {full ? <div onClick={click} onWheel={roll}>{full.rows.map((x, i) => <GridRow key={i} row={x} version={x.version} />)}</div> : <div role="log">{shell.blocks.map((x) => <Past key={x.id} block={x} version={x.version} shell={shell} code={code} />)}</div>}
        <div className={`ide-line${busy ? " busy" : ""}`}>
          {ask ? <span className="ide-prompt fg-5">{ask.prompt}</span> : !busy && <Prompt of={shell.prompt} />}
          <span className="ide-typed">
            <span aria-hidden>{ask ? line : typed(line, shell)}{"\u200b"}</span>
            <textarea ref={input} id="ide-shell" rows={1} value={line} spellCheck={false} autoCapitalize="off" autoCorrect="off" autoComplete="off" aria-label={t(grabbed ? "Terminal" : "Command")} onKeyDown={grabbed ? send : press} onCompositionEnd={(e) => { if (grabbed) { shell.press("text", e.data); setLine(""); } }} onChange={(e) => { if (grabbed) { if ((e.nativeEvent as InputEvent).isComposing) setLine(e.target.value); else if (e.target.value) shell.press("text", e.target.value.replace(/\s+/g, " ")); return; } setBack(0); const lines = e.target.value.split(/\r?\n/); if (ask && lines.length > 1) shell.answer(lines.slice(0, -1)); setLine(ask ? lines.at(-1)! : lines.join(" ")); }} />
          </span>
        </div>
      </div>
      {shell.editing && <Editing {...shell.editing} />}
    </>
  );
}
