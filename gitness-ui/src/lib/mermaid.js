import mermaid from "mermaid";

let count = 0;
let last = Promise.resolve();

/** The SVG of a diagram. One at a time: Mermaid's settings are shared by the page. */
export const draw = (text, dark) => {
  const run = async () => {
    mermaid.initialize({ startOnLoad: false, securityLevel: "strict", suppressErrorRendering: true, theme: dark ? "dark" : "default", fontFamily: "system-ui, sans-serif" });
    return (await mermaid.render(`mermaid-${++count}`, text)).svg;
  };
  last = last.then(run, run);
  return last;
};
