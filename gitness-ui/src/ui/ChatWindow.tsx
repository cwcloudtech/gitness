import { useEffect, useRef } from "react";
import { FiMaximize2, FiPlus, FiX } from "react-icons/fi";
import { LuBot, LuCodeXml } from "react-icons/lu";
import { t } from "../i18n";
import { Chat, CodeWelcome, useChat } from "./Chat";
import { Button } from "./controls";

/** The assistant in a window above the chat button. With a project, the one which works on its code. */
export default function ChatWindow({ project, hidden, onClose }: { project: string; hidden: boolean; onClose: () => void }) {
  const chat = useChat({ project });
  const name = project ? t("Code assistant") : t("AI assistant");
  const Icon = project ? LuCodeXml : LuBot;
  const box = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!hidden) box.current?.querySelector("textarea")?.focus();
  }, [hidden]);
  return (
    <section ref={box} className="chat chat-window" role="dialog" aria-label={name} hidden={hidden} onKeyDown={(e) => e.key === "Escape" && !e.defaultPrevented && onClose()}>
      <header>
        <Icon aria-hidden /><strong>{name}{project && <small className="ellipsis" title={project}>{project}</small>}</strong>
        {chat.messages.length > 0 && <Button small kind="ghost" icon={FiPlus} title={t("New chat")} aria-label={t("New chat")} onClick={chat.start} />}
        <Button small kind="ghost" icon={FiMaximize2} title={t("Full page")} aria-label={t("Full page")} to={`/-/assistant${chat.current ? `?conversation=${chat.current}` : ""}`} />
        <Button small kind="ghost" icon={FiX} title={t("Close")} aria-label={t("Close")} onClick={onClose} />
      </header>
      <Chat chat={chat} empty={project ? <CodeWelcome /> : <div className="message assistant"><p>{t("Ask anything about your projects…")}</p></div>} />
    </section>
  );
}
