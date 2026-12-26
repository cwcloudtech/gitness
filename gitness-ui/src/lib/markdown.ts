import DOMPurify from "dompurify";
import { Marked } from "marked";
import type { TokenizerAndRendererExtension } from "marked";
import { emojis } from "./emoji";
import { encPath, slug } from "./format";
import { escapeHtml, highlight } from "./highlight";

const marked = new Marked({ gfm: true, breaks: false });

// GitLab's references: @user, #12, !34 and the hash of a commit. They need a project, except the users.
// A short hash has a digit and a letter: a number or a word isn't a commit.
const references: TokenizerAndRendererExtension = {
  name: "reference",
  level: "inline",
  start: (src) => src.match(/[\s(,](?:[@#!]\w|[0-9a-f]{7})/)?.index,
  tokenizer(src, tokens) {
    const m = /^([\s(,]?)(?:@([a-zA-Z0-9_][\w.-]*[a-zA-Z0-9_]|[a-zA-Z0-9_])|([#!])(\d+)|([0-9a-f]{40}|(?=[a-f]*\d)(?=\d*[a-f])[0-9a-f]{7,39}))(?![\w/-])/.exec(src);
    // Without a separator before it, it's only a reference at the start of the text.
    if (!m || (!m[1] && tokens.length)) return undefined;
    return { type: "reference", raw: m[0], before: m[1], user: m[2], kind: m[3], iid: m[4], sha: m[5] };
  },
  renderer({ before, user, kind, iid, sha }) {
    if (user) return `${before}<a href="/${user}">@${user}</a>`;
    if (sha) return project ? `${before}<a href="/${project}/-/commit/${sha}" title="${sha}"><code>${sha.slice(0, 8)}</code></a>` : `${before}${sha}`;
    return project ? `${before}<a href="/${project}/-/${kind === "#" ? "issues" : "merge_requests"}/${iid}">${kind}${iid}</a>` : `${before}${kind}${iid}`;
  },
};

let project = "";

marked.use({
  extensions: [references],
  renderer: {
    code({ text, lang }) {
      const language = (lang || "").split(/[\s:{]/)[0].toLowerCase();
      return `<pre class="code-block"${language === "mermaid" ? " data-mermaid" : ""}><code>${highlight(text, language)}</code></pre>\n`;
    },
    heading({ tokens, depth }) {
      const inside = this.parser.parseInline(tokens);
      const id = slug(inside.replace(/<[^>]+>|&[a-z0-9#]+;/g, ""));
      return `<h${depth} id="${escapeHtml(id)}">${inside}<a class="anchor" href="#${escapeHtml(id)}" aria-hidden="true" tabindex="-1">#</a></h${depth}>\n`;
    },
  },
});

const absolute = /^([a-z][a-z0-9+.-]*:|\/\/|\/|#)/i;

const join = (dir: string, path: string) => {
  const out: string[] = [];
  for (const part of [...dir.split("/"), ...path.split("/")]) {
    if (part === "..") out.pop();
    else if (part && part !== ".") out.push(part);
  }
  return out.join("/");
};

// [[Page]] and [[text|page]], as in the wikis of GitLab.
const wikiLinks = (text: string) => text.replace(/\[\[([^\]|\n]+)(?:\|([^\]\n]+))?\]\]/g, (_all, label: string, page: string = label) => `[${label}](/${encPath(page.trim().replaceAll(" ", "-"))})`);

/** What a text is about. */
export interface MarkdownContext {
  project?: string;
  projectId?: number;
  ref?: string;
  dir?: string;
  wiki?: boolean;
  line?: boolean;
}

/**
 * Safe HTML of a Markdown text. `context`: {project, projectId, ref, dir} resolves the relative links
 * and images, and the references. With `wiki`, the relative links go to the pages of the wiki.
 * With `line`, only the first paragraph, title or item is kept, without its blocks nor its images.
 */
export function renderMarkdown(text?: string | null, { project: path = "", projectId, ref, dir = "", wiki, line }: MarkdownContext = {}) {
  project = path;
  const source = (wiki ? wikiLinks(text || "") : text || "").replace(/(^|\s):([a-z0-9_+-]+):(?=\s|$|[.,!?])/g, (all: string, before: string, name: string) => (emojis[name] ? before + emojis[name] : all));
  const body = DOMPurify.sanitize(marked.parse(source, { async: false }), {
    RETURN_DOM: true,
    SANITIZE_NAMED_PROPS: true, // The ids get the "user-content-" prefix, as in GitLab.
    FORBID_TAGS: ["style", "form", "button", "textarea", "select", "iframe", "object", "embed", "video", "audio"],
    FORBID_ATTR: ["style", "srcset"],
  })!;
  // A text can't borrow the look of the site.
  for (const e of body.querySelectorAll("[class]")) if (!/^(hljs-[\w- ]+|code-block|anchor)$/.test(e.className)) e.removeAttribute("class");
  const local = (value: string) => decodeURIComponent(value.split(/[?#]/)[0]);
  for (const a of body.querySelectorAll<HTMLAnchorElement>("a[href]")) {
    const href = a.getAttribute("href")!;
    if (/^(https?:)?\/\//i.test(href)) {
      if (new URL(href, window.location.href).origin !== window.location.origin) {
        a.target = "_blank";
        a.rel = "noopener noreferrer nofollow";
      }
    } else if (href.startsWith("/uploads/") && path) a.setAttribute("href", `/${path}${href}`);
    else if (wiki && !absolute.test(href)) {
      const [page, hash] = href.split("#");
      a.setAttribute("href", `/${path}/-/wikis/${encPath(join(dir, local(page)).replace(/\.(md|markdown)$/, ""))}${hash ? `#${hash}` : ""}`);
    }
    else if (!absolute.test(href) && ref) {
      const hash = href.includes("#") ? href.slice(href.indexOf("#")) : "";
      a.setAttribute("href", `/${path}/-/blob/${encPath(ref)}/${encPath(join(dir, local(href)))}${hash}`);
    }
  }
  if (line) {
    for (const e of body.querySelectorAll("img, input, pre, .anchor")) e.remove();
    const first = [...body.querySelectorAll("p, li, h1, h2, h3, h4, h5, h6, td, th")].find((e) => e.textContent.trim());
    for (const e of first?.querySelectorAll("p, ul, ol, blockquote, table") || []) e.replaceWith(...(e.tagName === "P" ? e.childNodes : []));
    return first?.innerHTML || "";
  }
  for (const img of body.querySelectorAll<HTMLImageElement>("img[src]")) {
    const src = img.getAttribute("src")!;
    img.loading = "lazy";
    if (src.startsWith("/uploads/") && path) img.setAttribute("src", `/${path}${src}`);
    else if (!absolute.test(src) && ref) img.setAttribute("src", `/api/v4/projects/${projectId}/repository/files/${encodeURIComponent(join(dir, local(src)))}/raw?ref=${encodeURIComponent(ref)}`);
  }
  for (const box of body.querySelectorAll("input")) {
    if (box.type === "checkbox") box.disabled = true;
    else box.remove();
  }
  for (const table of body.querySelectorAll("table")) {
    const wrap = document.createElement("div");
    wrap.className = "table-scroll";
    table.replaceWith(wrap);
    wrap.append(table);
  }
  return body.innerHTML;
}
