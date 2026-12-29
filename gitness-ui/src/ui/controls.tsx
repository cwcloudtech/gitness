import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import type { ButtonHTMLAttributes, FocusEvent, HTMLAttributes, KeyboardEvent, ReactNode } from "react";
import type { IconType } from "react-icons";
import { FiCheck, FiChevronDown, FiCopy, FiSearch, FiX } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { doneText } from "./done";
import { attempt, leaveDialog, toast } from "./toast";

/** What a button and a link share. */
interface Common extends Omit<HTMLAttributes<HTMLElement>, "title"> {
  icon?: IconType | false | null;
  to?: string | null | false;
  href?: string;
  title?: string;
  disabled?: boolean;
  /** For a link only. */
  state?: unknown;
  replace?: boolean;
  target?: string;
  rel?: string;
  download?: boolean | string;
}
export type Kind = "confirm" | "danger" | "default" | "ghost";
export interface ButtonProps extends Common {
  kind?: Kind;
  small?: boolean;
  busy?: boolean;
  type?: "button" | "submit";
}

/** A button, or a link looking like one when it has `to` or `href`. kind: confirm, danger, default, ghost. */
export function Button({ kind = "default", small, icon: Icon, to, href, busy, className = "", children, type = "button", state, replace, target, rel, download, ...rest }: ButtonProps) {
  const cls = `btn btn-${kind}${small ? " btn-sm" : ""}${children ? "" : " btn-icon"} ${className}`;
  const inside = (
    <>
      {Icon && <Icon aria-hidden />}
      {children && <span>{children}</span>}
    </>
  );
  if (to) return <Link className={cls} to={to} {...{ state, replace, target, rel, download }} {...rest}>{inside}</Link>;
  if (href) return <a className={cls} href={href} {...{ target, rel, download }} {...rest}>{inside}</a>;
  return <button className={cls} type={type} disabled={busy || rest.disabled} aria-busy={busy || undefined} {...rest}>{inside}</button>;
}

export interface ActionProps extends ButtonProps {
  run: () => unknown;
  done?: string;
  /** A question to answer first. */
  confirm?: ReactNode;
  confirmLabel?: string;
}

/** A button which runs an async action, disabled meanwhile, and tells how it went. `done`: the text of the green toast. */
export function Action({ run, done, confirm, confirmLabel, ...rest }: ActionProps) {
  const [busy, setBusy] = useState(false);
  const [asking, setAsking] = useState(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => void (mounted.current = false);
  }, []);
  const go = async () => {
    setBusy(true);
    await attempt(run, done ?? doneText([rest.children, confirmLabel, rest.title].find((x): x is string => typeof x === "string")));
    if (!mounted.current) return;
    setBusy(false);
    setAsking(false);
  };
  return (
    <>
      <Button busy={busy} onClick={() => (confirm ? setAsking(true) : go())} {...rest} />
      {asking && (
        <Modal title={rest.title || (typeof rest.children === "string" ? rest.children : t("Are you sure?"))} onClose={() => setAsking(false)}
          footer={<><Button onClick={() => setAsking(false)}>{t("Cancel")}</Button><Button kind={rest.kind === "confirm" ? "confirm" : "danger"} busy={busy} onClick={go} autoFocus>{confirmLabel || (typeof rest.children === "string" ? rest.children : t("Confirm"))}</Button></>}>
          <p>{confirm}</p>
        </Modal>
      )}
    </>
  );
}

interface PickFileProps {
  /** The extensions, separated by commas. */
  accept: string;
  /** What the file is for, for the screen readers. */
  label: string;
  onPick: (file: File) => void;
}
/** A button which asks for a file. */
export const PickFile = ({ accept, label, onPick }: PickFileProps) => (
  <span className="btn btn-default btn-sm pick-file">{t("Choose a file")}<input type="file" accept={accept} aria-label={`${label}: ${t("Choose a file")}`} onChange={(e) => { const [file] = e.target.files!; e.target.value = ""; if (file) onPick(file); }} /></span>
);

interface ModalProps {
  /** A text for a plain one. */
  title: ReactNode;
  onClose: () => void;
  footer?: ReactNode;
  wide?: boolean;
  plain?: boolean;
  /** A click beside it doesn't close it. */
  stay?: boolean;
  /** Buttons next to its title. */
  actions?: ReactNode;
  children: ReactNode;
}

