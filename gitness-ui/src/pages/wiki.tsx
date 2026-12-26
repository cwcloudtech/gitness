import { useState } from "react";
import { FiCopy } from "react-icons/fi";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { t } from "../i18n";
import { DEVELOPER } from "../lib/access";
import { api, enc } from "../lib/api";
import { encPath } from "../lib/format";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { Commit, WikiPage, With } from "../types";
import { Alert, Card, Empty, Failure, Loaded, PageHead, Skeleton, Time } from "../ui/bits";
import { Action, Button, copy } from "../ui/controls";
import { Form } from "../ui/form";
import { Markdown } from "../ui/Markdown";
import MarkdownEditor from "../ui/MarkdownEditor";
import type { Option } from "../ui/controls";
import type { ProjectPage } from "../routes";

/** A page with its text, which the lists don't have. */
type WikiText = With<WikiPage, { content: string }>;
type Version = Pick<Commit, "id" | "message" | "author_name" | "created_at"> & Partial<Pick<Commit, "short_id" | "committed_date">>;
interface Directory {
  pages: WikiPage[];
  dirs: Record<string, Directory>;
}

const HOME = "home";
const SIDEBAR = "_sidebar";
const spaced = (slug: string) => slug.replaceAll("-", " ");
const formats = (): Option[] => [["markdown", "Markdown"], ["rdoc", "RDoc"], ["asciidoc", "AsciiDoc"], ["org", "Org"]];

const Text = ({ page, project, name }: Pick<ProjectPage, "project" | "name"> & { page: WikiText }) => (page.format === "markdown"
  ? <Markdown text={page.content} context={{ project: name, projectId: project.id, wiki: true, dir: page.slug.split("/").slice(0, -1).join("/") }} />
  : <pre className="wiki-raw">{page.content}</pre>);

/** The pages by directory: {pages, dirs: {name: tree}}. */
const treeOf = (pages: WikiPage[]) => {
  const root: Directory = { pages: [], dirs: {} };
  for (const p of pages) {
    const parts = p.slug.split("/");
    let at = root;
    for (const dir of parts.slice(0, -1)) at = at.dirs[dir] ||= { pages: [], dirs: {} };
    at.pages.push(p);
  }
  return root;
};

const Tree = ({ tree, base, slug }: { tree: Directory; base: string; slug: string }) => (
  <ul className="wiki-tree">
    {tree.pages.map((p) => <li key={p.slug}><Link to={`${base}/${encPath(p.slug)}`} aria-current={p.slug === slug ? "page" : undefined}>{p.title}</Link></li>)}
    {Object.entries(tree.dirs).map(([dir, inside]) => <li key={dir}><span className="muted">{spaced(dir)}</span><Tree tree={inside} base={base} slug={slug} /></li>)}
  </ul>
);

const shownPages = (list: WikiPage[]) => list.filter((p) => p.slug !== SIDEBAR);

interface SideProps extends Pick<ProjectPage, "project" | "name"> {
  pages: WikiPage[];
  side?: WikiText;
  base: string;
  slug: string;
  can: boolean;
}
function Side({ pages, side, project, name, base, slug, can }: SideProps) {
  return (
    <aside className="side wiki-side" aria-label={t("Pages of the wiki")}>
      {side ? <Text page={side} project={project} name={name} /> : <Tree tree={treeOf(shownPages(pages))} base={base} slug={slug} />}
      <div className="actions">
        <Button small to={`${base}/pages`}>{t("View all pages")}</Button>
        {can && <Button small to={`${base}/${SIDEBAR}/edit`}>{side ? t("Edit custom sidebar") : t("Add custom sidebar")}</Button>}
      </div>
    </aside>
  );
}

interface EditorProps extends Pick<ProjectPage, "project" | "scope"> {
  page?: WikiText;
  title: string;
  base: string;
  reload: () => void;
}
function Editor({ page, title, project, scope, base, reload }: EditorProps) {
  const navigate = useNavigate();
  const [text, setText] = useState(page?.content || "");
  return (
    <Form values={{ title, format: page?.format || "markdown" }} submit={page ? t("Save changes") : t("Create page")} onCancel={() => navigate(-1)}
      onSubmit={async (form) => {
        if (!text.trim()) throw new Error(t("The content of the page is missing"));
        const saved = await (page ? api.put<WikiPage>(`${scope}/wikis/${enc(page.slug)}`, { ...form, content: text }) : api.post<WikiPage>(`${scope}/wikis`, { ...form, content: text }));
        reload();
        navigate(saved.slug === SIDEBAR ? base : `${base}/${encPath(saved.slug)}`);
      }}
      fields={(form) => [
        { name: "title", label: t("Title"), required: true, autoFocus: !page && !title, hint: t("A / puts the page in a directory, for example guides/install.") },
        { name: "format", label: t("Format"), type: "select", options: formats() },
        { name: "content", label: t("Content"), children: () => (form.format === "markdown"
          ? <MarkdownEditor value={text} onChange={setText} project={project} label={t("Content")} rows={18} placeholder="" />
          : <textarea className="mono" rows={18} value={text} aria-label={t("Content")} onChange={(e) => setText(e.target.value)} />) },
        { name: "message", label: t("Commit message"), placeholder: page ? `Update ${page.title}` : "" },
      ]} />
  );
}

function All({ pages, base }: { pages: WikiPage[]; base: string }) {
  return (
    <ul className="rows">
      {shownPages(pages).map((p) => <li className="row" key={p.slug}><div className="grow"><Link to={`${base}/${encPath(p.slug)}`}>{p.title}</Link>{p.slug.includes("/") && <div className="row-sub muted mono">{p.slug}</div>}</div></li>)}
    </ul>
  );
}

