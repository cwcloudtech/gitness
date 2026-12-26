import { Suspense, lazy, useEffect, useRef, useState } from "react";
import { FiMessageCircle, FiX } from "react-icons/fi";
import { useLocation } from "react-router-dom";
import { t } from "../i18n";
import { useUser } from "../lib/session";
import { useApi } from "../lib/useApi";
import type { AIConnection } from "../types";

const ChatWindow = lazy(() => import("./ChatWindow"));

/** The round chat button of cwmerch, for those who have an AI subscription, their own or a shared one. */
export function ChatButton() {
  const user = useUser();
  const { pathname } = useLocation();
  return user && pathname !== "/-/assistant" ? <Bubble key={user.id} pathname={pathname} /> : null;
}

function Bubble({ pathname }: { pathname: string }) {
  const connections = useApi<AIConnection[]>("/v1/ai/connections");
  const [open, setOpen] = useState(false);
  const [used, setUsed] = useState(false); // once opened, the conversation stays while it's hidden
  const button = useRef<HTMLButtonElement>(null);
  // A subscription has maybe been added or removed.
  const editing = pathname === "/-/user_settings/ai_subscriptions";
  const before = useRef(editing);
  useEffect(() => {
    if (before.current && !editing) connections.reload();
    before.current = editing;
  }, [editing]);
  const close = () => { setOpen(false); button.current?.focus(); };
  if (!connections.data?.length) return null;
  return (
    <>
      {used && <Suspense fallback={null}><ChatWindow hidden={!open} onClose={close} /></Suspense>}
      <button ref={button} type="button" className="chat-button" onClick={() => { setUsed(true); setOpen(!open); }} aria-expanded={open} aria-label={open ? t("Close") : t("AI assistant")} title={open ? t("Close") : t("AI assistant")}>
        {open ? <FiX aria-hidden /> : <FiMessageCircle aria-hidden />}
      </button>
    </>
  );
}
