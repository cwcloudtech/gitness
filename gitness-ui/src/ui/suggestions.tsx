import { t } from "../i18n";
import { api } from "../lib/api";
import type { MarkdownContext } from "../lib/markdown";
import { Badge } from "./bits";
import { Action } from "./controls";
import { Markdown } from "./Markdown";

/** What the API knows about a suggestion. */
export interface SuggestedChange {
  id: number;
  from_line: number;
  to_line: number;
  appliable: boolean;
  applied: boolean;
  from_content: string;
  to_content: string;
}

const fence = /^```suggestion(?::-\d+\+\d+)?[ \t]*\n([\s\S]*?)^```[ \t]*$/m;
const lines = (text: string) => text.replace(/\n$/, "").split("\n");

/** A change suggested on a line. `of`: what the API knows about it, needed to see the old lines and to apply it. */
const Suggestion = ({ text, of, reload }: { text: string; of?: SuggestedChange; reload: () => unknown }) => (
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
export function WithSuggestions({ note, reload, context }: { note: { body: string; suggestions?: SuggestedChange[] }; reload: () => unknown; context?: MarkdownContext }) {
  // The odd parts are the suggested texts.
  return note.body.split(fence).map((part, i) =>
    i % 2 ? <Suggestion key={i} text={part} of={note.suggestions?.[(i - 1) / 2]} reload={reload} /> : part.trim() ? <Markdown key={i} text={part} context={context} /> : null);
}
