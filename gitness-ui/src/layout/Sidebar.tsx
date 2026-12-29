import { useEffect, useState } from "react";
import { FiBookOpen, FiChevronDown, FiChevronsLeft, FiChevronsRight, FiTerminal, FiTool, FiX } from "react-icons/fi";
import { Link, useLocation } from "react-router-dom";
import { t } from "../i18n";
import { session } from "../lib/session";
import { webCli } from "../lib/shortcuts";
import { stored } from "../lib/store";
import { Avatar } from "../ui/bits";
import type { Menu, MenuEntry, SubItem } from "./menus";

export const narrow = stored("sidebar.narrow", false);

/** Is this entry the current page? `also`: other pages of the same project which belong to it. */
const isActive = (path: string, [, to, also]: SubItem) => {
  const here = decodeURI(path);
  const target = decodeURI(to);
  if (here === target || (here.startsWith(`${target}/`) && !["/admin"].includes(target))) return true;
  if (!also) return false;
  const base = target.slice(0, target.indexOf("/-/") + 3);
  return new RegExp(`^(${also})(/|$)`).test(here.startsWith(base) ? here.slice(base.length) : "");
};

function Section({ menu, path }: { menu: MenuEntry; path: string }) {
  const items = (menu.items || []).filter((x) => !!x);
  const current = items.some((i) => isActive(path, i));
  const [open, setOpen] = useState(current);
  useEffect(() => {
    if (current) setOpen(true);
  }, [current]);
  const Icon = menu.icon;
  return (
    <li>
      <button type="button" className={`nav-item${current ? " current" : ""}`} aria-expanded={open} onClick={() => setOpen(!open)} title={menu.label}>
        <Icon aria-hidden /><span>{menu.label}</span><FiChevronDown aria-hidden className={`push chevron${open ? " open" : ""}`} />
      </button>
      {open && (
        <ul>
          {items.map((i) => (
            <li key={i[1]}><Link className={`nav-item nav-sub${isActive(path, i) ? " active" : ""}`} aria-current={isActive(path, i) ? "page" : undefined} to={i[1]}><span>{i[0]}</span></Link></li>
          ))}
        </ul>
      )}
    </li>
  );
}

export default function Sidebar({ menu, open, onClose }: { menu: Menu; open: boolean; onClose: () => void }) {
  const { pathname } = useLocation();
  const small = narrow.use();
  const { config, user } = session.use();
  useEffect(() => onClose(), [pathname, onClose]);
  if (!menu) return null;
  return (
    <>
      {open && <div className="overlay" onClick={onClose} />}
      <nav className={`sidebar${open ? " open" : ""}${small ? " narrow" : ""}`} aria-label={menu.title}>
        <div className="nav-head">
          {menu.context
            ? <Link to={menu.context.to} className="nav-item context" title={menu.context.name}><Avatar of={menu.context} square size={24} /><span>{menu.context.name}</span></Link>
            : <h2 className="nav-title">{menu.title}</h2>}
          <button type="button" className="icon-btn mobile-only" onClick={onClose} aria-label={t("Close the menu")}><FiX /></button>
        </div>
        <ul className="nav-list">
          {menu.menus.filter((m) => !m.hidden).map((m) => {
            if (m.items) return <Section key={m.label} menu={m} path={pathname} />;
            const to = m.to || "/";
            const active = isActive(pathname, [m.label, to]);
            return <li key={to}><Link to={to} title={m.label} className={`nav-item${active ? " active" : ""}`} aria-current={active ? "page" : undefined}><m.icon aria-hidden /><span>{m.label}</span></Link></li>;
          })}
          {user && <li><button type="button" title={t("Web cli")} className="nav-item" aria-haspopup="dialog" onClick={() => { onClose(); webCli.set(true); }}><FiTerminal aria-hidden /><span>{t("Web cli")}</span></button></li>}
          {user?.is_admin && !/^\/admin(\/|$)/.test(pathname) && (
            <li><Link to="/admin" title={t("Admin area")} className="nav-item"><FiTool aria-hidden /><span>{t("Admin area")}</span></Link></li>
          )}
        </ul>
        <a className="nav-item doc" href="https://www.gitness.tech/docs" target="_blank" rel="noopener" title={t("Documentation")}><FiBookOpen aria-hidden /><span>{t("Documentation")}</span></a>
        <button type="button" className="nav-item collapse" onClick={() => narrow.set(!small)}>
          {small ? <FiChevronsRight className="flip" aria-hidden /> : <FiChevronsLeft className="flip" aria-hidden />}<span>{small ? t("Expand") : t("Collapse sidebar")}</span>
        </button>
        {config.version && <p className="nav-version" title={`gitness ${config.version}`}><span>{config.version}</span></p>}
      </nav>
    </>
  );
}