function History({ scope, base, page }: { scope: string; base: string; page: WikiPage }) {
  const versions = useApi<Version[]>(`${scope}/wikis/${enc(page.slug)}/versions`, { per_page: 100 });
  return (
    <Loaded from={versions}>
      {(list) => (
        <ul className="rows">
          {list.map((c) => (
            <li className="row" key={c.id}><div className="grow"><Link to={`${base}/${encPath(page.slug)}?version_id=${c.id}`}>{c.message}</Link><div className="row-sub muted">{c.author_name} · <Time at={c.created_at || c.committed_date} /></div></div><span className="mono muted">{c.short_id || c.id.slice(0, 8)}</span></li>
          ))}
        </ul>
      )}
    </Loaded>
  );
}

/** The address, after /-/wikis/: a page, or pages, new, page/edit, page/history. */
type Address = { view: "pages"; slug?: undefined } | { view: "new"; slug?: undefined } | { view: "page" | "edit" | "history"; slug: string };
const read = (rest: string): Address => {
  if (rest === "pages" || rest === "new") return { view: rest };
  const [, slug, view = "page"] = /^(.*?)(?:\/(edit|history))?$/.exec(rest)!;
  return { view: view as "page" | "edit" | "history", slug };
};

export function Wiki({ project, scope, at, name, level, rest = "" }: ProjectPage) {
  const base = `${at}/wikis`;
  const { view, slug } = read(rest);
  const [query] = useSearchParams();
  const version = query.get("version_id");
  const navigate = useNavigate();
  const list = useApi<WikiPage[]>(`${scope}/wikis`, { per_page: 100 });
  const pages = list.data;
  const exists = (s: string) => !!pages?.some((p) => p.slug === s);
  const current = useApi<WikiText>(slug && exists(slug) && `${scope}/wikis/${enc(slug)}`, { version });
  const side = useApi<WikiText>(exists(SIDEBAR) && `${scope}/wikis/${SIDEBAR}`);
  const page = current.data;
  const title = view === "new" ? t("New page") : view === "pages" ? t("Wiki pages") : page?.title || spaced((slug || HOME).split("/").pop()!);
  usePage([title, t("Wiki"), name], { crumbs: [[t("Wiki"), base], [title]], index: view === "page" && !version && project.visibility === "public" });
  if (!rest) return <Navigate to={`${base}/${HOME}`} replace />;
  if (list.error) return <Failure error={list.error} />;
  if (!pages) return <Skeleton />;
  const can = level >= DEVELOPER;
  const reload = () => {
    list.reload();
    side.reload();
    current.reload();
  };
  const edit = { project, scope, base, reload };
  const clone = project.http_url_to_repo?.replace(/\.git$/, ".wiki.git");
  const cloneButton = clone && <Button icon={FiCopy} title={clone} onClick={() => copy(`git clone ${clone}`)}>{t("Clone repository")}</Button>;
  if (view === "new") return <><PageHead title={title} />{can ? <Editor key="new" title={query.get("title") || ""} {...edit} /> : <Failure error={{ status: 403 }} />}</>;
  if (view === "pages") return <><PageHead title={title}>{cloneButton}{can && <Button kind="confirm" to={`${base}/new`}>{t("New page")}</Button>}</PageHead>{shownPages(pages).length ? <All pages={pages} base={base} /> : <Empty title={t("This wiki has no page yet")} />}</>;
  if (!exists(slug)) {
    if (view === "edit" && can) return <><PageHead title={title} /><Editor key={slug} title={slug} {...edit} /></>;
    const create = can && <Button kind="confirm" to={`${base}/new?title=${enc(spaced(slug))}`}>{slug === HOME ? t("Create your first page") : t("Create this page")}</Button>;
    return shownPages(pages).length
      ? <div className="with-side"><div><PageHead title={title} /><Empty title={slug === HOME ? t("This wiki has no home page") : t("This page doesn't exist")} action={create} /></div><Side {...{ pages, project, name, base, slug, can }} side={side.data} /></div>
      : <><PageHead title={t("Wiki")} /><Empty title={t("This wiki has no page yet")} action={create}>{t("A wiki keeps the documentation of the project next to its code.")}</Empty></>;
  }
  if (!page) return current.error ? <Failure error={current.error} /> : <Skeleton />;
  const url = `${base}/${encPath(slug)}`;
  if (view === "edit") return <><PageHead title={t("Edit page")} />{can ? <Editor key={slug} page={page} title={spaced(slug)} {...edit} /> : <Failure error={{ status: 403 }} />}</>;
  if (view === "history") return <><PageHead title={t("History of {name}", { name: page.title })}><Button to={url}>{t("Back to the page")}</Button></PageHead><History scope={scope} base={base} page={page} /></>;
  return (
    <>
      <PageHead title={page.title}>
        <Button to={`${url}/history`}>{t("Page history")}</Button>
        {cloneButton}
        {can && !version && <><Button to={`${url}/edit`}>{t("Edit")}</Button><Button kind="confirm" to={`${base}/new`}>{t("New page")}</Button>
          <Action confirm={t("The page {name} is deleted. Its history stays in the repository of the wiki.", { name: page.title })} confirmLabel={t("Delete page")} done={t("Page successfully deleted")} run={async () => { await api.del(`${scope}/wikis/${enc(slug)}`); list.reload(); navigate(`${base}/pages`); }}>{t("Delete")}</Action></>}
      </PageHead>
      {version && <Alert>{t("This is an old version of the page.")} <Link to={url}>{t("See the latest one")}</Link></Alert>}
      <div className="with-side">
        <Card><Text page={page} project={project} name={name} /></Card>
        <Side {...{ pages, project, name, base, slug, can }} side={side.data} />
      </div>
    </>
  );
}
