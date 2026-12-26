import { useEffect, useRef } from "react";
import { createPortal } from "react-dom";
import { FiX } from "react-icons/fi";
import { ToastContainer, toast as toastify } from "react-toastify/unstyled";
import type { CloseButtonProps, Id } from "react-toastify/unstyled";
import "react-toastify/ReactToastify.css";
import { lang, t } from "../i18n";
import { writes } from "../lib/api";
import type { Problem } from "../lib/api";

// The toasts live in the dialog which is open, if any: what is outside of it can't be clicked.
const layer = document.createElement("div");
const lift = (closing?: Element | null) => {
  const open = [...document.querySelectorAll("dialog[open]")].filter((d) => d !== closing).pop() || document.body;
  if (layer.parentNode === open) return;
  // moveBefore doesn't start the animations again.
  if ("moveBefore" in open && layer.isConnected && open.isConnected) open.moveBefore(layer, null);
  else open.append(layer);
};
/** Before a dialog goes away, its toasts leave it. */
export const leaveDialog = lift;

// The same options as in cwclock.
const options = { autoClose: 8000, draggable: true };
let told = 0;
const shown = new Map<string, { id: Id; at: number }>();
const show = (kind: "success" | "error", text: string) => {
  told++;
  lift();
  // The same text is only there once: the new toast takes the place of the old one, unless several
  // parts of a page say it together.
  const old = shown.get(text);
  if (old && toastify.isActive(old.id) && Date.now() - old.at < 1000) return;
  if (old) toastify.dismiss(old.id);
  shown.set(text, { id: toastify[kind](text, options), at: Date.now() });
  if (shown.size > 50) shown.delete(shown.keys().next().value!);
};

/** What went wrong, with the correlation id of the request, like in cwcloud. */
const reason = (error: unknown) => {
  const e = error as Problem | null | undefined;
  const text = e?.message || String(error);
  return e?.cid ? `${text.replace(/[.。]$/, "")}, CID: ${e.cid}` : text;
};

export const toast = {
  ok: (text: string) => show("success", text),
  error: (e: unknown) => show("error", reason(e)),
};

/**
 * Runs an action. When it changed something on the server, a green toast tells it, unless the action
 * already said something itself. `done`: the text, nothing when it's "".
 */
export const tell = async <T,>(action: () => T, done: string | null = t("Changes successfully saved")) => {
  const [before, said] = [writes(), told];
  const value = await action();
  if (done && writes() !== before && told === said) toast.ok(done);
  return value;
};

/** Runs an action, and tells how it went. Gives undefined when it fails, {ok, value} otherwise. */
export const attempt = async <T,>(action: () => T, done?: string | null) => {
  try {
    return { ok: true, value: await tell(action, done) };
  } catch (e) {
    toast.error(e);
    return undefined;
  }
};

/** Tells the error of something which is read: once, even if it's read again and again. */
export const useErrorToast = (error?: Problem | null) => {
  const last = useRef<Problem | null | undefined>(null);
  const on = !!error;
  last.current = error;
  useEffect(() => {
    if (on) toast.error(last.current);
  }, [on]);
};

const CloseButton = ({ closeToast }: CloseButtonProps) => <button type="button" className="Toastify__close-button Toastify__close-button--light" onClick={closeToast} aria-label={t("Close")}><FiX aria-hidden /></button>;

export function Toasts() {
  const rtl = lang === "ar";
  useEffect(() => lift(), []);
  return createPortal(<ToastContainer position={rtl ? "top-left" : "top-right"} rtl={rtl} theme="light" limit={5} closeButton={CloseButton} aria-label={t("Notifications")} />, layer);
}
