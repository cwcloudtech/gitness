---
description: "The Web IDE of Gitness: open, change and commit the files of a git or scion project from the browser, with an interface close to VS Code."
tags:
  - gitness
---

# Web IDE

Since version 1.15.0, the Web IDE opens a whole project in the browser, with an interface close to VS Code: you change several files, then commit them together. It works the same on a git project and on a [scion](./scion.md) one.

It's a page of Gitness, made with Monaco, the editor of VS Code. There is no server to install, and no code of VS Code itself.

![The changes of two files in the Web IDE, with their difference](/img/screenshots/en/web-ide.webp)

## Open it

- **Web IDE**, on the page of a project, a folder or a file.
- **Code > Open in the Web IDE**, on an open merge request: its branch opens.
- The key `.` in a project.

The addresses are the ones of GitLab: `/-/ide/project/<group>/<project>/edit/<branch>/-/<file>`.

The Developer role is needed to change the files. The others, and everyone on an archived project, can only read them.

## The files

A click shows a file, a double click keeps its tab open. The icon and the coloring come from the name of the file, or from its first line for a script without an extension. The status bar changes the language when it isn't the right one.

- **A right click** in the explorer creates, uploads, renames or deletes files and folders.
- **`Ctrl`/`⌘` + `p`** opens a file by its name, **`F1`** lists the commands.
- **The search** covers the files of the branch and what you haven't committed yet.
- **Markdown and SVG** have a preview.
- A file which isn't a text in UTF-8 can be renamed, replaced or deleted, but not edited.

What you change is kept in your browser, per project and per branch, until you commit it. It isn't sent to Gitness before that, so another browser doesn't have it.

## Commit

The third view, or `Ctrl`/`⌘` + `s`, lists the changes. A click on one shows the difference with the branch.

1. Stage some files with `+` to commit only those. With nothing staged, everything is committed.
2. Write the message.
3. Choose the current branch or a new one, which can open its merge request.

A protected branch where you can't push, a tag or a commit always goes to a new branch.

If the branch has moved since you opened it, its new version is loaded first. When a file you changed has also changed there, the commit stops and the difference opens: commit again once you have compared.

## Keyboard shortcuts

| | |
|---|---|
| `Ctrl`/`⌘` + `p` | Go to a file |
| `F1` or `Ctrl`/`⌘` + `Shift` + `p` | The commands |
| `Ctrl`/`⌘` + `s` | Commit |
| `Ctrl`/`⌘` + `Shift` + `e`, `f`, `g` | Files, search, changes |
| `Ctrl`/`⌘` + `b` | Side bar |
| `Ctrl`/`⌘` + `Shift` + `v` | Preview |
| `Alt` + `n`, `w`, `z` | New file, close the tab, word wrap |
| `Alt` + `PageUp`, `PageDown` | Previous tab, next tab |

The other ones are in the menus. The keys which the browser keeps for itself, such as `Ctrl` + `n` and `Ctrl` + `w`, use `Alt`.

## Not available

There is no terminal, no extension, no debugger, and no completion which knows the whole project. For these, [clone the project](./git.md).
