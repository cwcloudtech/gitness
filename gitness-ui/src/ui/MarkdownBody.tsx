import { useEffect, useMemo, useRef } from "react";
import type { MouseEvent } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { renderMarkdown } from "../lib/markdown";
import type { MarkdownContext } from "../lib/markdown";
import { theme } from "../lib/preferences";
import { copy } from "./controls";

const jump = (root: Element, hash: string) => root.querySelector(`#${CSS.escape(`user-content-${decodeURIComponent(hash.slice(1))}`)}`)?.scrollIntoView();

export default function MarkdownBody({ text, context }: { text?: string | null; context?: MarkdownContext }) {
  const ref = useRef<HTMLDivElement>(null);
  const navigate = useNavigate();
  const { hash } = useLocation();
  const dark = theme.use() === "dark";
  const key = JSON.stringify(context);
  const html = useMemo(() => ({ __html: renderMarkdown(text, key && JSON.parse(key)) }), [text, key]);

  useEffect(() => {
    for (const block of ref.current!.querySelectorAll("pre.code-block")) {
      if (block.querySelector("button")) continue;
      const button = Object.assign(document.createElement("button"), { type: "button", className: "btn btn-default btn-sm copy", textContent: t("Copy") });
      button.onclick = () => copy(block.querySelector("code")!.textContent!);
      block.append(button);
    }
  }, [html]);
  // The diagrams, whose library is only loaded with the first one. The source stays when it's wrong.
  useEffect(() => {
    let stopped = false;
    for (const block of ref.current!.querySelectorAll<HTMLElement>("pre[data-mermaid]")) {
      const place = block.previousElementSibling?.matches(".mermaid-view") ? block.previousElementSibling : null;
      import("../lib/mermaid").then(({ draw }) => draw(block.querySelector("code")!.textContent!, dark)).then((svg) => {
        if (stopped) return;
        const view = place || Object.assign(document.createElement("div"), { className: "mermaid-view" });
        view.innerHTML = svg;
        if (!place) block.before(view);
        block.hidden = true;
      }).catch((e) => {
        if (!stopped) block.title = t("This diagram can't be drawn: {error}", { error: e.message });
      });
    }
    return () => void (stopped = true);
  }, [html, dark]);
  useEffect(() => {
    if (hash.length > 1) jump(ref.current!, hash);
  }, [html, hash]);

  // The links inside the site don't reload it.
  const click = (e: MouseEvent) => {
    const a = (e.target as Element).closest<HTMLAnchorElement>("a[href]");
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || a.target) return;
    const url = new URL(a.href);
    if (url.origin !== window.location.origin || /^\/(api|v1|uploads)\/|\/(uploads|raw|archive)\//.test(url.pathname)) return;
    e.preventDefault();
    navigate(url.pathname + url.search + url.hash);
  };
  if (context?.line) return <span dir="auto" ref={ref} onClick={click} dangerouslySetInnerHTML={html} />;
  return <div className="markdown" dir="auto" ref={ref} onClick={click} dangerouslySetInnerHTML={html} />;
}
