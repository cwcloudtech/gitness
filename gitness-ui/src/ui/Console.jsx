import { t } from "../i18n";
import { CopyButton } from "./controls";

/** A text to read or to copy when something failed. */
export const Console = ({ title, text, open = true }) =>
  text ? (
    <details className="console" open={open}>
      <summary>{title}</summary>
      <CopyButton text={text} title={t("Copy")} />
      <pre className="commands">{text}</pre>
    </details>
  ) : null;
