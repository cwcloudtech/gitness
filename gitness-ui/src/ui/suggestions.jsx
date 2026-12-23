import { t } from "../i18n";
import { api } from "../lib/api";
import { Badge } from "./bits";
import { Action } from "./controls";
import { Markdown } from "./Markdown";

const fence = /^```suggestion(?::-\d+\+\d+)?[ \t]*\n([\s\S]*?)^```[ \t]*$/m;
const lines = (text) => text.replace(/\n$/, "").split("\n");

/** A change suggested on a line. `of`: what the API knows about it, needed to see the old lines and to apply it. */
const Suggestion = ({ text, of, reload }) => (
  <section className="suggestion">
    <header>
      <strong>{t("Suggested change")}</strong><span className="push" />
      {of?.applied && <Badge kind="success">{t("Applied")}</Badge>}
      {of?.appliable && <Action small done={t("The suggestion is applied")} run={async () => { await api.put(`/suggestions/${of.id}/apply`); await reload(); }}>{t("Apply suggestion")}</Action>}
    </header>
    <pre>
      {of?.from_content && lines(of.from_content).map((l, i) => <span className="del" key={`-${i}`}>- {l}{"\n"}</span>)}
      {text && lines(text).map((l, i) => <span className="add" key={`+${i}`}>+ {l}{"\n"}</span>)}
    </pre>
  </section>
);

/** The text of a comment, its blocks of suggestion being shown as changes. */
export function WithSuggestions({ note, reload, context }) {
  // The odd parts are the suggested texts.
  return note.body.split(fence).map((part, i) =>
    i % 2 ? <Suggestion key={i} text={part} of={note.suggestions?.[(i - 1) / 2]} reload={reload} /> : part.trim() ? <Markdown key={i} text={part} context={context} /> : null);
}