/** The browser's own dialog: it keeps the focus inside and closes with Escape. plain: without its title on screen. */
export function Modal({ title, onClose, footer, wide, plain, stay, actions, children }: ModalProps) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    const dialog = ref.current!;
    if (!dialog.open) dialog.showModal();
    return () => dialog.close();
  }, []);
  useLayoutEffect(() => {
    const dialog = ref.current;
    return () => leaveDialog(dialog);
  }, []);
  return (
    <dialog ref={ref} className={`modal${wide ? " modal-wide" : ""}${plain ? " modal-top" : ""}`} aria-labelledby={plain ? undefined : id} aria-label={plain && typeof title === "string" ? title : undefined}
      onCancel={(e) => {
        if (e.target !== ref.current) return; // of a dialog opened from this one, or of a file picker
        e.preventDefault();
        onClose();
      }}
      onMouseDown={(e) => e.target === ref.current && !stay && onClose()}>
      <div className="modal-box">
        {!plain && (
          <header>
            <h2 id={id}>{title}</h2>
            {actions && <span className="push" />}{actions}
            <button type="button" className="icon-btn" onClick={onClose} aria-label={t("Close")}><FiX /></button>
          </header>
        )}
        {plain ? children : <div className="modal-body">{children}</div>}
        {footer && <footer>{footer}</footer>}
      </div>
    </dialog>
  );
}

type Align = "left" | "right";

/** Puts a panel under its button, or above it when there is more room, whatever scrolls or clips around. */
const place = (panel: HTMLElement, button: Element, align: Align) => {
  const at = button.getBoundingClientRect();
  const { offsetWidth: width, scrollHeight: height } = panel;
  const below = window.innerHeight - at.bottom - 12;
  const up = height > below && at.top - 12 > below;
  const right = (align === "right") !== (document.documentElement.dir === "rtl");
  panel.style.maxHeight = `${Math.max(120, up ? at.top - 12 : below)}px`;
  panel.style.left = `${Math.max(8, Math.min(right ? at.right - width : at.left, window.innerWidth - width - 8))}px`;
  panel.style.top = up ? "auto" : `${at.bottom + 6}px`;
  panel.style.bottom = up ? `${window.innerHeight - at.top + 6}px` : "auto";
};

interface DropdownProps {
  label?: ReactNode;
  icon?: IconType;
  title?: string;
  align?: Align;
  kind?: Kind;
  small?: boolean;
  caret?: boolean;
  className?: string;
  panelClass?: string;
  wide?: boolean;
  /** More attributes for the button. */
  button?: ButtonHTMLAttributes<HTMLButtonElement>;
  children: ReactNode | ((close: () => void) => ReactNode);
}

/** A button which opens a panel. children: a node, or a function given the closing function. */
export function Dropdown({ label, icon: Icon, title, align = "left", kind = "default", small, caret = true, className = "", panelClass = "", wide, button, children }: DropdownProps) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const trigger = () => ref.current!.firstElementChild as HTMLButtonElement;
  const close = () => setOpen(false);
  useLayoutEffect(() => {
    if (!open) return undefined;
    const box = panel.current!;
    const opener = trigger();
    if (wide) box.style.minWidth = `${opener.offsetWidth}px`;
    // In the top layer: above the dialogs, and out of what scrolls.
    box.showPopover?.();
    const move = () => panel.current && place(panel.current, opener, align);
    move();
    const first = ['input[type="search"]', '[aria-selected="true"]', '[role="option"]'].map((x) => box.querySelector<HTMLElement>(x)).find(Boolean);
    first?.focus();
    box.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
    const size = new ResizeObserver(move);
    size.observe(box.firstElementChild || box);
    window.addEventListener("resize", move);
    window.addEventListener("scroll", move, true);
    return () => {
      size.disconnect();
      window.removeEventListener("resize", move);
      window.removeEventListener("scroll", move, true);
    };
  }, [open, align, wide]);
  useEffect(() => {
    if (!open) return undefined;
    const outside = (e: MouseEvent) => !ref.current?.contains(e.target as Node) && setOpen(false);
    document.addEventListener("mousedown", outside);
    return () => document.removeEventListener("mousedown", outside);
  }, [open]);
  const keys = (e: KeyboardEvent<HTMLElement>) => {
    const target = e.target as HTMLElement;
    if (!open) {
      if (e.key === "ArrowDown" && target === trigger()) {
        e.preventDefault();
        setOpen(true);
      }
      return;
    }
    if (e.key === "Escape") {
      // Not the dialog around.
      e.preventDefault();
      e.stopPropagation();
      close();
      trigger().focus();
      return;
    }
    const writing = target.matches("input, textarea");
    const steps: Record<string, number | "first" | "last"> = { ArrowDown: 1, ArrowUp: -1, ...(writing ? {} : { Home: "first", End: "last" }) };
    const step = steps[e.key];
    if (!step || target.matches("textarea")) return;
    const items = [...panel.current!.querySelectorAll<HTMLElement>(".menu-item")];
    if (!items.length) return;
    e.preventDefault();
    const now = items.indexOf(document.activeElement as HTMLElement);
    items.at(step === "first" ? 0 : step === "last" ? -1 : now < 0 ? (step > 0 ? 0 : -1) : (now + step) % items.length)!.focus();
  };
  return (
    <div className={`dropdown ${className}`} ref={ref} onKeyDown={keys} onBlur={(e: FocusEvent) => e.relatedTarget && !ref.current!.contains(e.relatedTarget) && close()}>
      <button type="button" className={`btn btn-${kind}${small ? " btn-sm" : ""}${label ? "" : " btn-icon"}`} aria-expanded={open} aria-label={title} title={title} onClick={() => setOpen(!open)} {...button}>
        {Icon && <Icon aria-hidden />}
        {label && <span className="ellipsis">{label}</span>}
        {caret && <FiChevronDown aria-hidden className="caret" />}
      </button>
      {open && <div ref={panel} popover="manual" className={`panel ${panelClass}`}>{typeof children === "function" ? children(close) : <div onClick={close}>{children}</div>}</div>}
    </div>
  );
}

