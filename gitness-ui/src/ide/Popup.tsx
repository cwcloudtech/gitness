import { useLayoutEffect, useRef } from "react";
import type { KeyboardEvent } from "react";
import { VscCheck } from "react-icons/vsc";
import { shown } from "./keys";

export interface Command {
  label: string;
  /** "mod+shift+p". */
  keys?: string;
  /** The editor handles its keys itself. */
  inner?: boolean;
  checked?: boolean;
  off?: boolean;
  danger?: boolean;
  run: () => unknown;
}
/** null is a line between two parts. */
export type Item = Command | null;

interface PopupProps {
  items: Item[];
  x: number;
  y: number;
  label: string;
  onClose: () => void;
  onSide?: (step: 1 | -1) => void;
}

/** A menu at a place of the screen, for the menu bar and the right clicks. */
export function Popup({ items, x, y, label, onClose, onSide }: PopupProps) {
  const ref = useRef<HTMLDivElement>(null);
  const before = useRef<Element | null>(null);
  useLayoutEffect(() => {
    const box = ref.current!;
    before.current = document.activeElement;
    box.style.left = `${Math.max(4, Math.min(x, window.innerWidth - box.offsetWidth - 4))}px`;
    box.style.top = `${Math.max(4, Math.min(y, window.innerHeight - box.offsetHeight - 4))}px`;
    box.focus();
    const out = (e: Event) => !box.contains(e.target as Node) && !(e.target as Element).closest?.("[data-menu]") && onClose();
    document.addEventListener("mousedown", out, true);
    window.addEventListener("blur", onClose);
    return () => {
      document.removeEventListener("mousedown", out, true);
      window.removeEventListener("blur", onClose);
    };
  }, [x, y]);
  const back = () => {
    onClose();
    (before.current as HTMLElement | null)?.focus?.();
  };
  const keys = (e: KeyboardEvent) => {
    const list = [...ref.current!.querySelectorAll<HTMLElement>("button:not(:disabled)")];
    const now = list.indexOf(document.activeElement as HTMLElement);
    const move: Record<string, () => void> = {
      ArrowDown: () => list[(now + 1) % list.length]?.focus(),
      ArrowUp: () => list.at(now <= 0 ? -1 : now - 1)?.focus(),
      Home: () => list[0]?.focus(),
      End: () => list.at(-1)?.focus(),
      ArrowRight: () => onSide?.(1),
      ArrowLeft: () => onSide?.(-1),
      Escape: back,
      Tab: back,
    };
    if (!move[e.key]) return;
    e.preventDefault();
    e.stopPropagation();
    move[e.key]();
  };
  return (
    <div ref={ref} className="ide-menu" role="menu" tabIndex={-1} aria-label={label} onKeyDown={keys} onContextMenu={(e) => e.preventDefault()}>
      {items.map((item, i) => (item ? (
        <button key={i} type="button" role={item.checked === undefined ? "menuitem" : "menuitemcheckbox"} aria-checked={item.checked} disabled={item.off} className={item.danger ? "danger" : ""}
          onMouseEnter={(e) => e.currentTarget.focus()} onClick={() => { back(); item.run(); }}>
          <span className="ide-check">{item.checked && <VscCheck aria-hidden />}</span><span className="grow">{item.label}</span>{item.keys && <kbd>{shown(item.keys)}</kbd>}
        </button>
      ) : <hr key={i} />))}
    </div>
  );
}
