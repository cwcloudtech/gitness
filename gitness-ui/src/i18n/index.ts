// The English text is the key, as in GitLab: only the other languages have a dictionary,
// loaded on demand. `pnpm run i18n` lists the missing texts.
export const LANGUAGES = { en: "English", fr: "Français", es: "Español", it: "Italiano", de: "Deutsch", ar: "العربية", zh: "中文", ru: "Русский" };
export type Lang = keyof typeof LANGUAGES;
/** The texts of a language, by their English. */
export type Dictionary = Record<string, string | Partial<Record<Intl.LDMLPluralRule, string>>>;

const loaders: Partial<Record<Lang, () => Promise<{ default: Dictionary }>>> = {
  fr: () => import("./fr"), es: () => import("./es"), it: () => import("./it"), de: () => import("./de"),
  ar: () => import("./ar"), zh: () => import("./zh"), ru: () => import("./ru"),
};
// Where the dates and the numbers need more than the language: the digits of the Arabic
// interface are those of its code and of its versions.
const locales: Partial<Record<Lang, string>> = { ar: "ar-u-nu-latn", zh: "zh-CN" };

let dictionary: Dictionary = {};
let plural = new Intl.PluralRules("en");
export let lang: Lang = "en";
export let locale = "en";

const isLang = (x: string): x is Lang => x in LANGUAGES;
export const storedLang = (): Lang => {
  let stored: string | null = null;
  try {
    stored = localStorage.getItem("gitness.lang");
  } catch {
    // Private mode.
  }
  const wanted = stored || (navigator.language || "en").slice(0, 2).toLowerCase();
  return isLang(wanted) ? wanted : "en";
};

export async function loadLang(next: Lang) {
  dictionary = (await loaders[next]?.())?.default ?? {};
  lang = next;
  locale = locales[next] || next;
  plural = new Intl.PluralRules(locale);
  document.documentElement.lang = next === "zh" ? "zh-Hans" : next;
  document.documentElement.dir = next === "ar" ? "rtl" : "ltr";
}

type Value = string | number;
/** The variables of a text, read in the text itself. A text which isn't known here may have any. */
type Holes<T extends string> = T extends `${string}{${infer Name}}${infer Rest}` ? Name | Holes<Rest> : never;
type Vars<T extends string> = string extends T ? [vars?: Record<string, Value>] : [Holes<T>] extends [never] ? [] : [vars: Record<Holes<T>, Value>];

const fill = (out: string, vars?: Record<string, Value>) => {
  for (const k in vars) out = out.replaceAll(`{${k}}`, String(vars[k]));
  return out;
};

/** t("Delete {name}?", {name}) */
export const t = <T extends string>(text: T, ...[vars]: Vars<T>) => {
  const own = dictionary[text];
  return fill(typeof own === "string" ? own : text, vars);
};

/** tn(3, "{n} commit", "{n} commits"). The languages with more forms have them all under the
 *  second text: {one, few, many, other}, the names of Intl.PluralRules. */
export const tn = (n: number, one: string, many: string) => {
  const forms = dictionary[many];
  const rule = plural.select(n);
  const text = typeof forms === "object" ? (forms[rule] ?? forms.other ?? many) : (t(rule === "one" ? one : many));
  return fill(text, { n: n.toLocaleString(locale) });
};
