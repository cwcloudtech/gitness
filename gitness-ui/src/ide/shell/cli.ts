import type { FromCli, Input, Size, ToCli, Tool } from "./cli.worker";

export interface Around {
  env: Record<string, string>;
  /** What comes from a tube. */
  input: string | null;
  ready?: () => void;
  text: (text: string, error: boolean) => void;
  read?: (path: string) => Promise<Uint8Array | null>;
  /** Only for the CLI. */
  token?: string;
  /** Of the screen, for a program which may take it whole. */
  size?: Size;
  /** Opens a text in an editor. */
  edit?: (name: string, text: string) => Promise<{ text: string; saved: boolean }>;
}

/** The programs of a terminal: each one has its own worker, so that two terminals work at once. */
export class Cli {
  private worker?: Worker;
  private end?: (code: number) => void;
  /** The commands of the program which runs: they need a worker of their own. The free ones wait for the next command. */
  private running = new Map<number, Cli>();
  private free: Cli[] = [];

  /** Ends the command which runs. The next one starts the programs again, from the cache of the browser. */
  stop() {
    this.worker?.terminate();
    this.worker = undefined;
    this.leave();
    this.end?.(130);
  }

  private leave() {
    [...this.running.values(), ...this.free].forEach((x) => x.stop());
    this.running.clear();
    this.free = [];
  }

  /** Gives a key, or a size, to the program which has the whole screen. */
  press(press: Input, size: Size) {
    this.worker?.postMessage({ press, size } satisfies ToCli);
  }

  /** Runs a program with the token of the terminal. */
  run(tool: Tool, args: string[], out: Around) {
    return new Promise<number>((resolve) => {
      // By its name, nginx lets only this file run WebAssembly.
      const worker = (this.worker ??= new Worker(new URL("./cli.worker.ts", import.meta.url), { type: "module", name: "cli" }));
      const send = (m: ToCli) => worker.postMessage(m);
      const end = (this.end = (code: number) => {
        this.end = undefined;
        this.leave();
        resolve(code);
      });
      worker.onerror = (e) => {
        out.text(`${tool}: ${e.message || "it can't start"}\n`, true);
        this.worker = undefined;
        end(1);
      };
      const command = async (args: string[], id: number, screen: boolean) => {
        const cli = this.free.pop() ?? new Cli();
        this.running.set(id, cli);
        const { COLUMNS, ...env } = out.env;
        const code = await cli.run(tool, args, {
          env: screen ? out.env : env, input: null, token: out.token, read: out.read,
          text: (text, error) => (screen ? out.text(text, error) : send({ of: id, text })),
        });
        if (!this.running.delete(id)) return;
        this.free.push(cli);
        send({ of: id, code });
      };
      worker.onmessage = async ({ data }: MessageEvent<FromCli>) => {
        if ("ready" in data) out.ready?.();
        else if ("edit" in data) send({ edited: data.id, ...(await out.edit!(data.edit, data.text)) });
        else if ("command" in data) command(data.command, data.id, data.screen);
        else if ("stop" in data) this.running.get(data.stop)?.stop();
        else if ("text" in data) out.text(data.text, data.error);
        else if ("open" in data) send({ file: data.id, data: (await out.read?.(data.open).catch(() => null)) ?? null });
        else end(data.code);
      };
      const env: Record<string, string> = { GITNESS_URL: window.location.origin, HOME: "/", ...out.env, ...(out.token && { GITNESS_TOKEN: out.token }) };
      send({ run: { tool, args, env, input: out.input, size: out.size } });
    });
  }
}
