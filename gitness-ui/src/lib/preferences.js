import { loadLang, t } from "../i18n";
import { api } from "./api";
import { store } from "./store";
import { toast } from "../ui/toast";

const keep = (key, value) => {
  try {
    localStorage.setItem(`gitness.${key}`, value);
  } catch {
    // Private mode.
  }
};

const kept = (key, initial) => {
  try {
    return localStorage.getItem(`gitness.${key}`) || initial;
  } catch {
    return initial;
  }
};

// The numbers are GitLab's (theme_id, color_mode_id, color_scheme_id), the names are those of styles.css.
export const themes = { 3: "default", 1: "indigo", 4: "blue", 5: "green", 9: "red", 2: "gray" };
export const schemes = { 1: "white", 2: "dark", 3: "solarized-light", 4: "solarized-dark", 5: "monokai", 7: "dracula", 6: "none" };
const modes = { 1: "light", 2: "dark", 3: "auto" };
const oldThemes = { 6: 1, 7: 4, 8: 5, 10: 9 };
const idOf = (names, name) => Number(Object.keys(names).find((id) => names[id] === name));

/** The mode on screen: light or dark. public/theme.js sets the colors before the first paint. */
export const theme = store(document.documentElement.dataset.theme || "light");
/** What was chosen: {mode: light|dark|auto, accent, code, codeDark}. */
export const look = store({ mode: kept("theme", "auto"), accent: kept("accent", "default"), code: kept("code", "white"), codeDark: kept("codeDark", "dark") });

const dark = window.matchMedia("(prefers-color-scheme: dark)");
const paint = () => {
  const { mode, accent, code, codeDark } = look.get();
  const shown = mode === "auto" ? (dark.matches ? "dark" : "light") : mode;
  Object.assign(document.documentElement.dataset, { theme: shown, accent, code: shown === "dark" ? codeDark : code });
  theme.set(shown);
};
dark.addEventListener("change", paint);

const show = (change) => {
  look.set((l) => ({ ...l, ...change }));
  const { mode, ...rest } = look.get();
  Object.entries({ theme: mode, ...rest }).forEach(([key, value]) => keep(key, value));
  paint();
};

let signedIn = false;
/** The choices of the account, on every browser. Without an account they stay in this one. */
export function applyAccount(user) {
  signedIn = !!user;
  if (!user?.color_mode_id) return;
  show({
    mode: user.theme_id === 11 ? "dark" : modes[user.color_mode_id] || "auto",
    accent: themes[oldThemes[user.theme_id] || user.theme_id] || "default",
    code: schemes[user.color_scheme_id] || "white",
    codeDark: schemes[user.dark_color_scheme_id] || "dark",
  });
}

export const setLook = (change) => {
  show(change);
  if (!signedIn) return;
  const { mode, accent, code, codeDark } = look.get();
  api.put("/v1/user", { color_mode_id: idOf(modes, mode), theme_id: idOf(themes, accent), color_scheme_id: idOf(schemes, code), dark_color_scheme_id: idOf(schemes, codeDark) }).then(() => toast.ok(t("Saved")), toast.error);
};
export const setTheme = (mode) => setLook({ mode });

/** Changes when the texts must be drawn again. */
export const language = store("");
export async function setLang(next) {
  await loadLang(next);
  keep("lang", next);
  language.set(next);
}
