import type { PublicAppearance } from "../types";
import { applyInstance } from "./preferences";
import { stored } from "./store";

// The CSS of the instance is known before the API answers: the colors don't flash.
const css = stored("css", "");
type Sheet = HTMLLinkElement & { ready?: Promise<void> };
let link: Sheet | undefined;

/** Loads the CSS of the instance, after all the others. Resolves once it's applied, or can't be. */
const applyCss = (href: string) => {
  if ((link?.getAttribute("href") || "") === href) return link?.ready;
  const old = link;
  link = undefined;
  if (!href) return old?.remove();
  const next: Sheet = Object.assign(document.createElement("link"), { rel: "stylesheet", href, id: "instance-css" });
  link = next;
  next.ready = new Promise<void>((resolve) => {
    next.onload = next.onerror = () => {
      old?.remove();
      resolve();
    };
    setTimeout(resolve, 2000); // a slow one doesn't keep the page blank
  });
  document.head.append(next);
  return next.ready;
};
if (css.get().startsWith("/v1/")) applyCss(css.get());

const applyIcon = (href: string | null) => {
  if (!href && !document.head.querySelector("link[data-instance]")) return;
  document.head.querySelectorAll('link[rel="icon"], link[rel="apple-touch-icon"]').forEach((x) => x.remove());
  document.head.append(Object.assign(document.createElement("link"), { rel: "icon", href: href || "/favicon.ico" }));
  document.head.querySelector<HTMLLinkElement>('link[rel="icon"]')!.dataset.instance = "";
};

/** What an administrator chose for everyone: the default theme, the icon and the CSS. */
export const showInstance = (appearance?: PublicAppearance) => {
  if (!appearance) return undefined; // the API doesn't answer: what is there stays
  applyInstance(appearance);
  applyIcon(appearance.favicon);
  css.set(appearance.css);
  return applyCss(appearance.css);
};

let draft: HTMLStyleElement | undefined;
/** Shows a CSS which isn't saved, in this page only. null goes back to the saved one. */
export const previewCss = (text: string | null) => {
  if (link) link.disabled = text !== null;
  if (text === null) {
    draft?.remove();
    draft = undefined;
    return;
  }
  draft ||= document.createElement("style");
  draft.textContent = text;
  document.head.append(draft);
};

/** The name and the logos of the instance, or gitness's own. */
export const brandOf = ({ appearance: a = {} }: { appearance?: Partial<PublicAppearance> }) => {
  const own = a.header_logo || a.logo;
  // A logo often has its name in it.
  return { name: a.title || "gitness", text: a.title || (own ? "" : "gitness"), small: own || "/icon-192.png", large: a.logo || a.header_logo || "/logo.png" };
};
