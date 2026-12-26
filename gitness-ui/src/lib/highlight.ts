import hljs from "highlight.js/lib/common";
import dart from "highlight.js/lib/languages/dart";
import dockerfile from "highlight.js/lib/languages/dockerfile";
import groovy from "highlight.js/lib/languages/groovy";
import nginx from "highlight.js/lib/languages/nginx";
import powershell from "highlight.js/lib/languages/powershell";
import properties from "highlight.js/lib/languages/properties";
import scala from "highlight.js/lib/languages/scala";

Object.entries({ dart, dockerfile, groovy, nginx, powershell, properties, scala }).forEach(([name, language]) => hljs.registerLanguage(name, language));

// Without a prototype: a file can be called "constructor".
const names: Record<string, string | undefined> = Object.assign(Object.create(null), { dockerfile: "dockerfile", makefile: "makefile", "nginx.conf": "nginx", jenkinsfile: "groovy", gemfile: "ruby", rakefile: "ruby", "go.mod": "go", ".env": "properties" });
const extensions: Record<string, string | undefined> = Object.assign(Object.create(null), { tf: "ini", hcl: "ini", vue: "xml", svelte: "xml", mjs: "javascript", cjs: "javascript", mts: "typescript", env: "properties", conf: "nginx", ps1: "powershell", lock: "yaml", gradle: "groovy" });

export const languageOf = (path: string) => {
  const name = path.split("/").pop()!.toLowerCase();
  if (name.startsWith("dockerfile")) return "dockerfile";
  const ext = names[name] || extensions[name.split(".").pop()!] || name.split(".").pop()!;
  return hljs.getLanguage(ext) ? ext : null;
};

export const escapeHtml = (text: string) => text.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);

/** HTML of a piece of code. highlight.js escapes the code itself. */
export const highlight = (code: string, language?: string | null) => {
  if (!language || !hljs.getLanguage(language) || code.length > 500000) return escapeHtml(code);
  return hljs.highlight(code, { language, ignoreIllegals: true }).value;
};

/** The same, line by line: the tags open at the end of a line are closed, then opened again on the next one. */
export const highlightLines = (code: string, language?: string | null) => {
  let open: string[] = [];
  return highlight(code, language).split("\n").map((line) => {
    const before = open.join("");
    for (const tag of line.match(/<span[^>]*>|<\/span>/g) || []) open = tag === "</span>" ? open.slice(0, -1) : [...open, tag];
    return before + line + "</span>".repeat(open.length);
  });
};
