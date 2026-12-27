import { useEffect, useRef, useState } from "react";
import type { ReactNode, SyntheticEvent } from "react";
import { FiSend, FiSquare } from "react-icons/fi";
import { lang, t } from "../i18n";
import { api, postLong } from "../lib/api";
import type { Problem } from "../lib/api";
import { dateTime } from "../lib/format";
import { stored } from "../lib/store";
import { useApi } from "../lib/useApi";
import { CwcloudLink } from "../pages/ai-subscriptions";
import type { AIAnswer, AIConnection, AIConversation } from "../types";
import { chatText, reproduceText } from "./ai";
import type { Refusal } from "./ai";
import { Console } from "./Console";
import { Button, Modal, Select } from "./controls";
import { Markdown } from "./Markdown";
import { attempt, toast } from "./toast";

export interface ChatMessage {
  role: "user" | "assistant" | "error";
  text: string;
  /** The model or the subscription which answered. */
  by?: string;
  at?: string;
  console?: string;
  reproduce?: string;
}
/** What useChat gives. */
export type ChatState = ReturnType<typeof useChat>;

/** The code harnesses of other people which the user accepted: they get a token with their rights. */
const accepted = stored<number[]>("ai.harnesses", []);

interface ChatOptions {
  /** The project to work on the code of, with a code harness. */
  project?: string;
  /** Once a question is answered. */
  onSaved?: () => void;
}

/** A conversation with the assistant, for its page and for the chat button. */
export function useChat({ project: first = "", onSaved }: ChatOptions = {}) {
  const all = useApi<AIConnection[]>("/v1/ai/connections");
  const [project, setProject] = useState(first);
  // Those which can answer here. Without any of the usual ones, a code harness answers too.
  const kind = all.data?.filter((c) => c.code_harness === !!project);
  const list = kind?.length ? kind : all.data;
  const connections = { ...all, data: list };
  const abort = useRef<AbortController>(null);
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [text, setText] = useState("");
  const [current, setCurrent] = useState<number | null>(null);
  const [connection, setConnection] = useState<string | number>("");
  const [sending, setSending] = useState(false);
  const [missing, setMissing] = useState(false);
  const [asking, setAsking] = useState<AIConnection | null>(null);
  // The conversation on screen: an answer which comes after a change of conversation isn't added to the other one.
  const shown = useRef(0);

  const start = () => {
    shown.current++;
    abort.current?.abort();
    setMessages([]);
    setCurrent(null);
    setProject(first);
    setConnection("");
    setSending(false);
  };
  const open = async (id: number) => {
    const res = await attempt(() => api.get<AIConversation>(`/v1/ai/conversations/${id}`));
    if (!res) return;
    start();
    setCurrent(id);
    setProject(res.value.project || "");
    setMessages(res.value.exchanges.flatMap((e): ChatMessage[] => [{ role: "user", text: e.question }, { role: "assistant", text: e.answer, by: e.model || e.connection, at: e.created_at }]));
  };
  const send = async (e?: SyntheticEvent) => {
    e?.preventDefault();
    const message = text.trim();
    if (!message || sending) return;
    if (connections.data && !connections.data.length) {
      setMissing(true);
      return;
    }
    const mine = shown.current;
    const answers = connections.data?.find((c) => c.id === Number(connection)) || connections.data?.[0];
    const code = !!project && !!answers?.code_harness;
    if (code && answers.shared && !accepted.get().includes(answers.id)) {
      setAsking(answers);
      return;
    }
    const stop = (abort.current = new AbortController());
    setText("");
    setSending(true);
    setMessages((m) => [...m, { role: "user", text: message }]);
    try {
      const res = await postLong<AIAnswer>("/v1/ai/chat", { message, lng: lang, ...(current && { conversation_id: current }), ...((connection || code) && { connection_id: answers!.id }), ...(code && { code, project, page: first && window.location.pathname }) }, stop.signal);
      if (shown.current === mine) {
        setMessages((m) => [...m, { role: "assistant", text: res.message, by: res.model || res.connection, at: new Date().toISOString() }]);
        setCurrent(res.conversation_id);
      }
      onSaved?.();
    } catch (cause) {
      const error = cause as Problem;
      if (shown.current === mine) {
        if (stop.signal.aborted) {
          setMessages((m) => m.slice(0, -1));
          setText(message);
        } else if (error.status === 428) {
          setMessages((m) => m.slice(0, -1));
          setText(message);
          setMissing(true);
        } else {
          const data = (error.data || {}) as Refusal;
          const why = ({ ai_refused: t("The AI provider refused the question."), ai_unreachable: t("The AI provider can't be reached.") } as Record<string, string>)[data.code!] || error.message!;
          setMessages((m) => [...m, { role: "error", text: why, console: chatText(error), reproduce: reproduceText(data, true) }]);
          toast.error({ message: why, cid: error.cid });
        }
      }
    }
    if (shown.current === mine) setSending(false);
  };
  const accept = () => {
    accepted.set([...accepted.get(), asking!.id]);
    setAsking(null);
    send();
  };
  const stop = () => abort.current?.abort();
  return { connections, messages, text, setText, current, project, connection, setConnection, sending, missing, setMissing, asking, setAsking, accept, start, open, send, stop };
}

