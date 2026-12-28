import { useRef, useState } from "react";
import { VscMenu } from "react-icons/vsc";
import { t } from "../i18n";
import { Popup } from "./Popup";
import type { Item } from "./Popup";

export type Menu = [name: string, items: Item[]];

/** File, Edit… On a narrow screen, a single button has them all. */
export function Menubar({ menus }: { menus: Menu[] }) {
  const bar = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState<{ at: number; x: number; y: number } | null>(null);
  const show = (at: number) => {
    const button = bar.current!.querySelectorAll("[data-menu]")[at];
    const box = button.getBoundingClientRect();
    setOpen({ at, x: document.documentElement.dir === "rtl" ? box.right - 260 : box.left, y: box.bottom + 2 });
  };
  const all: Item[] = menus.flatMap(([, items], i) => (i ? [null, ...items] : items));
  const names = [...menus.map(([name]) => name), t("Menu")];
  return (
    <div ref={bar} className="ide-menubar" role="menubar" aria-label={t("Menu")}>
      {names.map((name, i) => {
        const last = i === menus.length;
        return (
          <button key={name} type="button" data-menu role="menuitem" aria-haspopup="menu" aria-expanded={open?.at === i} aria-label={name} className={last ? "ide-burger" : ""}
            onMouseDown={(e) => { e.preventDefault(); if (open?.at === i) setOpen(null); else show(i); }}
            onMouseEnter={() => open && open.at !== i && show(i)}
            onKeyDown={(e) => { if (["Enter", " ", "ArrowDown"].includes(e.key)) { e.preventDefault(); show(i); } }}>
            {last ? <VscMenu aria-hidden /> : name}
          </button>
        );
      })}
      {open && <Popup key={open.at} label={names[open.at]} x={open.x} y={open.y} items={open.at === menus.length ? all : menus[open.at][1]} onClose={() => setOpen(null)}
        onSide={(step) => open.at < menus.length && show((open.at + step + menus.length) % menus.length)} />}
    </div>
  );
}
