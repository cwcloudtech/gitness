import { loader } from "@monaco-editor/react";
import Worker from "monaco-editor/editor/editor.worker?worker";
import { lang } from "../i18n";
import type { Lang } from "../i18n";

const texts: Partial<Record<Lang, () => Promise<unknown>>> = {
  fr: () => import("monaco-editor/nls/lang/fr"), es: () => import("monaco-editor/nls/lang/es"), it: () => import("monaco-editor/nls/lang/it"),
  de: () => import("monaco-editor/nls/lang/de"), zh: () => import("monaco-editor/nls/lang/zh-cn"), ru: () => import("monaco-editor/nls/lang/ru"),
};

// Monaco reads its texts once, while it loads.
await texts[lang]?.();
const [monaco, { jsonDefaults }] = await Promise.all([
  import("monaco-editor/editor/editor.api"),
  import("monaco-editor/languages/features/json/register"),
  import("monaco-editor/features/register.all"),
  import("monaco-editor/basic-languages/monaco.contribution"),
]);

self.MonacoEnvironment = { getWorker: () => new Worker() };
// The colours only: many .json files have comments, and what checks them needs a worker of its own.
jsonDefaults.setModeConfiguration({ tokens: true });
// Without this, the loader takes Monaco from a CDN.
loader.config({ monaco });

// What Monaco has no language for, or doesn't know the name of.
const more: [RegExp, string][] = [
  [/^(docker|container)file(\.|$)/, "dockerfile"],
  [/^go\.(mod|sum|work)$/, "go"],
  [/^(makefile|gnumakefile|\.(bash|zsh|ksh)\w*|\.profile|\.envrc)$|\.(mk|zsh|ksh|fish)$/, "shell"],
  [/^jenkinsfile|\.(groovy|gradle)$/, "java"],
  [/^\.env(\.|$)|^(cargo|poetry|uv)\.lock$|^\.(\w*ignore|npmrc)$|\.(toml|conf|cfg|env|service|tfstate\.backup)$/, "ini"],
  [/\.(vue|svelte|astro)$/, "html"],
  [/^composer\.lock$|\.(jsonc|json5|webmanifest|ipynb|tfstate|map)$/, "json"],
];

const known = (name: string) => {
  const special = more.find(([re]) => re.test(name));
  if (special) return special[1];
  let best: { id?: string; length: number } = { length: 0 };
  for (const { id, extensions = [], filenames = [] } of monaco.languages.getLanguages()) {
    if (filenames.some((f) => f.toLowerCase() === name)) return id;
    const ext = extensions.find((e) => name.endsWith(e.toLowerCase()));
    if (ext && ext.length > best.length) best = { id, length: ext.length };
  }
  return best.id;
};

/** The language of Monaco for a file. A template (values.yaml.j2) has the one of what it makes. */
export const languageOf = (path: string) => {
  const name = path.split("/").pop()!.toLowerCase();
  return known(name) || known(name.replace(/\.(j2|tpl|tmpl|erb|example|sample|dist|template)$/, "")) || "plaintext";
};
