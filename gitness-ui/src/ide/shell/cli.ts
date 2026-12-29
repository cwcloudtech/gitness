import type { FromCli, ToCli, Tool } from "./cli.worker";

export interface Around {
  env: Record<string, string>;
  /** What comes from a tube. */
  input: string | null;
  ready?: () => void;
  text: (text: string, error: boolean) => void;
  read?: (path: string) => Promise<Uint8Array | null>;
  /** Only for the CLI. */
  token?: string;
}

/** The programs of a terminal: each one has its own worker, so that two terminals work at once. */
export class Cli {
  private worker?: Worker;
  private end?: (code: number) => void;

  /** Ends the command which runs. The next one starts the programs again, from the cache of the browser. */
  stop() {
    this.worker?.terminate();
    this.worker = undefined;
    this.end?.(130);
  }

  /** Runs a program with the token of the terminal. */
  run(tool: Tool, args: string[], out: Around) {
    return new Promise<number>((resolve) => {
      // By its name, nginx lets only this file run WebAssembly.
      const worker = (this.worker ??= new Worker(new URL("./cli.worker.ts", import.meta.url), { type: "module", name: "cli" }));
      const send = (m: ToCli) => worker.postMessage(m);
      const end = (this.end = (code: number) => {
        this.end = undefined;
        resolve(code);
      });
      worker.onerror = (e) => {
        out.text(`${tool}: ${e.message || "it can't start"}\n`, true);
        this.worker = undefined;
        end(1);
      };
      worker.onmessage = async ({ data }: MessageEvent<FromCli>) => {
        if ("ready" in data) out.ready?.();
        else if ("text" in data) out.text(data.text, data.error);
        else if ("open" in data) send({ file: data.id, data: (await out.read?.(data.open).catch(() => null)) ?? null });
        else end(data.code);
      };
      const env: Record<string, string> = { GITNESS_URL: window.location.origin, HOME: "/", ...out.env, ...(out.token && { GITNESS_TOKEN: out.token }) };
      send({ run: { tool, args, env, input: out.input } });
    });
  }
}
