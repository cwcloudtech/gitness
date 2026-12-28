import { FiDownload, FiUpload } from "react-icons/fi";
import { t, tn } from "../i18n";
import { api } from "../lib/api";
import { Action } from "./controls";
import { attempt, toast } from "./toast";

interface Imported {
  created: string[];
  replaced: string[];
  /** What was already given by a group above. */
  kept?: string[];
  /** The labels which the boards were missing. */
  labels?: string[];
  errors: { index: number; name: string; error: string }[];
}
interface JsonFilesProps {
  /** The address, which -export and -import complete. */
  path: string;
  /** The key of the list in the file. */
  name: string;
  /** There is something to export. */
  some: boolean;
  chosen?: number[];
  /** In the head of a card. */
  small?: boolean;
  /** What the import says. */
  title: string;
  /** What it answers to another file. */
  wrong: string;
  /** What it says at the end. */
  told: (done: Imported) => string;
  /** Without it, there is only the export. */
  onDone?: () => void;
}

export const rulesTold = (r: Imported) => t("Rules added: {created}, replaced: {replaced}, refused: {errors}", { created: r.created.length, replaced: r.replaced.length, errors: r.errors.length });

/** The export and the import of a list, in a JSON file. */
export function JsonFiles({ path, name, some, chosen = [], small, title, wrong, told, onDone }: JsonFilesProps) {
  const save = async () => {
    const data = await api.get(`${path}-export`, chosen.length ? { ids: chosen.join(",") } : undefined);
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2) + "\n"], { type: "application/json" }));
    a.download = `gitness_${name}.json`;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  const load = (file: File) => attempt(async () => {
    let data: Record<string, unknown> | null | undefined;
    try {
      data = JSON.parse(await file.text());
    } catch { /* told below */ }
    if (!Array.isArray(data?.[name])) throw new Error(wrong);
    const r = await api.post<Imported>(`${path}-import`, { [name]: data[name] });
    toast.ok(told(r));
    r.errors.forEach((e) => toast.error(`${e.name || `#${e.index + 1}`}: ${e.error}`));
    onDone?.();
  }, "");
  return (
    <>
      {some && <Action small={small} icon={FiDownload} done="" run={save}>{chosen.length ? tn(chosen.length, "Export {n} rule", "Export {n} rules") : t("Export")}</Action>}
      {onDone && <span className={`btn btn-default pick-file${small ? " btn-sm" : ""}`}><FiUpload aria-hidden />{t("Import")}<input type="file" accept=".json,application/json" aria-label={title} onChange={(e) => { const [file] = e.target.files!; e.target.value = ""; if (file) load(file); }} /></span>}
    </>
  );
}
