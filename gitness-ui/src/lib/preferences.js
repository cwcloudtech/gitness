import { loadLang } from "../i18n";
import { store } from "./store";

const keep = (key, value) => {
  try {
    localStorage.setItem(`gitness.${key}`, value);
  } catch {
    // Private mode.
  }
};

/** The mode on screen: light or dark. public/theme.js sets it before the first paint. */
export const theme = store(document.documentElement.dataset.theme || "light");
export const themeChoice = () => {
  try {
    return localStorage.getItem("gitness.theme") || "auto";
  } catch {
    return "auto";
  }
};

const dark = window.matchMedia("(prefers-color-scheme: dark)");
const apply = (choice) => {
  const mode = choice === "auto" ? (dark.matches ? "dark" : "light") : choice;
  document.documentElement.dataset.theme = mode;
  theme.set(mode);
};
dark.addEventListener("change", () => themeChoice() === "auto" && apply("auto"));

export const setTheme = (choice) => {
  keep("theme", choice);
  apply(choice);
};

/** Changes when the texts must be drawn again. */
export const language = store("");
export async function setLang(next) {
  await loadLang(next);
  keep("lang", next);
  language.set(next);
}
