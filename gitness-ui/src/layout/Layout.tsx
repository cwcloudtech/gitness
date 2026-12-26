import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { t } from "../i18n";
import { page } from "../lib/page";
import type { Crumb } from "../lib/page";
import { place } from "../lib/shortcuts";
import Sidebar from "./Sidebar";
import Topbar from "./Topbar";
import type { ReactNode } from "react";
import type { Group, Project } from "../types";
import type { Menu } from "./menus";

function Breadcrumbs({ base }: { base: Crumb[] }) {
  const { crumbs } = page.use();
  const all = [...base, ...crumbs];
  if (all.length < 2) return null;
  return (
    <nav className="crumbs" aria-label={t("Breadcrumbs")}>
      <ol>{all.map(([label, to], i) => <li key={i}>{to && i < all.length - 1 ? <Link to={to}>{label}</Link> : <span aria-current={i === all.length - 1 ? "page" : undefined}>{label}</span>}</li>)}</ol>
    </nav>
  );
}

interface LayoutProps {
  menu: Menu;
  project?: Project;
  group?: Group;
  base?: Crumb[];
  children: ReactNode;
}

export default function Layout({ menu, project, group, base = [], children }: LayoutProps) {
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  useEffect(() => {
    const here = { menu, project, group };
    place.set(here);
    return () => place.set((x) => (x === here ? null : x));
  }, [menu, project, group]);
  return (
    <div className="app">
      <a className="skip" href="#content">{t("Skip to the content")}</a>
      <Topbar onMenu={() => setOpen(true)} project={project} group={group} />
      <div className="body">
        <Sidebar menu={menu} open={open} onClose={close} />
        <main id="content" className="content" tabIndex={-1}>
          <Breadcrumbs base={base} />
          {children}
        </main>
      </div>
    </div>
  );
}
