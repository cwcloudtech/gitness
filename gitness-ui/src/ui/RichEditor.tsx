import { lazy, Suspense, useState } from "react";
import { t } from "../i18n";
import { Skeleton } from "./bits";
import MarkdownEditor from "./MarkdownEditor";
import type { MarkdownEditorProps } from "./MarkdownEditor";

// The editor weighs more than most of the pages: it comes with the first text to write.
const RichText = lazy(() => import("./RichText"));

/** Writes Markdown without knowing it, or in its source. The value is always Markdown. */
export default function RichEditor({ value, onChange, onSubmit, label, rows = 18 }: Pick<MarkdownEditorProps, "value" | "onChange" | "onSubmit" | "rows"> & { label: string }) {
  const [mode, setMode] = useState("rich");
  const [unfit, setUnfit] = useState(false);
  const pick = (next: string) => {
    setUnfit(false);
    setMode(next);
  };
  return (
    <div className="rich-editor">
      <div className="segmented" role="group" aria-label={t("Editor")}>
        {[["rich", t("Rich text")], ["source", "Markdown"]].map(([k, text]) => <button key={k} type="button" aria-pressed={mode === k} onClick={() => pick(k)}>{text}</button>)}
      </div>
      {unfit && <p className="muted" role="status">{t("This text has elements which only Markdown can hold: it's shown as it is written.")}</p>}
      {mode === "source" ? <MarkdownEditor value={value} onChange={onChange} onSubmit={onSubmit} label={label} rows={rows} placeholder="" /> : (
        <div className="md-editor">
          <Suspense fallback={<Skeleton lines={5} />}>
            <RichText value={value} onChange={onChange} onSubmit={onSubmit} label={label} onUnfit={() => { setMode("source"); setUnfit(true); }} />
          </Suspense>
        </div>
      )}
    </div>
  );
}
