import { Suspense, lazy, useEffect, useRef, useState } from "react";
import { FiCode, FiMessageCircle, FiX } from "react-icons/fi";
import { useLocation } from "react-router-dom";
import { t } from "../i18n";
import { project } from "../lib/page";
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
  // Once opened, a conversation stays while it's hidden: the usual one, and one by project for the code.
  const [used, setUsed] = useState<string[]>([]);
  const button = useRef<HTMLButtonElement>(null);
  // A subscription has maybe been added or removed.
  const editing = pathname === "/-/user_settings/ai_subscriptions";
  const before = useRef(editing);
  useEffect(() => {
    if (before.current && !editing) connections.reload();
    before.current = editing;
  }, [editing]);
  const here = project.use();
  const code = connections.data?.some((c) => c.code_harness) ? here : "";
  useEffect(() => {
    if (open && !used.includes(code)) setUsed([...used, code]);
  }, [open, code, used]);
  const close = () => { setOpen(false); button.current?.focus(); };
  if (!connections.data?.length) return null;
  const label = open ? t("Close") : code ? t("Code assistant") : t("AI assistant");
  const Icon = open ? FiX : code ? FiCode : FiMessageCircle;
  return (
    <>
      {used.map((name) => <Suspense key={name} fallback={null}><ChatWindow project={name} hidden={!open || name !== code} onClose={close} /></Suspense>)}
      <button ref={button} type="button" className="chat-button" onClick={() => setOpen(!open)} aria-expanded={open} aria-label={label} title={label}><Icon aria-hidden /></button>
    </>
  );
}
