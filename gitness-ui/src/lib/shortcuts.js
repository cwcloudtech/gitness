import { store, stored } from "./store";

/** What is open: null, "keys" (the list of the shortcuts) or the first text of the search, "" included. */
export const opened = store(null);
/** The page on screen, for the shortcuts: {menu, project, group}, or null without the top bar. */
export const place = store(null);
/** The shortcuts of one key may be turned off: they bother voice control and some keyboards. */
export const enabled = stored("shortcuts", true);

const mac = /Mac|iPhone|iPad/.test(navigator.platform);
/** The names of the keys on this computer. */
export const keyName = (key) => ({ mod: mac ? "⌘" : "Ctrl", shift: "⇧", enter: "↵" })[key] || key.toUpperCase();

/** "mod+k", "shift+p", "?"… The keys of an alphabet without a to z are named by their place. */
const pressed = (e) => {
  const place = /^Key([A-Z])$/.exec(e.code);
  const key = (/^[\x21-\x7e]$/.test(e.key) || !place ? e.key : place[1]).toLowerCase();
  const letter = /^[a-z]$/.test(key);
  return `${e.metaKey || e.ctrlKey ? "mod+" : ""}${letter && e.shiftKey ? "shift+" : ""}${key}`;
};

let first = "";
let since = 0;
/** Finds the action of a key, or of two in a row ("g i"). actions: {keys: function}. */
export const act = (e, actions) => {
  if (e.defaultPrevented || e.isComposing || e.repeat || ["Shift", "Control", "Alt", "Meta", "AltGraph"].includes(e.key) || document.querySelector("dialog[open]")) return;
  const key = pressed(e);
  const free = key.startsWith("mod+");
  if (!free && (!enabled.get() || e.target.closest?.("input, textarea, select, [contenteditable], .panel"))) return;
  const both = Date.now() - since < 1500 ? `${first} ${key}` : "";
  first = "";
  const run = actions[both] || actions[key];
  if (run) {
    e.preventDefault();
    run();
  } else if (!free) {
    first = key;
    since = Date.now();
  }
};
