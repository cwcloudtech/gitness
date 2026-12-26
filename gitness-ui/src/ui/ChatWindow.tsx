import { useEffect, useRef } from "react";
import { FiMaximize2, FiPlus, FiX } from "react-icons/fi";
import { LuBot } from "react-icons/lu";
import { t } from "../i18n";
import { Chat, useChat } from "./Chat";
import { Button } from "./controls";

/** The assistant in a window above the chat button. */
export default function ChatWindow({ hidden, onClose }: { hidden: boolean; onClose: () => void }) {
  const chat = useChat();
  const box = useRef<HTMLElement>(null);
  useEffect(() => {
    if (!hidden) box.current?.querySelector("textarea")?.focus();
  }, [hidden]);
  return (
    <section ref={box} className="chat chat-window" role="dialog" aria-label={t("AI assistant")} hidden={hidden} onKeyDown={(e) => e.key === "Escape" && !e.defaultPrevented && onClose()}>
      <header>
        <LuBot aria-hidden /><strong>{t("AI assistant")}</strong>
        {chat.messages.length > 0 && <Button small kind="ghost" icon={FiPlus} title={t("New chat")} aria-label={t("New chat")} onClick={chat.start} />}
        <Button small kind="ghost" icon={FiMaximize2} title={t("Full page")} aria-label={t("Full page")} to={`/-/assistant${chat.current ? `?conversation=${chat.current}` : ""}`} />
        <Button small kind="ghost" icon={FiX} title={t("Close")} aria-label={t("Close")} onClick={onClose} />
      </header>
      <Chat chat={chat} empty={<div className="message assistant"><p>{t("Ask anything about your projects…")}</p></div>} />
    </section>
  );
}
