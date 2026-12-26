import { loadLang, t } from "../i18n";
import type { Lang } from "../i18n";
import type { PublicAppearance, User } from "../types";
import { api } from "./api";
import { store } from "./store";
import { toast } from "../ui/toast";

const keep = (key: string, value: string) => {
  try {
    localStorage.setItem(`gitness.${key}`, value);
  } catch {
    // Private mode.
  }
};

const kept = (key: string, initial: string) => {
  try {
    return localStorage.getItem(`gitness.${key}`) || initial;
  } catch {
    return initial;
  }
};

// The numbers are GitLab's (theme_id, color_mode_id, color_scheme_id), the names are those of styles.css.
type Names = Record<number, string>;
export const themes: Names = { 3: "default", 1: "indigo", 4: "blue", 5: "green", 9: "red", 2: "gray" };
export const schemes: Names = { 1: "white", 2: "dark", 3: "solarized-light", 4: "solarized-dark", 5: "monokai", 7: "dracula", 6: "none" };
const modes: Names = { 1: "light", 2: "dark", 3: "auto" };
const oldThemes: Record<number, number> = { 6: 1, 7: 4, 8: 5, 10: 9 };
const idOf = (names: Names, name?: string) => Number(Object.keys(names).find((id) => names[Number(id)] === name));

/** The mode on screen: light or dark. public/theme.js sets the colors before the first paint. */
export const theme = store(document.documentElement.dataset.theme || "light");
/** What was chosen. mode: light, dark or auto. */
export interface Look {
  mode: string;
  accent: string;
  code: string;
  codeDark: string;
}
export type Part = keyof Look;
export const look = store<Look>({ mode: kept("theme", "auto"), accent: kept("accent", "default"), code: kept("code", "white"), codeDark: kept("codeDark", "dark") });

// Each part of the look: gitness's own choice, the field of the account and the one of the instance.
const parts: Record<Part, { initial: string; column: "color_mode_id" | "theme_id" | "color_scheme_id" | "dark_color_scheme_id"; name: "color_mode" | "theme" | "code_theme" | "dark_code_theme"; key: string }> = {
  mode: { initial: "auto", column: "color_mode_id", name: "color_mode", key: "theme" },
  accent: { initial: "default", column: "theme_id", name: "theme", key: "accent" },
  code: { initial: "white", column: "color_scheme_id", name: "code_theme", key: "code" },
  codeDark: { initial: "dark", column: "dark_color_scheme_id", name: "dark_code_theme", key: "codeDark" },
};
const every = Object.keys(parts) as Part[];
/** The parts which the user chose. Before gitness 1.8.2, all that the browser kept was a choice. */
export const chosen = store(kept("chosen", every.filter((k) => kept(parts[k].key, "")).join() || "-").split(",").filter((k): k is Part => k in parts));
let instance: Partial<PublicAppearance> = {};

const dark = window.matchMedia("(prefers-color-scheme: dark)");
const paint = () => {
  const { mode, accent, code, codeDark } = look.get();
  const shown = mode === "auto" ? (dark.matches ? "dark" : "light") : mode;
  Object.assign(document.documentElement.dataset, { theme: shown, accent, code: shown === "dark" ? codeDark : code });
  theme.set(shown);
};
dark.addEventListener("change", paint);

const show = (change: Partial<Look>) => {
  look.set((l) => ({ ...l, ...change }));
  const { mode, ...rest } = look.get();
  Object.entries({ theme: mode, ...rest }).forEach(([key, value]) => keep(key, value));
  keep("chosen", chosen.get().join() || "-");
  paint();
};

let signedIn = false;
const others = () => Object.fromEntries(every.filter((k) => !chosen.get().includes(k)).map((k) => [k, instance[parts[k].name] || parts[k].initial]));

/** The look of the instance, for what the user didn't choose. The API already gives it with an account. */
export function applyInstance(appearance?: PublicAppearance | null) {
  instance = appearance || {};
  if (!signedIn) show(others());
}

/** The choices of the account, on every browser. Without an account they stay in this one. */
export function applyAccount(user?: User | null) {
  signedIn = !!user;
  if (!user?.color_mode_id) return;
  chosen.set(every.filter((k) => user.chosen_appearance?.includes(parts[k].column)));
  show({
    mode: user.theme_id === 11 ? "dark" : modes[user.color_mode_id] || "auto",
    accent: themes[oldThemes[user.theme_id] || user.theme_id] || "default",
    code: schemes[user.color_scheme_id] || "white",
    codeDark: schemes[user.dark_color_scheme_id ?? 0] || "dark",
  });
}

const names: Record<Part, Names> = { mode: modes, accent: themes, code: schemes, codeDark: schemes };
export const setLook = (change: Partial<Look>) => {
  chosen.set((list) => [...new Set([...list, ...(Object.keys(change) as Part[])])]);
  show(change);
  if (!signedIn) return;
  api.put("/v1/user", Object.fromEntries((Object.entries(change) as [Part, string][]).map(([k, v]) => [parts[k].column, idOf(names[k], v)]))).then(() => toast.ok(t("Saved")), toast.error);
};
/** Back to the look of the instance. */
export const resetLook = async () => {
  if (signedIn) return applyAccount(await api.put<User>("/v1/user", Object.fromEntries(every.map((k) => [parts[k].column, ""]))));
  chosen.set([]);
  return show(others());
};
export const setTheme = (mode: string) => setLook({ mode });

/** Changes when the texts must be drawn again. */
export const language = store("");
export async function setLang(next: Lang) {
  await loadLang(next);
  keep("lang", next);
  language.set(next);
}
