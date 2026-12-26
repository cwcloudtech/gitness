import Editor from "@monaco-editor/react";
import { look, theme } from "../lib/preferences";
import { languageOf } from "./monaco";

// Without useShadowDOM: false, the menu of the right click has no background.
const options = { useShadowDOM: false, automaticLayout: true, fontFamily: "var(--mono)", fontSize: 13, minimap: { enabled: false }, scrollBeyondLastLine: false, fixedOverflowWidgets: true, tabSize: 2 };

/** The editor of a whole file: Monaco, with the language of its name. Load it on demand, it is large. */
export default function CodeEditor({ path, value, onChange, label }: { path: string; value: string; onChange: (value: string) => void; label?: string }) {
  const shown = theme.use();
  const { code, codeDark } = look.use();
  const colors = shown === "dark" ? codeDark : code;
  const dark = colors === "none" ? shown === "dark" : /dark|monokai|dracula/.test(colors);
  return <div className="code-editor" dir="ltr"><Editor language={languageOf(path)} theme={dark ? "vs-dark" : "light"} value={value} onChange={(text) => onChange(text ?? "")} options={{ ...options, ariaLabel: label }} loading={null} /></div>;
}
