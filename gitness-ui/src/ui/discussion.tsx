import { useCallback, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { FiCheckCircle, FiEdit2, FiGitCommit, FiLink, FiTrash2 } from "react-icons/fi";
import { Link, useLocation } from "react-router-dom";
import { t, tn } from "../i18n";
import { DEVELOPER, MAINTAINER } from "../lib/access";
import type { Me } from "../lib/access";
import { api, getAll } from "../lib/api";
import type { Problem } from "../lib/api";
import { useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import type * as Api from "../types";
import type { AIConnection, Label, UserSummary, With } from "../types";
import { Avatar, Badge, Failure, Skeleton, Time } from "./bits";
import { Action, Button, copy, Select } from "./controls";
import { Markdown } from "./Markdown";
import MarkdownEditor from "./MarkdownEditor";
import type { EditorProject } from "./MarkdownEditor";
import { Reactions } from "./reactions";
import type { Award } from "./reactions";
import { WithSuggestions } from "./suggestions";
import type { SuggestedChange } from "./suggestions";
import { doneText } from "./done";
import { attempt } from "./toast";

/** The line of a diff which a comment is about. */
export interface Position {
  base_sha: string;
  start_sha: string;
  head_sha: string;
  old_path: string;
  new_path: string;
  position_type: string;
  old_line: number | null;
  new_line: number | null;
}
export type Note = With<Api.Note, {
  author: UserSummary | null;
  award_emoji?: Award[];
  /** Of a note which can be resolved. */
  resolved?: boolean;
  resolved_by?: UserSummary | null;
  resolved_at?: string | null;
  /** Of a note on a line of a diff. */
  commit_id?: string | null;
  position?: Position | null;
  suggestions?: SuggestedChange[];
}>;
export type Discussion = With<Api.Discussion, { notes: Note[]; resolved?: boolean }>;
/** What useDiscussions gives. */
export interface Talk {
  path: string;
  list?: Discussion[];
  error?: Problem;
  reload: () => Promise<void>;
}
/** Sends the text of a comment. */
export type Send = (text: string) => unknown;
/** Runs a Send with the text of the form, which is then empty. */
export type RunSend = (send: Send) => Promise<void>;

/** The discussions of an issue, a merge request or a commit, read again every 20 seconds. */
export function useDiscussions(path: string): Talk {
  const [state, setState] = useState<Partial<Omit<Talk, "reload">>>({});
  const reload = useCallback(() => getAll<Discussion>(`${path}/discussions`).then((list) => setState({ path, list }), (error) => setState((s) => (s.path === path && s.list ? s : { path, error }))), [path]);
  useEffect(() => {
    reload();
    const timer = setInterval(() => document.visibilityState === "visible" && reload(), 20000);
    return () => clearInterval(timer);
  }, [reload]);
  return { path, list: state.path === path ? state.list : undefined, error: state.path === path ? state.error : undefined, reload };
}

interface CommentFormProps {
  project?: EditorProject | null;
  onSend: Send;
  onCancel?: () => void;
  submit?: string;
  initial?: string;
  autoFocus?: boolean;
  extra?: (run: RunSend, busy: boolean, text: string) => ReactNode;
  rows?: number;
  line?: string;
}
/** A comment being written. `actions`: more buttons, given the text and the sending function. */
export function CommentForm({ project, onSend, onCancel, submit = t("Comment"), initial = "", autoFocus, extra, rows, line }: CommentFormProps) {
  const [text, setText] = useState(initial);
  const [busy, setBusy] = useState(false);
  const run: RunSend = async (send) => {
    if (busy || !text.trim()) return;
    setBusy(true);
    const res = await attempt(() => send(text), doneText(submit));
    setBusy(false);
    if (res) setText("");
  };
  return (
    <div className="comment-form">
      <MarkdownEditor value={text} onChange={setText} project={project} onSubmit={() => run(onSend)} autoFocus={autoFocus} rows={rows} line={line} />
      <div className="actions">
        <Button kind="confirm" busy={busy || !text.trim()} onClick={() => run(onSend)}>{submit}</Button>
        {extra?.(run, busy, text)}
        {onCancel && <Button onClick={onCancel}>{t("Cancel")}</Button>}
      </div>
    </div>
  );
}

interface ThreadProps {
  thread: Discussion;
  talk: Talk;
  project?: EditorProject | null;
  /** The path of the project. */
  name: string;
  user: Me;
  level: number;
  /** What the thread is about, in its head. */
  where?: ReactNode;
}
function Note({ note, thread, talk, project, name, user, level }: Omit<ThreadProps, "where"> & { note: Note }) {
  const [editing, setEditing] = useState(false);
  const { hash } = useLocation();
  const id = `note_${note.id}`;
  const at = `${talk.path}/discussions/${thread.id}/notes/${note.id}`;
  const mine = user && (user.id === note.author?.id || level >= MAINTAINER);
  return (
    <article className={`note${hash === `#${id}` ? " picked" : ""}`} id={id}>
      <Avatar of={note.author} size={32} />
      <div className="grow">
        <header>
          <Link to={`/${note.author?.username}`}><strong>{note.author?.name}</strong></Link> <span className="muted">@{note.author?.username} · <Time at={note.created_at} />{note.updated_at > note.created_at && !note.system && note.updated_at.slice(0, 19) !== note.created_at.slice(0, 19) && ` · ${t("edited")}`}</span>
          {note.internal && <Badge kind="warning">{t("Internal note")}</Badge>}
          <span className="push" />
          <Button small kind="ghost" icon={FiLink} title={t("Copy link")} aria-label={t("Copy link")} onClick={() => copy(`${window.location.href.split("#")[0]}#${id}`)} />
          {mine && <Button small kind="ghost" icon={FiEdit2} title={t("Edit comment")} aria-label={t("Edit comment")} onClick={() => setEditing(!editing)} />}
          {mine && <Action small kind="ghost" icon={FiTrash2} title={t("Delete comment")} aria-label={t("Delete comment")} confirm={t("This comment is deleted.")} confirmLabel={t("Delete comment")} run={async () => { await api.del(at); await talk.reload(); }} />}
        </header>
        {editing ? <CommentForm initial={note.body} submit={t("Save comment")} project={project} autoFocus onCancel={() => setEditing(false)} onSend={async (body) => { await api.put(at, { body }); await talk.reload(); setEditing(false); }} />
          : <WithSuggestions note={note} reload={talk.reload} context={{ project: name, projectId: project?.id }} />}
        {note.award_emoji && !editing && <Reactions path={`${talk.path}/notes/${note.id}/award_emoji`} list={note.award_emoji} reload={talk.reload} user={user} />}
      </div>
    </article>
  );
}

/** GitLab writes the labels of the system notes as ~id. */
function SystemNote({ note, labels, name }: { note: Note; labels: Label[]; name: string }) {
  const text = note.body.replace(/~(\d+)/g, (all, id) => {
    const label = labels.find((l) => l.id === Number(id));
    return label ? `**${label.name}**` : all;
  });
  return <li className="system-note" id={`note_${note.id}`}><FiGitCommit aria-hidden /><div><strong>{note.author?.name}</strong> <Markdown text={text} context={{ project: name }} /> <span className="muted"><Time at={note.created_at} /></span></div></li>;
}

export function Thread({ thread, talk, project, name, user, level, where }: ThreadProps) {
  const [replying, setReplying] = useState(false);
  const resolvable = thread.notes.some((n) => n.resolvable);
  const resolved = resolvable && thread.notes.every((n) => !n.resolvable || n.resolved);
  const [open, setOpen] = useState(!resolved);
  const send = async (body: string) => {
    await api.post(`${talk.path}/discussions/${thread.id}/notes`, { body });
    await talk.reload();
    setReplying(false);
  };
  const resolve = async () => {
    await api.put(`${talk.path}/discussions/${thread.id}`, { resolved: !resolved });
    await talk.reload();
    setOpen(resolved);
  };
  const props = { thread, talk, project, name, user, level };
  if (thread.individual_note && !resolvable) return <div className="thread"><Note note={thread.notes[0]} {...props} /></div>;
  return (
    <div className={`thread${resolved ? " resolved" : ""}`}>
      {(where || resolved) && (
        <header className="thread-head">
          {where}
          {resolved && <><Badge kind="success" icon={FiCheckCircle}>{t("Resolved")}</Badge><button type="button" className="link" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? t("Hide thread") : t("Show thread")}</button></>}
        </header>
      )}
      {open && thread.notes.map((n) => <Note key={n.id} note={n} {...props} />)}
      {open && user && (
        <div className="thread-foot">
          {replying ? <CommentForm project={project} submit={t("Reply")} autoFocus rows={3} onSend={send} onCancel={() => setReplying(false)} />
            : <div className="actions"><Button small onClick={() => setReplying(true)}>{t("Reply")}…</Button>{resolvable && <Action small run={resolve}>{resolved ? t("Unresolve thread") : t("Resolve thread")}</Action>}</div>}
        </div>
      )}
    </div>
  );
}

/** Tells how to call the assistants from a comment, to those who have a subscription. */
function AICommands() {
  const list = useApi<AIConnection[]>("/v1/ai/connections").data;
  if (!list?.length) return null;
  const code = list.some((c) => c.code_harness);
  return (
    <p className="muted ai-commands">
      {t("A line which begins with a command calls the assistant. It answers here, with your subscription and your rights:")} <code>!ai-ask</code> {t("for a question")}
      {code && <>, <code>!ai-spec</code> {t("for a plan to approve")}, <code>!ai-code</code> {t("to change the code")}</>}.
    </p>
  );
}

export interface DiscussionListProps extends Omit<ThreadProps, "thread" | "where"> {
  /** More buttons, given what the form gives and what sends a plain comment. */
  extra?: (run: RunSend, busy: boolean, text: string, send: Send) => ReactNode;
  where?: (thread: Discussion) => ReactNode;
}
/** The whole conversation, oldest first, with the form at its end. `extra`: more buttons in the form. */
export function DiscussionList({ talk, project, name, user, level, extra, where }: DiscussionListProps) {
  const { hash } = useLocation();
  const me = useUser();
  const [only, setOnly] = useState("all");
  const loaded = !!talk.list;
  useEffect(() => {
    if (loaded && hash.startsWith("#note_")) document.getElementById(hash.slice(1))?.scrollIntoView({ block: "center" });
  }, [loaded, hash]);
  const needsLabels = useMemo(() => talk.list?.some((d) => d.notes.some((n) => n.system && /~\d/.test(n.body))), [talk.list]);
  const labels = useApi<Label[]>(needsLabels && project && `/projects/${project.id}/labels`, { per_page: 100 }).data || [];
  if (talk.error) return <Failure error={talk.error} retry={talk.reload} />;
  if (!talk.list) return <Skeleton lines={4} />;
  const isCommit = talk.path.includes("/commits/");
  const callsAI = /^\/projects\/[^/]+\/(issues|merge_requests)\//.test(talk.path);
  const comments = talk.list.filter((d) => !d.notes[0]?.system).length;
  const shown = talk.list.filter((d) => d.notes.length && (only === "all" || (only === "comments") !== !!d.notes[0].system));
  const send = (kind: string) => async (body: string) => {
    await api.post(`${talk.path}/${kind}`, { body });
    await talk.reload();
  };
  return (
    <section className="discussions" aria-label={t("Discussion")}>
      <div className="toolbar"><h2>{tn(comments, "{n} comment", "{n} comments")}</h2><span className="push" />
        <Select aria-label={t("Show")} value={only} onChange={setOnly} options={[["all", t("Show all activity")], ["comments", t("Show comments only")], ["history", t("Show history only")]]} />
      </div>
      {shown.map((d) => (d.notes[0].system ? <ul key={d.id}>{d.notes.map((n) => <SystemNote key={n.id} note={n} labels={labels} name={name} />)}</ul> : <Thread key={d.id} thread={d} talk={talk} project={project} name={name} user={user} level={level} where={where?.(d)} />))}
      {user && callsAI && level >= DEVELOPER && <AICommands />}
      {user ? (
        <CommentForm project={project} onSend={send(isCommit ? "discussions" : "notes")}
          extra={(run, busy, text) => <>{!isCommit && <Button busy={busy || !text.trim()} onClick={() => run(send("discussions"))}>{t("Start thread")}</Button>}{extra?.(run, busy, text, send("notes"))}</>} />
      ) : me ? <p className="muted">{t("Only the members of the project comment here.")}</p> : <p className="muted">{t("Sign in to comment.")} <Link to="/users/sign_in" state={{ from: window.location.pathname }}>{t("Sign in")}</Link></p>}
    </section>
  );
}

export const Discussions = ({ path, ...props }: Omit<DiscussionListProps, "talk"> & { path: string }) => <DiscussionList talk={useDiscussions(path)} {...props} />;
