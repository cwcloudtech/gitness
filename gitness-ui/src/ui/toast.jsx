import { FiAlertCircle, FiCheckCircle, FiX } from "react-icons/fi";
import { t } from "../i18n";
import { store } from "../lib/store";

const toasts = store([]);
let last = 0;
const close = (id) => toasts.set((l) => l.filter((x) => x.id !== id));

const show = (kind, text) => {
  const id = ++last;
  toasts.set((l) => [...l.filter((x) => x.text !== text), { id, kind, text }]);
  setTimeout(close, kind === "error" ? 10000 : 4000, id);
};

export const toast = {
  ok: (text) => show("ok", text),
  error: (e) => show("error", e?.message || String(e)),
};

/** Runs an action, and tells when it fails. Gives undefined in that case, {ok, value} otherwise. */
export const attempt = async (action, done) => {
  try {
    const value = await action();
    if (done) toast.ok(done);
    return { ok: true, value };
  } catch (e) {
    toast.error(e);
    return undefined;
  }
};

export function Toasts() {
  return (
    <div className="toasts" role="status" aria-live="polite">
      {toasts.use().map((x) => (
        <div key={x.id} className={`toast toast-${x.kind}`}>
          {x.kind === "error" ? <FiAlertCircle aria-hidden /> : <FiCheckCircle aria-hidden />}
          <span>{x.text}</span>
          <button type="button" className="icon-btn" onClick={() => close(x.id)} aria-label={t("Close")}>
            <FiX />
          </button>
        </div>
      ))}
    </div>
  );
}
