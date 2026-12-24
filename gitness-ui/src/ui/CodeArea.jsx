import { useMemo, useRef } from "react";
import { escapeHtml, highlight } from "../lib/highlight";

// Each key colours the whole text again: a longer one stays plain, so that the typing keeps up.
const COLOURED = 60000;

/**
 * A text area whose code is coloured. The text of the area is transparent: the same one is drawn behind it, with
 * its colours. The block around them scrolls, so that both always wrap at the same place.
 */
export function Highlighted({ language, value, rows = 5, lines, wrap = true, className = "", onKeyDown, onChange, ref, ...rest }) {
  const html = useMemo(() => (value.length > COLOURED ? escapeHtml(value) : highlight(value, language)), [value, language]);
  return (
    <div className={`hl-area ${wrap ? "wrap" : ""} ${className}`} style={{ "--rows": rows }}>
      {lines && <pre className="hl-lines" aria-hidden>{Array.from({ length: value.split("\n").length }, (_, i) => i + 1).join("\n")}</pre>}
      <div className="hl-text">
        <pre aria-hidden dangerouslySetInnerHTML={{ __html: `${html}\n` }} />
        <textarea ref={ref} value={value} spellCheck={false} autoCapitalize="off" wrap={wrap ? "soft" : "off"} onKeyDown={onKeyDown} onChange={(e) => onChange(e.target.value)} {...rest} />
      </div>
    </div>
  );
}

/** The same for a file: Tab indents, except after Escape, so that the keyboard can leave. */
export default function CodeArea({ value, onChange, label, ...rest }) {
  const leaving = useRef(false);
  const key = (e) => {
    if (e.key === "Escape") leaving.current = true;
    else if (e.key === "Tab" && !leaving.current && !e.shiftKey) {
      e.preventDefault();
      const indent = /^ {2,}/m.test(value) || !/^\t/m.test(value) ? "  " : "\t";
      e.target.setRangeText(indent, e.target.selectionStart, e.target.selectionEnd, "end");
      onChange(e.target.value);
    } else if (e.key !== "Shift") leaving.current = false;
  };
  return <Highlighted value={value} onChange={onChange} onKeyDown={key} aria-label={label} wrap={false} lines dir="ltr" {...rest} />;
}
