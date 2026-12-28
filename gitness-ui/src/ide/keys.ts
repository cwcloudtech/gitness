import { keyName } from "../lib/shortcuts";

/** "mod+shift+p": the keys pressed, whatever the keyboard. */
export const pressed = (e: KeyboardEvent) => {
  const place = /^Key([A-Z])$/.exec(e.code);
  // With Alt, a Mac writes another letter.
  const key = (/^[\x21-\x7e]$/.test(e.key) || !place ? e.key : place[1]).toLowerCase();
  return `${e.metaKey || e.ctrlKey ? "mod+" : ""}${e.shiftKey ? "shift+" : ""}${e.altKey ? "alt+" : ""}${key}`;
};

const mac = keyName("mod") === "⌘";
export const shown = (keys: string) => keys.split("+").map((k) => (k === "alt" ? (mac ? "⌥" : "Alt") : k === "shift" && !mac ? "Shift" : keyName(k))).join(mac ? "" : "+");
