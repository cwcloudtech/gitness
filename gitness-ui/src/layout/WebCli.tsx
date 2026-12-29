import { useEffect, useState } from "react";
import { FiSlash, FiSquare, FiTerminal } from "react-icons/fi";
import { yellow } from "../ide/shell/colors";
import { Console } from "../ide/shell/console";
import type { Block, Job } from "../ide/shell/console";
import { parse } from "../ide/shell/parse";
import { Screen } from "../ide/shell/Screen";
import { t } from "../i18n";
import { session } from "../lib/session";
import { place } from "../lib/shortcuts";
import type { Place } from "../lib/shortcuts";
import { Modal } from "../ui/controls";

const COMMANDS = ["gitness", "clear"];
/** The project of the page, which may still be loading when the window opens. */
const projectOf = (page: Place | null) => page?.project?.path_with_namespace;

/** A terminal which only has the CLI, and clear. */
class WebShell extends Console {
  protected readonly use = "web_cli";
  readonly prompt;

  constructor(user: string, leave: () => void) {
    super();
    this.prompt = { user, dir: "~" };
    this.leave = leave;
    this.print(this.block(), `Type ${yellow("gitness --help")} to start.\n`);
  }

  knows = (name: string) => COMMANDS.includes(name);
  protected env = (): Record<string, string> => {
    const project = projectOf(place.get());
    return project ? { GITNESS_PROJECT: project } : {};
  };

  async complete(line: string) {
    const words = line.trimStart().split(/\s+/);
    const from = line.length - words.at(-1)!.length;
    if (words.length === 1) return { from, found: COMMANDS.filter((x) => x.startsWith(words[0])) };
    return { from, found: words[0] === "gitness" ? await this.words(words) : [] };
  }

  protected async execute(line: string, block: Block, job: Job) {
    const print = (text: string) => !job.stopped && this.print(block, text);
    const fail = (text: string) => print(`\u001b[31m${text}\u001b[0m`);
    let code = 0;
    for (const { when, tube } of parse(line)) {
      if (job.stopped || (when === "&&" && code) || (when === "||" && !code)) continue;
      const [{ words, input, output }] = tube;
      if (tube.length > 1 || input || output) throw new Error("there are only gitness and clear here: the tubes and the files are in the terminal of the Web IDE");
      const [name, ...args] = words.map((x) => x.text);
      code = 0;
      if (name === "gitness") code = await this.cli("gitness", args, { input: null, out: print, err: fail });
      else if (name === "clear") this.clear();
      else {
        fail(`${name}: command not found, there are only gitness and clear\n`);
        code = 127;
      }
    }
  }
}

const back = () => document.querySelector<HTMLElement>("#ide-shell")?.focus();

/** The CLI in a window. Its token ends when it closes. */
export default function WebCli({ onClose }: { onClose: () => void }) {
  const [shell] = useState(() => new WebShell(session.get().user!.username, onClose));
  const [group] = useState({ focus: true });
  const project = projectOf(place.use());
  shell.version.use();
  useEffect(() => {
    back(); // the window took the focus when it opened
    window.addEventListener("pagehide", shell.close);
    return () => {
      window.removeEventListener("pagehide", shell.close);
      shell.close();
    };
  }, [shell]);
  return (
    <Modal wide stay title={<span className="icon-line"><FiTerminal aria-hidden />{t("Web cli")}{project && <small className="muted">{project}</small>}</span>} onClose={onClose} actions={(
      <>
        {shell.busy && <button type="button" className="icon-btn" title={t("Stop")} aria-label={t("Stop")} onClick={() => { shell.stop(); back(); }}><FiSquare /></button>}
        <button type="button" className="icon-btn" title={t("Clear the terminal")} aria-label={t("Clear the terminal")} onClick={() => { shell.clear(); back(); }}><FiSlash /></button>
      </>
    )}>
      <div className="web-cli"><Screen shell={shell} group={group} /></div>
    </Modal>
  );
}