export type Choice = string | number | boolean;
/** A value, its name, and what tells its kind. */
export type Option<V extends Choice = string> = readonly [value: V, label: ReactNode, badge?: ReactNode];
export interface SelectProps<V extends Choice> extends Omit<ButtonHTMLAttributes<HTMLButtonElement>, "value" | "onChange" | "prefix"> {
  value?: V | null;
  onChange: (value: V) => void;
  options: readonly Option<V>[];
  prefix?: ReactNode;
  search?: boolean;
  free?: boolean;
  icon?: IconType;
  heading?: ReactNode;
  required?: boolean;
}

/**
 * One choice in a list, instead of <select>, which each system draws its own way.
 * options: [[value, label]]. onChange gets the value. prefix: a word before the choice. A long list has a search.
 * icon and heading: on the button, and as the title of the list. search: a search even in a short list.
 * options: [[value, label, badge]], where badge, the element which tells the kind of a choice, may be missing.
 * free: a text which isn't in the list can be chosen too.
 */
export function Select<V extends Choice>({ value, onChange, options, prefix, search, free, icon: Icon, heading, required, name, id, disabled, className = "", ...rest }: SelectProps<V>) {
  const [text, setText] = useState("");
  const list = useId();
  const box = useRef<HTMLDivElement>(null);
  const same = (v: Choice) => String(v) === String(value ?? "");
  const long = search || free || options.length > 10;
  const typed = text.trim();
  const listed = typed ? options.filter(([, l]) => String(l).toLowerCase().includes(typed.toLowerCase())) : options;
  // A free text is only for the choices which are texts.
  const own = (x: string): Option<V> => [x as V, x];
  const found = free && typed && !options.some(([v]) => v === typed) ? [...listed, own(typed)] : listed;
  const chosen = options.find(([v]) => same(v)) || (free && value ? own(String(value)) : options[0]);
  const pick = (v: V, close: () => void) => {
    close();
    setText("");
    box.current!.querySelector("button")!.focus();
    if (!same(v)) onChange(v);
  };
  // A letter goes to the next choice which starts with it, as in <select>.
  const letter = (e: KeyboardEvent<HTMLElement>) => {
    if (e.key.length !== 1 || e.ctrlKey || e.metaKey || e.altKey || e.key === " " || (e.target as HTMLElement).matches("input")) return;
    const items = [...e.currentTarget.querySelectorAll<HTMLElement>(".menu-item")];
    const now = items.indexOf(document.activeElement as HTMLElement) + 1;
    [...items.slice(now), ...items.slice(0, now)].find((x) => (x.textContent ?? "").trim().toLowerCase().startsWith(e.key.toLowerCase()))?.focus();
  };
  return (
    <div className={`select ${className}`} ref={box}>
      <Dropdown wide panelClass="panel-select" button={{ id, disabled, role: "combobox", "aria-haspopup": "listbox", "aria-controls": list, "aria-required": required || undefined, title: undefined, ...rest }}
        label={<>{Icon && <Icon className="select-icon" aria-hidden />}{prefix && <span className="muted">{prefix} </span>}{chosen?.[2]}{chosen?.[2] && " "}{chosen?.[1] ?? ""}</>}>
        {(close) => (
          <div>
            {heading && <MenuTitle icon={Icon}>{heading}</MenuTitle>}
            {long && <div className="search"><FiSearch aria-hidden /><input type="search" value={text} placeholder={t("Search")} aria-label={t("Search")} onChange={(e) => setText(e.target.value)}
              onKeyDown={(e) => { if (e.key === "Enter") { e.preventDefault(); if (found.length) pick(found[0][0], close); } }} /></div>}
            <div className="choices" role="listbox" id={list} onKeyDown={letter}>
              {found.map(([v, l, badge]) => (
                <button key={String(v)} type="button" role="option" aria-selected={same(v)} className="menu-item" onClick={() => pick(v, close)}>
                  {badge}<span>{l}</span>{same(v) && <FiCheck className="push" aria-hidden />}
                </button>
              ))}
              {!found.length && <p className="muted pad">{t("Nothing found")}</p>}
            </div>
          </div>
        )}
      </Dropdown>
      {/* The browser's own check of a required field. */}
      {required && <input className="select-check" tabIndex={-1} aria-hidden required name={name} value={String(value ?? "")} onChange={() => {}} />}
    </div>
  );
}

