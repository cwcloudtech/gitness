import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { gzipSync } from "node:zlib";
import type { Plugin } from "vite";

/** Serves Pyodide, the Python of the Web IDE, from the interface: nothing comes from another site. */
export const pythonFiles = (): Plugin => {
  const from = dirname(createRequire(import.meta.url).resolve("pyodide/package.json"));
  const read = (name: string) => readFileSync(join(from, name));
  const { version } = JSON.parse(read("package.json").toString());
  // In /assets/, the browser keeps it.
  const at = `assets/python-${version}/`;
  let program: Buffer | undefined;
  const files: Record<string, { type: string; data: () => Buffer }> = {
    "pyodide.asm.js": { type: "text/javascript", data: () => read("pyodide.asm.mjs") },
    "pyodide.asm.wasm.gz": { type: "application/octet-stream", data: () => (program ??= gzipSync(read("pyodide.asm.wasm"), { level: 9 })) },
    "python_stdlib.zip": { type: "application/zip", data: () => read("python_stdlib.zip") },
  };
  return {
    name: "python-files",
    config: () => ({ define: { "import.meta.env.PYTHON_FILES": JSON.stringify(`/${at}`), "import.meta.env.PYTHON_INFO": JSON.stringify(JSON.parse(read("pyodide-lock.json").toString()).info) } }),
    configureServer: ({ middlewares }) => {
      middlewares.use((req, res, next) => {
        const file = req.url?.startsWith(`/${at}`) ? files[req.url.slice(at.length + 1).split("?")[0]] : undefined;
        if (!file) return next();
        res.setHeader("Content-Type", file.type);
        res.end(file.data());
      });
    },
    generateBundle() {
      if (this.environment.name !== "client") return;
      for (const [name, { data }] of Object.entries(files)) this.emitFile({ type: "asset", fileName: at + name, source: data() });
    },
  };
};
