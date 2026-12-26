// Writes the types of the answers of the API, from the schemas which also make its documentation:
// node tools/make-types.mjs, or with --check to only compare.
import { readFileSync, writeFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const at = (path) => fileURLToPath(new URL(path, import.meta.url));
const source = process.env.GITNESS_SCHEMAS || at("../../gitness-api/internal/openapi/schemas.txt");
const target = at("../src/types/schemas.ts");

const names = { integer: "number", number: "number", boolean: "boolean", object: "Record<string, unknown>", any: "unknown" };
const typeOf = (kind) => {
  if (kind.endsWith("?")) return `${typeOf(kind.slice(0, -1))} | null`;
  if (kind.endsWith("[]")) {
    const item = typeOf(kind.slice(0, -2));
    return item.includes(" | ") ? `(${item})[]` : `${item}[]`;
  }
  if (kind.includes("|")) return kind.split("|").map((x) => JSON.stringify(x)).join(" | ");
  return names[kind] || (/^[A-Z]/.test(kind) ? kind : "string");
};

const blocks = readFileSync(source, "utf8").trim().split("\n\n").map((block) => {
  const [name, ...fields] = block.split("\n");
  const lines = fields.filter((x) => x.trim()).map((field) => {
    const [, key, kind, about = ""] = /^\s*(\S+)\s*(\S*)\s*(.*)$/.exec(field);
    const text = about.replace(/(^| )= .*$/, "").trim();
    return `${text ? `  /** ${text.replaceAll("*/", "* /")} */\n` : ""}  ${/^\w+$/.test(key) ? key : JSON.stringify(key)}: ${typeOf(kind || "object")};`;
  });
  return `export interface ${name.trim()} {\n${lines.join("\n")}\n}`;
});
const text = `// Made by tools/make-types.mjs from the schemas of the API: don't change it by hand.\n\n${blocks.join("\n\n")}\n`;

if (!process.argv.includes("--check")) writeFileSync(target, text);
else if (readFileSync(target, "utf8") !== text) {
  console.error("src/types/schemas.ts isn't up to date with the schemas of the API: run `pnpm run types`");
  process.exit(1);
}
