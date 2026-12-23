/** Reads the text of a diff: [{kind: "hunk"|"add"|"del"|"same"|"note", old, new, text}] */
export const parseDiff = (text) => {
  const out = [];
  let o = 0;
  let n = 0;
  const lines = (text || "").split("\n");
  if (lines.at(-1) === "") lines.pop();
  for (const line of lines) {
    const hunk = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)/.exec(line);
    if (hunk) {
      o = Number(hunk[1]);
      n = Number(hunk[2]);
      out.push({ kind: "hunk", text: line });
    } else if (line[0] === "+") out.push({ kind: "add", new: n++, text: line.slice(1) });
    else if (line[0] === "-") out.push({ kind: "del", old: o++, text: line.slice(1) });
    else if (line[0] === "\\") out.push({ kind: "note", text: line.slice(2) });
    else if (n) out.push({ kind: "same", old: o++, new: n++, text: line.slice(1) });
  }
  return out;
};

export const countDiff = (text) => {
  let add = 0;
  let del = 0;
  for (const { kind } of parseDiff(text)) kind === "add" ? add++ : kind === "del" && del++;
  return { add, del };
};

/** The two columns: the removed lines face the added ones. */
export const sideBySide = (lines) => {
  const rows = [];
  for (let i = 0; i < lines.length; ) {
    if (lines[i].kind !== "add" && lines[i].kind !== "del") {
      rows.push([lines[i], lines[i]]);
      i++;
      continue;
    }
    const del = [];
    const add = [];
    while (lines[i]?.kind === "del") del.push(lines[i++]);
    while (lines[i]?.kind === "add") add.push(lines[i++]);
    for (let j = 0; j < Math.max(del.length, add.length); j++) rows.push([del[j], add[j]]);
  }
  return rows;
};
