import { useEffect, useState } from "react";
import { FiChevronLeft, FiChevronRight, FiMessageSquare, FiPlus, FiTrash2 } from "react-icons/fi";
import { Link } from "react-router-dom";
import { lang, t } from "../i18n";
import { api } from "../lib/api";
import { dateTime } from "../lib/format";
import { usePage } from "../lib/page";
import { stored } from "../lib/store";
import { useApi, useQuery } from "../lib/useApi";
import { Alert, Failure, PageHead, Skeleton } from "../ui/bits";
import { Chat, useChat } from "../ui/Chat";
import { Action, Button, CopyButton } from "../ui/controls";

const collapsed = stored("assistant.collapsed", false);

export function Assistant() {
  usePage(t("AI assistant"), { crumbs: [[t("AI assistant")]] });
  const [query, setQuery] = useQuery();
  const conversations = useApi("/v1/ai/conversations", { per_page: 100 });
  const chat = useChat(conversations.reload);
  const small = collapsed.use();
  // The chat button gives the conversation to go on with.
  const wanted = Number(query.get("conversation")) || null;
  useEffect(() => {
    if (!wanted) return;
    chat.open(wanted);
    setQuery({ conversation: "" });
  }, [wanted]);
  const remove = async (id) => {
    await api.del(`/v1/ai/conversations/${id}`);
    if (id === chat.current) chat.start();
    conversations.reload();
  };
  return (
    <div className={`assistant${small ? " narrow" : ""}`}>
      <aside aria-label={t("Conversations")}>
        <div className="actions"><Button small kind="ghost" icon={small ? FiChevronRight : FiChevronLeft} title={small ? t("Show conversations") : t("Hide conversations")} aria-label={small ? t("Show conversations") : t("Hide conversations")} aria-expanded={!small} onClick={() => collapsed.set(!small)} /><Button small icon={FiPlus} onClick={chat.start} title={t("New chat")} aria-label={t("New chat")}>{small ? null : t("New chat")}</Button></div>
        {!small && (
          <ul className="plain">
            {conversations.data?.length === 0 && <li className="muted pad">{t("No conversations yet.")}</li>}
            {conversations.data?.map((c) => <li key={c.id} className={c.id === chat.current ? "active" : ""}><button type="button" className="menu-item" title={c.title} onClick={() => chat.open(c.id)}><FiMessageSquare aria-hidden /><span className="ellipsis">{c.title}</span></button><Action small kind="ghost" icon={FiTrash2} title={t("Delete conversation")} aria-label={t("Delete {name}", { name: c.title })} confirm={t("This conversation is deleted for good.")} confirmLabel={t("Delete conversation")} run={() => remove(c.id)} /></li>)}
          </ul>
        )}
      </aside>
      <section className="chat">
        <Chat chat={chat} empty={<div className="empty"><img src="/icon-192.png" alt="" width="96" height="96" /><h1>{t("Ask the gitness assistant")}</h1><p>{t("It reads your projects, your issues, your merge requests and your pipelines, and asks before changing anything. For example: \"Why did the last pipeline fail?\"")}</p><p><Link to="/-/ai_prompt">{t("Use gitness from another AI chat")}</Link></p></div>} />
      </section>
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
