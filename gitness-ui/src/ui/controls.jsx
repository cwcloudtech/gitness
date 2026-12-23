import { useEffect, useId, useRef, useState } from "react";
import { FiCheck, FiChevronDown, FiCopy, FiX } from "react-icons/fi";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { attempt, toast } from "./toast";

/** A button, or a link looking like one when it has `to` or `href`. kind: confirm, danger, default, ghost. */
export function Button({ kind = "default", small, icon: Icon, to, href, busy, className = "", children, type = "button", ...rest }) {
  const cls = `btn btn-${kind}${small ? " btn-sm" : ""}${children ? "" : " btn-icon"} ${className}`;
  const inside = (
    <>
      {Icon && <Icon aria-hidden />}
      {children && <span>{children}</span>}
    </>
  );
  if (to) return <Link className={cls} to={to} {...rest}>{inside}</Link>;
  if (href) return <a className={cls} href={href} {...rest}>{inside}</a>;
  return <button className={cls} type={type} disabled={busy || rest.disabled} aria-busy={busy || undefined} {...rest}>{inside}</button>;
}

/** A button which runs an async action, disabled meanwhile, and tells when it fails. */
export function Action({ run, done, confirm, confirmLabel, ...rest }) {
  const [busy, setBusy] = useState(false);
  const [asking, setAsking] = useState(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => (mounted.current = false);
  }, []);
  const go = async () => {
    setBusy(true);
    await attempt(run, done);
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

/** The browser's own dialog: it keeps the focus inside and closes with Escape. */
export function Modal({ title, onClose, footer, wide, children }) {
  const ref = useRef(null);
  const id = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (!dialog.open) dialog.showModal();
    return () => dialog.close();
  }, []);
  return (
    <dialog ref={ref} className={`modal${wide ? " modal-wide" : ""}`} aria-labelledby={id}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onMouseDown={(e) => e.target === ref.current && onClose()}>
      <div className="modal-box">
        <header>
          <h2 id={id}>{title}</h2>
          <button type="button" className="icon-btn" onClick={onClose} aria-label={t("Close")}><FiX /></button>
        </header>
        <div className="modal-body">{children}</div>
        {footer && <footer>{footer}</footer>}
      </div>
    </dialog>
  );
}

/** A button which opens a panel. children: a node, or a function given the closing function. */
export function Dropdown({ label, icon: Icon, title, align = "left", kind = "default", small, caret = true, className = "", panelClass = "", children }) {
  const [open, setOpen] = useState(false);
  const ref = useRef(null);
  useEffect(() => {
    if (!open) return undefined;
    const outside = (e) => !ref.current?.contains(e.target) && setOpen(false);
    const escape = (e) => {
      if (e.key !== "Escape") return;
      setOpen(false);
      ref.current?.querySelector("button")?.focus();
    };
    document.addEventListener("mousedown", outside);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("mousedown", outside);
      document.removeEventListener("keydown", escape);
    };
  }, [open]);
  const close = () => setOpen(false);
  return (
    <div className={`dropdown ${className}`} ref={ref} onBlur={(e) => e.relatedTarget && !ref.current.contains(e.relatedTarget) && close()}>
      <button type="button" className={`btn btn-${kind}${small ? " btn-sm" : ""}${label ? "" : " btn-icon"}`} aria-expanded={open} aria-label={title} title={title} onClick={() => setOpen(!open)}>
        {Icon && <Icon aria-hidden />}
        {label && <span className="ellipsis">{label}</span>}
        {caret && <FiChevronDown aria-hidden className="caret" />}
      </button>
      {open && <div className={`panel panel-${align} ${panelClass}`}>{typeof children === "function" ? children(close) : <div onClick={close}>{children}</div>}</div>}
    </div>
  );
}

/** An entry of a menu: a link (to, href) or a button. */
export function MenuItem({ to, href, icon: Icon, danger, active, children, ...rest }) {
  const cls = `menu-item${danger ? " danger" : ""}`;
  const inside = <>{Icon && <Icon aria-hidden />}<span>{children}</span>{active && <FiCheck className="push" aria-hidden />}</>;
  if (to) return <Link className={cls} to={to} {...rest}>{inside}</Link>;
  if (href) return <a className={cls} href={href} {...rest}>{inside}</a>;
  return <button type="button" className={cls} {...rest}>{inside}</button>;
}

export const copy = async (text) => {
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
  toast.ok(t("Copied"));
};

export const CopyButton = ({ text, title = t("Copy"), ...rest }) => <Button icon={FiCopy} small kind="ghost" title={title} aria-label={title} onClick={() => copy(text)} {...rest} />;

/** A value with its copy button. */
export function CopyField({ label, value }) {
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

export function Tabs({ items, label }) {
  return (
    <nav className="tabs" aria-label={label}>
      {items.filter(Boolean).map(({ to, onClick, active, label: text, count }) => {
        const inside = <>{text}{count != null && <span className="count">{count}</span>}</>;
        return to
          ? <Link key={to} to={to} className={active ? "active" : ""} aria-current={active ? "page" : undefined}>{inside}</Link>
          : <button key={text} type="button" className={active ? "active" : ""} aria-pressed={active} onClick={onClick}>{inside}</button>;
      })}
    </nav>
  );
}