/** The title of a menu, or of a part of it. */
export const MenuTitle = ({ icon: Icon, children }: { icon?: IconType; children: ReactNode }) => <p className="menu-title" role="presentation">{Icon && <Icon aria-hidden />}{children}</p>;

/** An entry of a menu: a link (to, href) or a button. */
export function MenuItem({ to, href, icon: Icon, danger, active, children, state, replace, target, rel, download, ...rest }: Common & { danger?: boolean; active?: boolean }) {
  const cls = `menu-item${danger ? " danger" : ""}${active ? " active" : ""}`;
  const inside = <>{Icon && <Icon aria-hidden />}<span>{children}</span>{active && <FiCheck className="push" aria-hidden />}</>;
  if (to) return <Link className={cls} to={to} {...{ state, replace, target, rel, download }} {...rest}>{inside}</Link>;
  if (href) return <a className={cls} href={href} {...{ target, rel, download }} {...rest}>{inside}</a>;
  return <button type="button" className={cls} {...rest}>{inside}</button>;
}

export const copy = async (text: string) => {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    // No clipboard outside of https.
    const area = Object.assign(document.createElement("textarea"), { value: text });
    (document.querySelector("dialog[open]") || document.body).append(area);
    area.select();
    document.execCommand("copy");
    area.remove();
  }
  toast.ok(t("Successfully copied"));
};

export const CopyButton = ({ text, title = t("Copy"), ...rest }: ButtonProps & { text: string }) => <Button icon={FiCopy} small kind="ghost" title={title} aria-label={title} onClick={() => copy(text)} {...rest} />;

/** A value with its copy button. */
export function CopyField({ label, value }: { label?: ReactNode; value: string }) {
  const id = useId();
  return (
    <div className="field">
      {label && <label htmlFor={id}>{label}</label>}
      <div className="joined">
        <input id={id} className="mono" readOnly value={value} aria-label={label ? undefined : t("Value")} onFocus={(e) => e.target.select()} />
        <Button icon={FiCopy} title={t("Copy")} aria-label={t("Copy")} onClick={() => copy(value)} />
      </div>
    </div>
  );
}

export interface Tab {
  to?: string;
  onClick?: () => void;
  active?: boolean;
  label: string;
  count?: number | string | null;
}

export function Tabs({ items, label }: { items: (Tab | false | null | undefined | "")[]; label?: string }) {
  return (
    <nav className="tabs" aria-label={label}>
      {items.filter((x) => !!x).map(({ to, onClick, active, label: text, count }) => {
        const inside = <>{text}{count != null && <span className="count">{count}</span>}</>;
        return to
          ? <Link key={to} to={to} className={active ? "active" : ""} aria-current={active ? "page" : undefined}>{inside}</Link>
          : <button key={text} type="button" className={active ? "active" : ""} aria-pressed={active} onClick={onClick}>{inside}</button>;
      })}
    </nav>
  );
}
