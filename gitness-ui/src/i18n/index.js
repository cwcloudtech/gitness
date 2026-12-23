// The English text is the key, as in GitLab: only the other languages have a dictionary,
// loaded on demand. `pnpm run i18n` lists the missing texts.
export const LANGUAGES = { en: "English", fr: "Français" };
const loaders = { fr: () => import("./fr.js") };

let dictionary = {};
export let lang = "en";

export const storedLang = () => {
  let stored;
  try {
    stored = localStorage.getItem("gitness.lang");
  } catch {
    // Private mode.
  }
  const wanted = stored || (navigator.language || "en").slice(0, 2).toLowerCase();
  return LANGUAGES[wanted] ? wanted : "en";
};

export async function loadLang(next) {
  dictionary = loaders[next] ? (await loaders[next]()).default : {};
  lang = next;
  document.documentElement.lang = next;
}

/** t("Delete {name}?", {name}) */
export const t = (text, vars) => {
  let out = dictionary[text] ?? text;
  for (const k in vars) out = out.replaceAll(`{${k}}`, vars[k]);
  return out;
};

/** tn(3, "{n} commit", "{n} commits"): French has the singular for 0 too. */
export const tn = (n, one, many) => t((lang === "fr" ? n < 2 : n === 1) ? one : many, { n: n.toLocaleString(lang) });
