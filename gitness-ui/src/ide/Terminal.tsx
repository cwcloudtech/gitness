import { memo, useEffect, useState } from "react";
import type { KeyboardEvent } from "react";
import { VscAdd, VscClearAll, VscClose } from "react-icons/vsc";
import { t } from "../i18n";
import { languageOf, monaco } from "../ui/monaco";
import { Screen } from "./shell/Screen";
import { addTerminal, closeTerminal, showTerminal, terminals, terminalsOf } from "./shell/shell";
import type { Desk, Shell, Terminals } from "./shell/shell";
import { options } from "./options";
import type { Workspace } from "./workspace";

/** Changing the branch shows the terminals again: they keep their tokens. */
let leaving: { group: Terminals; timer: ReturnType<typeof setTimeout> } | undefined;

/** A file with the colors of the editor. */
const Code = memo(({ path, code }: { path: string; code: string }) => {
  const [html, setHtml] = useState("");
  useEffect(() => {
    let left = false;
    // It escapes the text itself.
    monaco.editor.colorize(code.replace(/\n$/, ""), languageOf(path, code), { tabSize: 4 }).then((x) => !left && setHtml(x));
    return () => void (left = true);
  }, [path, code]);
  return html ? <div className="ide-cat" dangerouslySetInnerHTML={{ __html: html }} /> : <div>{code}</div>;
});

export default function Terminal({ ws, desk, onClose, onReady }: { ws: Workspace; desk: Desk; onClose: () => void; onReady?: () => void }) {
  terminals.use();
  ws.version.use();
  const group = terminalsOf(ws);
  const { list, shown } = group;
  list.forEach((x) => (x.desk = desk));
  useEffect(() => {
    if (leaving?.group === group) clearTimeout(leaving.timer);
    leaving = undefined;
    onReady?.();
    return () => {
      const close = () => group.list.forEach((x) => x.close());
      if (options.get().terminal) leaving = { group, timer: setTimeout(close, 5000) };
      else close();
    };
  }, [group]);

  const close = (x: Shell) => closeTerminal(group, x) || onClose();
  const walk = (e: KeyboardEvent, i: number) => {
    const by = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
    if (e.key === "Delete") close(list[i]);
    if (!by) return;
    const next = list[(i + by + list.length) % list.length];
    showTerminal(group, next);
    group.focus = false;
    document.getElementById(`ide-terminal-${next.number}`)?.focus();
  };
  const back = () => document.querySelector<HTMLElement>("#ide-shell")?.focus();

  return (
    <section className="ide-terminal" aria-label={t("Terminal")}>
      <header>
        <div role="tablist" aria-label={t("Terminal")}>
          {list.map((x, i) => {
            const name = t("Terminal {number}", { number: x.number });
            return (
              <span key={x.number} className={x === shown ? "on" : undefined} onAuxClick={(e) => e.button === 1 && close(x)}>
                <button type="button" role="tab" id={`ide-terminal-${x.number}`} aria-selected={x === shown} tabIndex={x === shown ? 0 : -1} onClick={() => (x === shown ? back() : showTerminal(group, x))} onKeyDown={(e) => walk(e, i)}>{name}</button>
                {list.length > 1 && <button type="button" className="icon-btn" tabIndex={-1} title={`${t("Close")} ${name}`} aria-label={`${t("Close")} ${name}`} onClick={() => close(x)}><VscClose /></button>}
              </span>
            );
          })}
        </div>
        <button type="button" className="icon-btn" title={t("New terminal")} aria-label={t("New terminal")} onClick={() => addTerminal(ws)}><VscAdd /></button>
        <span className="grow" />
        <button type="button" className="icon-btn" title={t("Clear the terminal")} aria-label={t("Clear the terminal")} onClick={() => { shown.clear(); back(); }}><VscClearAll /></button>
        <button type="button" className="icon-btn" title={t("Close the terminal")} aria-label={t("Close the terminal")} onClick={onClose}><VscClose /></button>
      </header>
      <Screen key={shown.number} shell={shown} group={group} labelledBy={`ide-terminal-${shown.number}`} code={Code} />
    </section>
  );
}
