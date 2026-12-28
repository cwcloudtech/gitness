import { useState } from "react";
import { VscAdd, VscCheck, VscDiscard, VscGitPullRequest, VscGoToFile, VscRemove } from "react-icons/vsc";
import { Link } from "react-router-dom";
import { t, tn } from "../i18n";
import { ApiError, api, enc } from "../lib/api";
import type { MergeRequest } from "../types";
import { Button, Select } from "../ui/controls";
import { FileIcon } from "../ui/FileIcon";
import { attempt, toast } from "../ui/toast";
import { dirOf, nameOf } from "./workspace";
import type { Change, Workspace } from "./workspace";

/** What is typed for the next commit: it stays while another view is on screen. */
export interface Form {
  message: string;
  how: "direct" | "other";
  branch: string;
  request: boolean;
}
interface ChangesProps {
  ws: Workspace;
  form: Form;
  setForm: (change: Partial<Form>) => void;
  onDiscard: (list: Change[]) => void;
  onConflicts: (paths: string[]) => void;
}

export const proposed = (ws: Workspace) => `${ws.user.username}-${ws.branch}-patch-${String(Date.now()).slice(-5)}`.replace(/[^\w./-]+/g, "-");

/** The message when none is typed. */
const usual = (list: Change[]) => {
  if (list.length !== 1) return `Update ${list.length} files`;
  const [{ state, path, from }] = list;
  return state === "R" ? `Rename ${nameOf(from!)} to ${nameOf(path)}` : `${{ A: "Add", M: "Update", D: "Delete" }[state]} ${nameOf(path)}`;
};

interface Done {
  id: string;
  branch: string;
  target?: string;
  iid?: number;
}

