import { useMemo } from "react";
import { loader } from "@monaco-editor/react";
import Worker from "monaco-editor/editor/editor.worker?worker";
import { lang } from "../i18n";
import type { Lang } from "../i18n";
import { look, theme } from "../lib/preferences";
import { more, withJsx } from "./monaco-languages";

const texts: Partial<Record<Lang, () => Promise<unknown>>> = {
  fr: () => import("monaco-editor/nls/lang/fr"), es: () => import("monaco-editor/nls/lang/es"), it: () => import("monaco-editor/nls/lang/it"),
  de: () => import("monaco-editor/nls/lang/de"), zh: () => import("monaco-editor/nls/lang/zh-cn"), ru: () => import("monaco-editor/nls/lang/ru"),
};

// Monaco reads its texts once, while it loads.
await texts[lang]?.();
const [monaco, { jsonDefaults }, { language: typescript, conf }] = await Promise.all([
  import("monaco-editor/editor/editor.api"),
  import("monaco-editor/languages/features/json/register"),
  import("monaco-editor/languages/definitions/typescript/typescript"),
  import("monaco-editor/features/register.all"),
  import("monaco-editor/basic-languages/monaco.contribution"),
]);

self.MonacoEnvironment = { getWorker: () => new Worker() };
// The colours only: many .json files have comments, and what checks them needs a worker of its own.
jsonDefaults.setModeConfiguration({ tokens: true });
// Without this, the loader takes Monaco from a CDN.
loader.config({ monaco });

const react = withJsx(typescript);
for (const { id, label, rules, comments } of [...more, ...react]) {
  if (!rules) continue;
  monaco.languages.register({ id, aliases: label ? [label] : undefined });
  monaco.languages.setMonarchTokensProvider(id, rules);
  if (react.some((x) => x.id === id)) monaco.languages.setLanguageConfiguration(id, conf);
  else if (comments) monaco.languages.setLanguageConfiguration(id, { comments, brackets: [["{", "}"], ["[", "]"], ["(", ")"]] });
}

const known = (name: string) => {
  const special = [...more, ...react].find((x) => x.names.test(name));
  if (special) return special.id;
  let best: { id?: string; length: number } = { length: 0 };
  for (const { id, extensions = [], filenames = [] } of monaco.languages.getLanguages()) {
    if (filenames.some((f) => f.toLowerCase() === name)) return id;
    const ext = extensions.find((e) => name.endsWith(e.toLowerCase()));
    if (ext && ext.length > best.length) best = { id, length: ext.length };
  }
  return best.id;
};

// The first line of a script tells what runs it.
const interpreters: [RegExp, string][] = [
  [/\b(ba|z|k|da|fi)?sh\b/, "shell"], [/\bpython/, "python"], [/\b(node|bun)\b/, "javascript"], [/\b(deno|tsx|ts-node)\b/, "typescript"], [/\bruby/, "ruby"], [/\bperl/, "perl"], [/\bphp/, "php"], [/\b(lua|luajit)\b/, "lua"], [/\bRscript\b/, "r"], [/\bpwsh\b/, "powershell"], [/\bgroovy\b/, "groovy"], [/\bmake\b/, "makefile"],
];

/** The language of Monaco for a file. A template (values.yaml.j2) has the one of what it makes. text helps when the name says nothing. */
export const languageOf = (path: string, text = "") => {
  const name = path.split("/").pop()!.toLowerCase();
  const found = known(name) || known(name.replace(/\.(j2|tpl|tmpl|erb|example|sample|dist|template)$/, ""));
  if (found) return found;
  const first = /^#!.*/.exec(text)?.[0];
  return (first && interpreters.find(([re]) => re.test(first))?.[1]) || (text.startsWith("<?xml") ? "xml" : "plaintext");
};

// Monaco wants six digits.
const long = (color: string) => color.trim().replace(/^#(.)(.)(.)$/, "#$1$1$2$2$3$3");

/** The theme of Monaco for the colors of the code: its own two, or one made from the ones of styles.css. */
const nameTheme = (shown: string, scheme: string) => {
  if (scheme === "white" || scheme === "dark") return scheme === "dark" ? "vs-dark" : "light";
  const css = getComputedStyle(document.documentElement);
  const color = (name: string) => long(css.getPropertyValue(`--${name}`));
  const dark = scheme === "none" ? shown === "dark" : /dark|monokai|dracula/.test(scheme);
  const parts: Record<string, string[]> = {
    code: ["", "delimiter", "operator"],
    "hl-key": ["keyword", "tag", "metatag", "constant"],
    "hl-str": ["string", "attribute.value", "regexp"],
    "hl-num": ["number"],
    "hl-com": ["comment"],
    "hl-fn": ["type", "predefined", "function"],
    "hl-var": ["attribute.name", "variable", "key", "annotation", "string.key.json", "namespace"],
  };
  const name = `${scheme}-${shown}`;
  monaco.editor.defineTheme(name, {
    base: dark ? "vs-dark" : "vs", inherit: false,
    rules: Object.entries(parts).flatMap(([from, tokens]) => tokens.map((token) => ({ token, foreground: color(from).slice(1) }))),
    colors: { "editor.background": color("c-bg"), "editor.foreground": color("code"), "editorLineNumber.foreground": color("c-num"), "editor.lineHighlightBorder": color("c-line") },
  });
  return name;
};

/** The theme to give to an editor. */
export const useMonacoTheme = () => {
  const shown = theme.use();
  const { code, codeDark } = look.use();
  const scheme = shown === "dark" ? codeDark : code;
  return useMemo(() => nameTheme(shown, scheme), [shown, scheme]);
};

export { monaco };
