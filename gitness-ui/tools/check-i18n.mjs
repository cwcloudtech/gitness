// Compares the texts of the interface with the French dictionary: node tools/check-i18n.mjs
import { readdirSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import fr from "../src/i18n/fr.js";

const src = fileURLToPath(new URL("../src/", import.meta.url));
const read = (quoted) => (quoted[0] === '"' ? JSON.parse(quoted) : quoted.slice(1, -1).replace(/\\'/g, "'"));
const string = String.raw`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`;

const used = new Set();
for (const file of readdirSync(src, { recursive: true }).filter((f) => /\.jsx?$/.test(f) && !f.startsWith("i18n"))) {
  const code = readFileSync(src + file, "utf8");
  // Every text of a t(…): its first argument may choose between several ones.
  for (const [, args] of code.matchAll(/(?<![\w.])tn?\(((?:[^()"']|\([^()]*\)|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')*)\)/g))
    for (const [text] of args.replace(/\{[^{}]*\}$/, "").matchAll(new RegExp(string, "g"))) used.add(read(text));
}

const dynamic = new Set(["Public", "Internal", "Private"]);
const missing = [...used].filter((text) => !(text in fr));
const unused = Object.keys(fr).filter((text) => !used.has(text) && !dynamic.has(text));
const holes = (text) => (text.match(/\{\w+\}/g) || []).sort().join();
const broken = Object.entries(fr).filter(([en, text]) => holes(en) !== holes(text)).map(([en]) => en);

for (const [title, list] of Object.entries({ missing, unused, "other variables": broken })) if (list.length) console.log(`${title}:\n${list.map((x) => JSON.stringify(x)).join("\n")}\n`);
console.log(`${used.size} texts, ${missing.length} missing, ${unused.length} unused, ${broken.length} with other variables`);
process.exit(missing.length || broken.length ? 1 : 0);
