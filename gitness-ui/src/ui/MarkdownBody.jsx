import { useEffect, useMemo, useRef } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { t } from "../i18n";
import { renderMarkdown } from "../lib/markdown";
import { copy } from "./controls";

const jump = (root, hash) => root.querySelector(`#${CSS.escape(`user-content-${decodeURIComponent(hash.slice(1))}`)}`)?.scrollIntoView();

export default function MarkdownBody({ text, context }) {
  const ref = useRef(null);
  const navigate = useNavigate();
  const { hash } = useLocation();
  const key = JSON.stringify(context);
  const html = useMemo(() => ({ __html: renderMarkdown(text, key && JSON.parse(key)) }), [text, key]);

  useEffect(() => {
    for (const block of ref.current.querySelectorAll("pre.code-block")) {
      if (block.querySelector("button")) continue;
      const button = Object.assign(document.createElement("button"), { type: "button", className: "btn btn-default btn-sm copy", textContent: t("Copy") });
      button.onclick = () => copy(block.querySelector("code").textContent);
      block.append(button);
    }
  }, [html]);
  useEffect(() => {
    if (hash.length > 1) jump(ref.current, hash);
  }, [html, hash]);

  // The links inside the site don't reload it.
  const click = (e) => {
    const a = e.target.closest("a[href]");
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || a.target) return;
    const url = new URL(a.href);
    if (url.origin !== window.location.origin || /^\/(api|v1|uploads)\/|\/(uploads|raw|archive)\//.test(url.pathname)) return;
    e.preventDefault();
    navigate(url.pathname + url.search + url.hash);
  };
  return <div className="markdown" ref={ref} onClick={click} dangerouslySetInnerHTML={html} />;
}
