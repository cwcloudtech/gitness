import { useEffect } from "react";
import { brandOf } from "./instance";
import { session } from "./session";
import { store } from "./store";

/** A step of the breadcrumbs: its name and its address. */
export type Crumb = [label: string, to?: string];
type Part = string | false | null | undefined;
interface Naming {
  crumbs?: Crumb[];
  description?: string | null;
  index?: boolean;
}

const HOME = "Git repositories, issues, merge requests and CI/CD";

/** What the current page gives to the layout: the breadcrumbs. */
export const page = store<{ crumbs: Crumb[] }>({ crumbs: [] });

/** The path of the project whose pages are on screen, for the chat button. */
export const project = store("");

const meta = (selector: string, attribute: string, value: string) => document.head.querySelector(selector)?.setAttribute(attribute, value);

/**
 * Names the page: the title of the tab, the breadcrumbs and the tags read by the search engines
 * and the social networks. `title` goes from the page to the project: ["Issues", "group/project"].
 */
export function usePage(title: Part | Part[], { crumbs = [], description, index = false }: Naming = {}) {
  const { config } = session.use();
  const SITE = brandOf(config).name;
  // Until the API answers, nothing is known: the page isn't to index.
  const open = index && config.noindex === false;
  const text = [title].flat().filter(Boolean).join(" · ");
  const trail = JSON.stringify(crumbs);
  useEffect(() => page.set({ crumbs: JSON.parse(trail) }), [trail]);
  useEffect(() => {
    const full = text ? `${text} · ${SITE}` : `${SITE} · ${HOME}`;
    const about = (description || `${text || HOME} · ${SITE}`).replace(/\s+/g, " ").slice(0, 200);
    const url = window.location.origin + window.location.pathname;
    document.title = full;
    meta('meta[name="description"]', "content", about);
    meta('meta[name="robots"]', "content", open ? "index, follow" : "noindex");
    meta('link[rel="canonical"]', "href", url);
    meta('meta[property="og:url"]', "content", url);
    for (const kind of ['property="og:', 'name="twitter:']) {
      meta(`meta[${kind}title"]`, "content", full);
      meta(`meta[${kind}description"]`, "content", about);
      meta(`meta[${kind}image"]`, "content", `${window.location.origin}/og-image.png`);
    }
  }, [text, description, open, SITE]);
}
