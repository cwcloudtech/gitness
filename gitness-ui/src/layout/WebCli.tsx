import { useEffect, useLayoutEffect, useState } from "react";
import { FiSlash, FiSquare, FiTerminal } from "react-icons/fi";
import { Code } from "../ide/shell/Code";
import { dim } from "../ide/shell/colors";
import type { Block } from "../ide/shell/console";
import { Screen } from "../ide/shell/Screen";
import { INTRO, Shell } from "../ide/shell/shell";
import { Workspace } from "../ide/workspace";
import { t } from "../i18n";
import { DEVELOPER, projectLevel } from "../lib/access";
import { session } from "../lib/session";
import { place } from "../lib/shortcuts";
import type { Project, User } from "../types";
import { Modal } from "../ui/controls";

/** Files which are only in this window: an empty project which the server doesn't have. */
const scratch = (user: User) => {
  const ws = new Workspace({ id: 0, path: "", path_with_namespace: "", empty_repo: true } as Project, user, "", true);
  ws.editable = true;
  return ws;
};

/** The terminal of the Web IDE, on the files of the project of the page, or on its own ones. */
class WebShell extends Shell {
  protected readonly use = "web_cli";
  private project?: Project;
  private opening?: Promise<void>;
  /** What the next command tells first. */
  private trouble = "";

  constructor(private user: User, leave: () => void) {
    super(scratch(user), 1);
    this.leave = leave;
    this.desk = { go: (branch) => this.go(branch), conflicts: () => {} };
  }

  get place() {
    return this.ws.project.id ? "The files are the ones of the project, with your changes of the Web IDE: a change is only sent by a commit." : "The files are only in this window: they go away with it.";
  }
  get prompt() {
    return this.ws.project.id ? super.prompt : { user: this.user.username, dir: super.prompt.dir };
  }
  protected env(): Record<string, string> {
    // Its files may be hidden from the user.
    return this.ws.project.id ? super.env() : this.project ? { GITNESS_PROJECT: this.project.path_with_namespace } : {};
  }
  // Its files are always read with its token.
  protected begin() {}
  protected release() {}

  protected async settle(block?: Block) {
    await this.opening;
    if (!block || !this.trouble) return;
    this.print(block, this.trouble);
    this.trouble = "";
  }

  /** The page has a project, or none. */
  start(project?: Project) {
    this.over = false;
    this.project = project;
    if (!this.history.length) {
      this.blocks = [];
      this.print(this.block(), INTRO + (project ? "" : dim("The files are only in this window. Open it from the page of a project to have its files and git.\n")));
    }
    if (project) this.go(project.default_branch || "main");
  }

  /** Opens a branch. told: why the other one didn't open. */
  private go(branch: string, told = "") {
    const { project, ws: left } = this;
    if (!project) return;
    const same = left.project.id === project.id;
    const ws = new Workspace({ ...project, empty_repo: same ? left.project.empty_repo : project.empty_repo }, this.user, branch, projectLevel(project, this.user) >= DEVELOPER);
    ws.api = this.api;
    this.ws = ws;
    if (!same) this.dir = "";
    this.opening = left.leave().then(() => ws.start()).then((conflicts) => {
      this.trouble = told + conflicts.map((x) => `CONFLICT: ${x} has also changed in ${branch}\n`).join("");
    }).catch((e: Error) => {
      if (this.ws !== ws || this.over) return undefined;
      if (same && !told) {
        this.go(left.branch, `${branch}: ${e.message}: back to ${left.branch}\n`);
        return this.opening;
      }
      this.ws = scratch(this.user);
      this.trouble = `The files of ${project.path_with_namespace} can't be read: ${e.message}\n`;
      return undefined;
    }).then(this.touch);
  }

  /** The page goes away, and may come back. */
  hide = () => {
    this.close();
    this.ws.keepDrafts();
  };

  /** Nothing asks for a token after it. */
  finish = () => {
    this.close();
    this.over = true;
    return this.ws.leave();
  };
}

const back = () => document.querySelector<HTMLElement>("#ide-shell")?.focus();

/** The CLI in a window. Its token ends when it closes. */
export default function WebCli({ onClose }: { onClose: () => void }) {
  const [shell] = useState(() => new WebShell(session.get().user!, onClose));
  const [group] = useState({ focus: true });
  const project = place.use()?.project;
  shell.version.use();
  shell.ws.version.use();
  // Before anything can be typed.
  useLayoutEffect(() => shell.start(project), [shell, project?.id]);
  useEffect(() => {
    back(); // the window took the focus when it opened
    window.addEventListener("pagehide", shell.hide);
    return () => {
      window.removeEventListener("pagehide", shell.hide);
      shell.finish();
    };
  }, [shell]);
  return (
    <Modal wide stay title={<span className="icon-line"><FiTerminal aria-hidden />{t("Web cli")}{project && <small className="muted">{project.path_with_namespace}</small>}</span>} onClose={onClose} actions={(
      <>
        {shell.busy && <button type="button" className="icon-btn" title={t("Stop")} aria-label={t("Stop")} onClick={() => { shell.stop(); back(); }}><FiSquare /></button>}
        <button type="button" className="icon-btn" title={t("Clear the terminal")} aria-label={t("Clear the terminal")} onClick={() => { shell.clear(); back(); }}><FiSlash /></button>
      </>
    )}>
      <div className="web-cli"><Screen shell={shell} group={group} code={Code} /></div>
    </Modal>
  );
}