export function Changes({ ws, form, setForm, onDiscard, onConflicts }: ChangesProps) {
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState<Done | null>(null);
  const { project } = ws;
  const at = `/${project.path_with_namespace}/-`;
  const changes = ws.changes();
  const staged = changes.filter((x) => ws.staged.has(x.path));
  const others = changes.filter((x) => !ws.staged.has(x.path));
  const direct = ws.isBranch && ws.canPush;
  const how = direct ? form.how : "other";
  const requests = !project.empty_repo && project.merge_requests_enabled !== false;
  const chosen = staged.length ? staged : changes;

  const request = async (source: string, target: string, title: string) => {
    const mr = await api.post<MergeRequest>(`/projects/${project.id}/merge_requests`, { source_branch: source, target_branch: target, title, remove_source_branch: true });
    return mr.iid;
  };
  const commit = async () => {
    const message = form.message.trim() || usual(chosen);
    const from = ws.branch;
    const other = how === "other";
    const branch = other ? form.branch.trim() : from;
    if (!branch) throw new Error(t("The name of the branch is missing"));
    if (other && await ws.hasBranch(branch)) throw new Error(t("{name} already exists", { name: branch }));
    if (!other) {
      const conflicts = await ws.sync();
      if (conflicts?.length) return onConflicts(conflicts);
      // Someone else has made the same changes.
      if (!ws.changes().length) return undefined;
    }
    const target = ws.isBranch ? from : project.default_branch;
    const made = await ws.commit(message, branch);
    const result: Done = { id: made.id, branch, target: branch === target ? project.default_branch : target };
    setDone(result);
    setForm({ message: "", how: "direct", branch: proposed(ws) });
    if (other && requests && form.request) {
      try {
        setDone({ ...result, iid: await request(branch, target, message.split("\n")[0]) });
      } catch (e) {
        // The commit is made: what is left is its merge request, which the link opens.
        toast.error(e);
      }
    }
    return undefined;
  };
  const go = async () => {
    if (busy || !chosen.length || !ws.editable) return;
    setBusy(true);
    await attempt(async () => {
      try {
        await commit();
      } catch (e) {
        // Pushed by someone else in the meantime.
        const conflicts = e instanceof ApiError && e.status === 400 ? await ws.sync() : null;
        if (!conflicts?.length) throw e;
        onConflicts(conflicts);
      }
    }, "");
    setBusy(false);
  };

  const line = (x: Change, on: boolean) => {
    const button = (label: string, Icon: typeof VscAdd, run: () => unknown) => <button type="button" className="icon-btn" title={label} aria-label={`${label}: ${x.path}`} onClick={run}><Icon /></button>;
    return (
      <li key={x.path} className={`ide-row state-${x.state}`}>
        <button type="button" className="ide-open" title={x.from && x.from !== x.path ? `${x.from} → ${x.path}` : x.path} onClick={() => attempt(() => ws.compare(x), "")}><FileIcon path={x.path} /><span className="ide-name">{nameOf(x.path)}</span><small className="ellipsis">{dirOf(x.path)}</small></button>
        <span className="ide-actions">
          {x.doc && button(t("Open the file"), VscGoToFile, () => attempt(() => ws.open(x.path, { kept: true }), ""))}
          {button(t("Discard the changes"), VscDiscard, () => onDiscard([x]))}
          {on ? button(t("Unstage"), VscRemove, () => ws.stage([x.path], false)) : button(t("Stage"), VscAdd, () => ws.stage([x.path], true))}
        </span>
        <span className="ide-state" title={{ A: t("Added"), M: t("Modified"), R: t("Renamed"), D: t("Deleted") }[x.state]}>{x.state}</span>
      </li>
    );
  };
  const part = (title: string, list: Change[], on: boolean) => !!list.length && (
    <section>
      <div className="ide-part">
        <h3 className="grow">{title}</h3>
        {!on && <button type="button" className="icon-btn" title={t("Discard all the changes")} aria-label={t("Discard all the changes")} onClick={() => onDiscard(list)}><VscDiscard /></button>}
        <button type="button" className="icon-btn" title={on ? t("Unstage everything") : t("Stage everything")} aria-label={on ? t("Unstage everything") : t("Stage everything")} onClick={() => ws.stage(list.map((x) => x.path), !on)}>{on ? <VscRemove /> : <VscAdd />}</button>
        <span className="count">{list.length}</span>
      </div>
      <ul>{list.map((x) => line(x, on))}</ul>
    </section>
  );

  return (
    <>
      <header><h2 className="grow">{t("Source control")}</h2></header>
      {!ws.editable ? <p className="ide-note">{project.archived ? t("This project is archived: it can only be read.") : t("You can read this project. To change it, you need the Developer role.")}</p> : (
        <form className="ide-commit" onSubmit={(e) => { e.preventDefault(); go(); }}>
          <textarea id="ide-message" rows={3} value={form.message} placeholder={chosen.length ? usual(chosen) : t("Commit message")} aria-label={t("Commit message")} onChange={(e) => setForm({ message: e.target.value })}
            onKeyDown={(e) => { if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) { e.preventDefault(); go(); } }} />
          {direct && !project.empty_repo && <Select value={how} aria-label={t("Where to commit")} onChange={(v) => setForm({ how: v })} options={[["direct", t("Commit to {branch}", { branch: ws.branch })], ["other", t("Commit to a new branch")]]} />}
          {!direct && <p className="ide-note">{ws.isBranch ? t("{branch} is protected: the commit goes to a new branch.", { branch: ws.branch }) : t("{ref} isn't a branch: the commit goes to a new one.", { ref: ws.branch })}</p>}
          {how === "other" && <>
            <input className="mono" value={form.branch} aria-label={t("New branch")} placeholder={t("New branch")} spellCheck={false} onChange={(e) => setForm({ branch: e.target.value })} />
            {requests && <label className="check"><input type="checkbox" checked={form.request} onChange={(e) => setForm({ request: e.target.checked })} /> <span>{t("Create a merge request")}</span></label>}
          </>}
          <Button kind="confirm" type="submit" icon={VscCheck} busy={busy} disabled={!chosen.length}>{staged.length ? tn(staged.length, "Commit {n} staged file", "Commit {n} staged files") : t("Commit")}</Button>
        </form>
      )}
      {done && (
        <p className="ide-done" role="status">
          <span><VscCheck aria-hidden /> <Link to={`${at}/commit/${done.id}`} target="_blank" className="mono">{done.id.slice(0, 8)}</Link> → <span className="mono">{done.branch}</span></span>
          {done.iid ? <Link to={`${at}/merge_requests/${done.iid}`} target="_blank"><VscGitPullRequest aria-hidden /> {t("Merge request")} !{done.iid}</Link>
            : requests && done.target && done.target !== done.branch && <Link to={`${at}/merge_requests/new?source_branch=${enc(done.branch)}&target_branch=${enc(done.target)}`} target="_blank"><VscGitPullRequest aria-hidden /> {t("Create merge request")}</Link>}
        </p>
      )}
      <div className="ide-changes">
        {part(t("Staged changes"), staged, true)}
        {part(t("Changes"), others, false)}
        {ws.editable && !changes.length && <p className="ide-note">{t("No changes. What you change is kept in this browser until you commit it.")}</p>}
      </div>
    </>
  );
}
