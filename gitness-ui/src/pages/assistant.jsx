import { useEffect, useRef, useState } from "react";
import { FiChevronLeft, FiChevronRight, FiMessageSquare, FiPlus, FiSend, FiTrash2 } from "react-icons/fi";
import { Link } from "react-router-dom";
import { lang, t } from "../i18n";
import { api } from "../lib/api";
import { dateTime } from "../lib/format";
import { usePage } from "../lib/page";
import { stored } from "../lib/store";
import { useApi } from "../lib/useApi";
import { chatText, reproduceText } from "../ui/ai";
import { Alert, Failure, PageHead, Skeleton } from "../ui/bits";
import { Console } from "../ui/Console";
import { Action, Button, CopyButton, Modal } from "../ui/controls";
import { Markdown } from "../ui/Markdown";
import { attempt, toast } from "../ui/toast";
import { CwcloudLink } from "./ai-subscriptions";

const collapsed = stored("assistant.collapsed", false);

export function Assistant() {
  usePage(t("AI assistant"), { crumbs: [[t("AI assistant")]] });
  const connections = useApi("/v1/ai/connections");
  const conversations = useApi("/v1/ai/conversations", { per_page: 100 });
  const [messages, setMessages] = useState([]);
  const [text, setText] = useState("");
  const [current, setCurrent] = useState(null);
  const [connection, setConnection] = useState("");
  const [sending, setSending] = useState(false);
  const [missing, setMissing] = useState(false);
  const box = useRef(null);
  // The conversation on screen: an answer which comes after a change of conversation isn't added to the other one.
  const shown = useRef(0);
  const small = collapsed.use();
  useEffect(() => {
    if (box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [messages, sending]);

  const start = () => {
    shown.current++;
    setMessages([]);
    setCurrent(null);
    setSending(false);
  };
  const open = async (id) => {
    const res = await attempt(() => api.get(`/v1/ai/conversations/${id}`));
    if (!res) return;
    start();
    setCurrent(id);
    setMessages(res.value.exchanges.flatMap((e) => [{ role: "user", text: e.question }, { role: "assistant", text: e.answer, by: e.model || e.connection, at: e.created_at }]));
  };
  const remove = async (id) => {
    await api.del(`/v1/ai/conversations/${id}`);
    if (id === current) start();
    conversations.reload();
  };
  const send = async (e) => {
    e?.preventDefault();
    const message = text.trim();
    if (!message || sending) return;
    if (connections.data && !connections.data.length) {
      setMissing(true);
      return;
    }
    const mine = shown.current;
    setText("");
    setSending(true);
    setMessages((m) => [...m, { role: "user", text: message }]);
    try {
      const res = await api.post("/v1/ai/chat", { message, lng: lang, ...(current && { conversation_id: current }), ...(connection && { connection_id: Number(connection) }) });
      if (shown.current === mine) {
        setMessages((m) => [...m, { role: "assistant", text: res.message, by: res.model || res.connection, at: new Date().toISOString() }]);
        setCurrent(res.conversation_id);
      }
      conversations.reload();
    } catch (error) {
      if (shown.current === mine) {
        if (error.status === 428) {
          setMessages((m) => m.slice(0, -1));
          setText(message);
          setMissing(true);
        } else {
          const why = { ai_refused: t("The AI provider refused the question."), ai_unreachable: t("The AI provider can't be reached.") }[error.data?.code] || error.message;
          setMessages((m) => [...m, { role: "error", text: why, console: chatText(error), reproduce: reproduceText(error.data || {}, true) }]);
          toast.error(why);
        }
      }
    }
    if (shown.current === mine) setSending(false);
  };
  return (
    <div className={`assistant${small ? " narrow" : ""}`}>
      <aside aria-label={t("Conversations")}>
        <div className="actions"><Button small kind="ghost" icon={small ? FiChevronRight : FiChevronLeft} title={small ? t("Show conversations") : t("Hide conversations")} aria-label={small ? t("Show conversations") : t("Hide conversations")} aria-expanded={!small} onClick={() => collapsed.set(!small)} /><Button small icon={FiPlus} onClick={start} title={t("New chat")} aria-label={t("New chat")}>{small ? null : t("New chat")}</Button></div>
        {!small && (
          <ul className="plain">
            {conversations.data?.length === 0 && <li className="muted pad">{t("No conversations yet.")}</li>}
            {conversations.data?.map((c) => <li key={c.id} className={c.id === current ? "active" : ""}><button type="button" className="menu-item" title={c.title} onClick={() => open(c.id)}><FiMessageSquare aria-hidden /><span className="ellipsis">{c.title}</span></button><Action small kind="ghost" icon={FiTrash2} title={t("Delete conversation")} aria-label={t("Delete {name}", { name: c.title })} confirm={t("This conversation is deleted for good.")} confirmLabel={t("Delete conversation")} run={() => remove(c.id)} /></li>)}
          </ul>
        )}
      </aside>
      <section className="chat">
        <div className="messages" ref={box} role="log" aria-live="polite">
          {!messages.length && <div className="empty"><img src="/icon-192.png" alt="" width="96" height="96" /><h1>{t("Ask the gitness assistant")}</h1><p>{t("It reads your projects, your issues, your merge requests and your pipelines, and asks before changing anything. For example: \"Why did the last pipeline fail?\"")}</p><p><Link to="/-/ai_prompt">{t("Use gitness from another AI chat")}</Link></p></div>}
          {messages.map((m, i) => (
            <div key={i} className={`message ${m.role}`}>
              {m.role === "assistant" ? <Markdown text={m.text} /> : <p className="pre">{m.text}</p>}
              {m.at && <p className="credit">{m.by && `${t("Generated by")} ${m.by} · `}{dateTime(m.at)}</p>}
              <Console title={t("Troubleshooting console")} text={m.console} /><Console title={t("Request to reproduce")} text={m.reproduce} open={false} />
            </div>
          ))}
          {sending && <div className="message assistant" role="status" aria-label={t("Loading")}><div className="log-live"><i /><i /><i /></div></div>}
        </div>
        <form className="composer" onSubmit={send}>
          <textarea rows={2} value={text} onChange={(e) => setText(e.target.value)} placeholder={t("Ask anything about your projects…")} aria-label={t("Your question")} onKeyDown={(e) => e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && send(e)} />
          {connections.data?.length > 1 && <select aria-label={t("AI subscription")} value={connection} onChange={(e) => setConnection(e.target.value)}>{connections.data.map((c, i) => <option key={c.id} value={i ? c.id : ""}>{c.name || c.provider}</option>)}</select>}
          <Button kind="confirm" type="submit" icon={FiSend} disabled={sending || !text.trim()} title={t("Send")} aria-label={t("Send")} />
        </form>
      </section>
      {missing && (
        <Modal title={t("No AI subscription yet")} onClose={() => setMissing(false)} footer={<><CwcloudLink /><Button kind="confirm" to="/-/user_settings/ai_subscriptions">{t("Go to AI subscriptions")}</Button></>}>
          <p>{t("You need an AI subscription before asking the assistant. Add one in your AI subscriptions, or create a CWCloud account to get one.")}</p>
        </Modal>
      )}
    </div>
  );
}

// Each request ends the token of the previous one: they run one after the other, so that the prompt
// shown last is the one whose token works.
let queue = Promise.resolve();

export function ExternalPrompt() {
  usePage(t("AI prompt"), { crumbs: [[t("AI assistant"), "/-/assistant"], [t("AI prompt")]] });
  const [prompt, setPrompt] = useState(null);
  const [error, setError] = useState(null);
  useEffect(() => {
    let left = false;
    queue = queue.then(async () => {
      if (left) return;
      try {
        const res = await api.get("/v1/ai/prompt-template", { lng: lang });
        if (!left) setPrompt(res);
      } catch (e) {
        if (!left) setError(e);
      }
    });
    return () => (left = true);
  }, []);
  if (error) return <Failure error={error} />;
  return (
    <>
      <PageHead title={t("AI prompt")} sub={t("Paste this prompt in any AI chat, then write your instructions at the end: it can use your gitness account, without any MCP configuration.")} />
      {!prompt ? <Skeleton /> : (
        <>
          <Alert kind="warning">{t("This prompt holds an access token ({name}) with all your rights: only paste it in a chat you trust. It expires on {date}, or as soon as you open this page again.", { name: prompt.key_name, date: dateTime(prompt.expires_at) })} <Link to="/-/user_settings/personal_access_tokens">{t("Access tokens")}</Link></Alert>
          <div className="toolbar"><span className="push" /><CopyButton text={prompt.prompt} /></div>
          <pre className="commands">{prompt.prompt}</pre>
        </>
      )}
    </>
  );
}
