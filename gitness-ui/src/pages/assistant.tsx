import { useEffect, useState } from "react";
import { FiChevronLeft, FiChevronRight, FiPlus, FiSearch, FiTrash2 } from "react-icons/fi";
import { Link } from "react-router-dom";
import { lang, locale, t } from "../i18n";
import { api } from "../lib/api";
import type { Problem } from "../lib/api";
import { dateTime, timeAgo } from "../lib/format";
import { usePage } from "../lib/page";
import { stored } from "../lib/store";
import { useApi, useQuery } from "../lib/useApi";
import type { AIConversation, AIPrompt } from "../types";
import { Alert, Failure, PageHead, Skeleton } from "../ui/bits";
import { Chat, useChat } from "../ui/Chat";
import { Action, Button, CopyButton } from "../ui/controls";

const collapsed = stored("assistant.collapsed", false);

/** The conversations by period, like the chat of cwcloud: [title, conversations]. */
function periods(list: AIConversation[]) {
  const start = (days: number) => { const d = new Date(); d.setHours(0, 0, 0, 0); return d.setDate(d.getDate() - days); };
  const day = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  const groups = ([[day.format(0, "day"), start(0)], [day.format(-1, "day"), start(1)], [t("Last 7 days"), start(7)], [t("Last 30 days"), start(30)], [t("Older"), -Infinity]] as [string, number][]).map(([title, since]) => ({ title, since, items: [] as AIConversation[] }));
  for (const c of list) groups.find((g) => new Date(c.updated_at).getTime() >= g.since)?.items.push(c);
  return groups.filter((g) => g.items.length);
}

interface ConversationsProps {
  chat: ReturnType<typeof useChat>;
  list?: AIConversation[];
  small: boolean;
  remove: (id: number) => unknown;
  clear: () => unknown;
}

function Conversations({ chat, list, small, remove, clear }: ConversationsProps) {
  const [search, setSearch] = useState("");
  const found = list?.filter((c) => c.title.toLowerCase().includes(search.trim().toLowerCase()));
  const toggle = small ? t("Show conversations") : t("Hide conversations");
  return (
    <aside aria-label={t("Conversations")}>
      <header>
        <Button small icon={small ? FiChevronRight : FiChevronLeft} title={toggle} aria-label={toggle} aria-expanded={!small} onClick={() => collapsed.set(!small)} />
        {!small && <h2>{t("Conversations")}</h2>}
        {!small && !!list?.length && <Action small kind="ghost" className="push" icon={FiTrash2} title={t("Delete all conversations")} aria-label={t("Delete all conversations")} confirm={t("All your conversations are deleted for good.")} confirmLabel={t("Delete all conversations")} run={clear} />}
      </header>
      <Button small icon={FiPlus} onClick={chat.start} title={t("New chat")} aria-label={t("New chat")}>{small ? null : t("New chat")}</Button>
      {!small && !!list?.length && <label className="find"><FiSearch aria-hidden /><input type="search" value={search} onChange={(e) => setSearch(e.target.value)} placeholder={t("Search")} aria-label={t("Search")} /></label>}
      {!small && (
        <nav>
          {found?.length === 0 && <p className="muted">{list!.length ? t("Nothing found") : t("No conversations yet.")}</p>}
          {found && periods(found).map((g) => (
            <section key={g.title}>
              <h3>{g.title}</h3>
              <ul className="plain">
                {g.items.map((c) => (
                  <li key={c.id} className={c.id === chat.current ? "active" : ""}>
                    <button type="button" title={c.title} aria-current={c.id === chat.current || undefined} onClick={() => chat.open(c.id)}><span className="ellipsis">{c.title}</span><small>{timeAgo(c.updated_at)}{c.project && ` · ${c.project}`}</small></button>
                    <Action small kind="ghost" icon={FiTrash2} title={t("Delete conversation")} aria-label={t("Delete {name}", { name: c.title })} confirm={t("This conversation is deleted for good.")} confirmLabel={t("Delete conversation")} run={() => remove(c.id)} />
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </nav>
      )}
    </aside>
  );
}

export function Assistant() {
  usePage(t("AI assistant"), { crumbs: [[t("AI assistant")]] });
  const [query, setQuery] = useQuery();
  const conversations = useApi<AIConversation[]>("/v1/ai/conversations", { per_page: 100 });
  const chat = useChat({ onSaved: conversations.reload });
  const small = collapsed.use();
  // The chat button gives the conversation to go on with.
  const wanted = Number(query.get("conversation")) || null;
  useEffect(() => {
    if (!wanted) return;
    chat.open(wanted);
    setQuery({ conversation: "" });
  }, [wanted]);
  const remove = async (id: number) => {
    await api.del(`/v1/ai/conversations/${id}`);
    if (id === chat.current) chat.start();
    conversations.reload();
  };
  const clear = async () => {
    await api.del("/v1/ai/conversations");
    chat.start();
    conversations.reload();
  };
  return (
    <div className={`assistant${small ? " narrow" : ""}`}>
      <Conversations chat={chat} list={conversations.data} small={small} remove={remove} clear={clear} />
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
  const [prompt, setPrompt] = useState<AIPrompt | null>(null);
  const [error, setError] = useState<Problem | null>(null);
  useEffect(() => {
    let left = false;
    queue = queue.then(async () => {
      if (left) return;
      try {
        const res = await api.get<AIPrompt>("/v1/ai/prompt-template", { lng: lang });
        if (!left) setPrompt(res);
      } catch (e) {
        if (!left) setError(e as Problem);
      }
    });
    return () => void (left = true);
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
