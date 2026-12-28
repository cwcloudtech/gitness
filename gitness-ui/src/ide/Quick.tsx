import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { t } from "../i18n";
import { toast } from "../ui/toast";

export interface Pick {
  key: string;
  label: ReactNode;
  hint?: ReactNode;
  icon?: ReactNode;
  run: () => unknown;
}
/** What the box at the top proposes for a text. */
export interface Quick {
  text: string;
  placeholder: string;
  /** Waits for the end of the typing: it asks the server. */
  slow?: (text: string) => boolean;
  find: (text: string) => Pick[] | Promise<Pick[]>;
}

/** The box at the top, for the files, the commands, the branches and the languages. */
export function QuickBox({ quick, onClose }: { quick: Quick; onClose: () => void }) {
  const [text, setText] = useState(quick.text);
  const [list, setList] = useState<Pick[] | null>(null);
  const [at, setAt] = useState(0);
  const box = useRef<HTMLDialogElement>(null);
  const rows = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const dialog = box.current!;
    dialog.showModal();
    dialog.querySelector("input")!.focus();
    return () => dialog.close();
  }, []);
  useEffect(() => {
    let left = false;
    const timer = setTimeout(async () => {
      try {
        const found = await quick.find(text);
        if (left) return;
        setList(found);
        setAt(0);
      } catch (e) {
        if (!left) toast.error(e);
      }
    }, quick.slow?.(text) ? 180 : 0);
    return () => {
      left = true;
      clearTimeout(timer);
    };
  }, [text, quick]);
  useEffect(() => void rows.current?.children[at]?.scrollIntoView({ block: "nearest" }), [at]);
  const run = (pick?: Pick) => {
    if (!pick) return;
    onClose();
    // Once the dialog is gone: what runs may take the focus.
    setTimeout(() => pick.run());
  };
  const size = list?.length || 0;
  return (
    <dialog ref={box} className="ide-quick" aria-label={quick.placeholder} onCancel={(e) => { e.preventDefault(); onClose(); }} onMouseDown={(e) => e.target === box.current && onClose()}>
      <input value={text} placeholder={quick.placeholder} aria-label={quick.placeholder} role="combobox" aria-expanded aria-controls="ide-picks" aria-activedescendant={size ? `ide-pick-${at}` : undefined} autoComplete="off" spellCheck={false}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={(e) => {
          const step = ({ ArrowDown: 1, ArrowUp: -1, PageDown: 10, PageUp: -10 } as Record<string, number>)[e.key];
          if (step && size) {
            e.preventDefault();
            setAt(Math.abs(step) === 1 ? (at + step + size) % size : Math.max(0, Math.min(size - 1, at + step)));
          }
          if (e.key === "Enter") {
            e.preventDefault();
            run(list?.[at]);
          }
        }} />
      <div ref={rows} id="ide-picks" role="listbox">
        {list?.map((pick, i) => (
          <button key={pick.key} id={`ide-pick-${i}`} type="button" role="option" tabIndex={-1} aria-selected={i === at} onMouseMove={() => i !== at && setAt(i)} onClick={() => run(pick)}>
            {pick.icon}<span className="ellipsis">{pick.label}</span>{pick.hint && <small className="ellipsis">{pick.hint}</small>}
          </button>
        ))}
      </div>
      {list && !size && <p className="muted">{t("Nothing found")}</p>}
    </dialog>
  );
}
