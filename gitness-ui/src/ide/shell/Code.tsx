import { memo, useEffect, useState } from "react";
import { languageOf, monaco } from "../../ui/monaco";

/** A file with the colors of the editor. */
export const Code = memo(({ path, code }: { path: string; code: string }) => {
  const [html, setHtml] = useState("");
  useEffect(() => {
    let left = false;
    // It escapes the text itself.
    monaco.editor.colorize(code.replace(/\n$/, ""), languageOf(path, code), { tabSize: 4 }).then((x) => !left && setHtml(x));
    return () => void (left = true);
  }, [path, code]);
  return html ? <div className="ide-cat" dangerouslySetInnerHTML={{ __html: html }} /> : <div>{code}</div>;
});
