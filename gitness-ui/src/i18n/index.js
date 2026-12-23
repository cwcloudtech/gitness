// The English text is the key, as in GitLab: only the other languages have a dictionary,
// loaded on demand. `pnpm run i18n` lists the missing texts.
export const LANGUAGES = { en: "English", fr: "Français", es: "Español", it: "Italiano", de: "Deutsch", ar: "العربية", zh: "中文", ru: "Русский" };
const loaders = {
  fr: () => import("./fr.js"), es: () => import("./es.js"), it: () => import("./it.js"), de: () => import("./de.js"),
  ar: () => import("./ar.js"), zh: () => import("./zh.js"), ru: () => import("./ru.js"),
};
// Where the dates and the numbers need more than the language: the digits of the Arabic
// interface are those of its code and of its versions.
const locales = { ar: "ar-u-nu-latn", zh: "zh-CN" };

let dictionary = {};
let plural = new Intl.PluralRules("en");
export let lang = "en";
export let locale = "en";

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
  locale = locales[next] || next;
  plural = new Intl.PluralRules(locale);
  document.documentElement.lang = { zh: "zh-Hans" }[next] || next;
  document.documentElement.dir = next === "ar" ? "rtl" : "ltr";
}

const fill = (out, vars) => {
  for (const k in vars) out = out.replaceAll(`{${k}}`, vars[k]);
  return out;
};

/** t("Delete {name}?", {name}) */
export const t = (text, vars) => fill(dictionary[text] ?? text, vars);

/** tn(3, "{n} commit", "{n} commits"). The languages with more forms have them all under the
 *  second text: {one, few, many, other}, the names of Intl.PluralRules. */
export const tn = (n, one, many) => {
  const forms = dictionary[many];
  const rule = plural.select(n);
  const text = typeof forms === "object" ? (forms[rule] ?? forms.other) : (t(rule === "one" ? one : many));
  return fill(text, { n: n.toLocaleString(locale) });
};
