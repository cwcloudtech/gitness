import { stored } from "../lib/store";

export type View = "files" | "search" | "changes";
/** How the Web IDE is laid out in this browser. */
export const options = stored("ide", { view: "files" as View, side: true, width: 270, wrap: false, minimap: true, split: true, terminal: false, height: 240 });
