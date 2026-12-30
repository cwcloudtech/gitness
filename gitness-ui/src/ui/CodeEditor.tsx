import Editor from "@monaco-editor/react";
import { languageOf, useMonacoTheme } from "./monaco";

// Without useShadowDOM: false, the menu of the right click has no background.
const options = { useShadowDOM: false, automaticLayout: true, fontFamily: "var(--mono)", fontSize: 13, minimap: { enabled: false }, scrollBeyondLastLine: false, fixedOverflowWidgets: true, tabSize: 2 };

/** The editor of a whole file: Monaco, with the language of its name. Load it on demand, it is large. */
export default function CodeEditor({ path, value, onChange, label, focus }: { path: string; value: string; onChange: (value: string) => void; label?: string; focus?: boolean }) {
  const theme = useMonacoTheme();
  return <div className="code-editor" dir="ltr"><Editor language={languageOf(path, value)} theme={theme} value={value} onChange={(text) => onChange(text ?? "")} options={{ ...options, ariaLabel: label }} onMount={(editor) => focus && editor.focus()} loading={null} /></div>;
}
