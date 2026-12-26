// Compares the texts of the interface with the dictionaries: node tools/check-i18n.mjs
import { readdirSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const dictionaries = {};
for (const lang of ["fr", "es", "it", "de", "ar", "zh", "ru"]) dictionaries[lang] = (await import(`../src/i18n/${lang}.ts`)).default;

const src = fileURLToPath(new URL("../src/", import.meta.url));
const read = (quoted) => (quoted[0] === '"' ? JSON.parse(quoted) : quoted.slice(1, -1).replace(/\\'/g, "'"));
const string = String.raw`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`;

const used = new Set();
for (const file of readdirSync(src, { recursive: true }).filter((f) => /\.tsx?$/.test(f) && !f.startsWith("i18n"))) {
  const code = readFileSync(src + file, "utf8");
  // Every text of a t(…): its first argument may choose between several ones.
  for (const [, args] of code.matchAll(/(?<![\w.])tn?\(((?:[^()"']|\([^()]*\)|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')*)\)/g))
    for (const [text] of args.replace(/\{[^{}]*\}$/, "").matchAll(new RegExp(string, "g"))) used.add(read(text));
}

const dynamic = new Set(["Public", "Internal", "Private"]);
const holes = (text) => (text.match(/\{\w+\}/g) || []).sort().join();
let failed = false;
for (const [lang, texts] of Object.entries(dictionaries)) {
  const categories = new Intl.PluralRules(lang).resolvedOptions().pluralCategories;
  const missing = [...used].filter((text) => !(text in texts));
  const unused = Object.keys(texts).filter((text) => !used.has(text) && !dynamic.has(text));
  const broken = Object.entries(texts).filter(([en, x]) => (typeof x === "string" ? [x] : Object.values(x)).some((text) => holes(en) !== holes(text))).map(([en]) => en);
  // A language may do without "many" when it's only for the millions (es, it, fr).
  const forms = Object.entries(texts).filter(([, x]) => typeof x === "object" && categories.some((c) => !(c in x) && (c !== "many" || categories.length > 3))).map(([en]) => en);
  for (const [title, list] of Object.entries({ missing, unused, "other variables": broken, "missing plurals": forms })) if (list.length) console.log(`${lang}, ${title}:\n${list.map((x) => JSON.stringify(x)).join("\n")}\n`);
  console.log(`${lang}: ${used.size} texts, ${missing.length} missing, ${unused.length} unused, ${broken.length} with other variables, ${forms.length} without all their plurals`);
  failed ||= missing.length + broken.length + forms.length > 0;
}
process.exit(failed ? 1 : 0);
