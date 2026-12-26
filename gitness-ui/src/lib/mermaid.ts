import mermaid from "mermaid";

let count = 0;
let last: Promise<unknown> = Promise.resolve();

/** The SVG of a diagram. One at a time: Mermaid's settings are shared by the page. */
export const draw = (text: string, dark: boolean) => {
  const run = async () => {
    mermaid.initialize({ startOnLoad: false, securityLevel: "strict", suppressErrorRendering: true, theme: dark ? "dark" : "default", fontFamily: "system-ui, sans-serif" });
    return (await mermaid.render(`mermaid-${++count}`, text)).svg;
  };
  const drawn = last.then(run, run);
  last = drawn;
  return drawn;
};