/** What the code assistant does, before the first question. */
export const CodeWelcome = () => <div className="message assistant"><p>{t("Tell me what to change in this project: I follow its skills, commit on a branch and open the merge request.")}</p></div>;

/** The messages and the field to write. empty: what is shown before the first question. */
export function Chat({ chat, empty }: { chat: ChatState; empty?: ReactNode }) {
  const { connections, messages, text, setText, project, connection, setConnection, sending, missing, setMissing, asking, setAsking, accept, send, stop } = chat;
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [messages, sending]);
  return (
    <>
      <div className="messages" ref={box} role="log" aria-live="polite">
        {!messages.length && empty}
        {messages.map((m, i) => (
          <div key={i} className={`message ${m.role}`}>
            {m.role === "assistant" ? <Markdown text={m.text} /> : <p className="pre">{m.text}</p>}
            {m.at && <p className="credit">{m.by && `${t("Generated by")} ${m.by} · `}{dateTime(m.at)}</p>}
            <Console title={t("Troubleshooting console")} text={m.console} /><Console title={t("Request to reproduce")} text={m.reproduce} open={false} />
          </div>
        ))}
        {sending && <div className="message assistant" role="status" aria-label={t("Loading")}><div className="log-live"><i /><i /><i /></div>{project && <p className="credit">{t("Working on the code: this can take several minutes. If you leave gitness, you lose the answer.")}</p>}</div>}
      </div>
      <form className="composer" onSubmit={send}>
        <textarea rows={1} value={text} onChange={(e) => setText(e.target.value)} placeholder={project ? t("What should change in {project}?", { project }) : t("Ask anything about your projects…")} aria-label={t("Your question")} onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && send(e)} />
        {connections.data && connections.data.length > 1 && <Select aria-label={t("AI subscription")} value={connection} onChange={setConnection} options={connections.data.map((c, i) => [i ? c.id : "", c.name || c.provider])} />}
        {/* Two keys: the same button would become "Send" during the click on "Stop". */}
        {sending ? <Button key="stop" icon={FiSquare} title={t("Stop")} aria-label={t("Stop")} onClick={stop} /> : <Button key="send" kind="confirm" type="submit" icon={FiSend} disabled={!text.trim()} title={t("Send")} aria-label={t("Send")} />}
      </form>
      {asking && (
        <Modal title={t("Use {name}?", { name: asking.name })} onClose={() => setAsking(null)} footer={<><Button onClick={() => setAsking(null)}>{t("Cancel")}</Button><Button kind="confirm" onClick={accept}>{t("Use it")}</Button></>}>
          <p>{t("This code harness is shared by {owner}. For each question, it receives a temporary token with all your rights: only accept if you trust them.", { owner: String(asking.owner?.name ?? "") })}</p>
        </Modal>
      )}
      {missing && (
        <Modal title={t("No AI subscription yet")} onClose={() => setMissing(false)} footer={<><CwcloudLink /><Button kind="confirm" to="/-/user_settings/ai_subscriptions">{t("Go to AI subscriptions")}</Button></>}>
          <p>{t("You need an AI subscription before asking the assistant. Add one in your AI subscriptions, or create a CWCloud account to get one.")}</p>
        </Modal>
      )}
    </>
  );
}
