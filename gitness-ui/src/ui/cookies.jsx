import { FiCheck } from "react-icons/fi";
import { t } from "../i18n";
import { stored } from "../lib/store";
import { Button } from "./controls";

const accepted = stored("cookies", false);

/** The cookie notice of cwmerch: a card at the bottom, which "OK" hides for good in this browser. */
export function CookieBanner() {
  if (accepted.use()) return null;
  return (
    <div className="cookies" role="region" aria-label={t("Cookies")}>
      <span className="cookies-icon" aria-hidden>
        <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M12 2a10 10 0 1 0 10 10 4 4 0 0 1-5-5 4 4 0 0 1-5-5" />
          <path d="M8.5 8.5v.01M16 15.5v.01M12 12v.01M11 17v.01M7 14v.01" />
        </svg>
      </span>
      <p>{t("gitness uses cookies to give you the best experience (your session, your preferences).")}</p>
      <Button small kind="confirm" icon={FiCheck} onClick={() => accepted.set(true)}>{t("OK")}</Button>
    </div>
  );
}
