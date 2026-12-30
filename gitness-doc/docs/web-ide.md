---
title: Web IDE with a terminal, in your browser
sidebar_label: Web IDE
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

## Terminal

Since version 1.15.1, `Ctrl` + `` ` `` opens a terminal below the editor, and so do **View > Terminal** and its button in the status bar.

![The terminal of the Web IDE, with git and gitness](/img/screenshots/en/web-ide-terminal.webp)

`+` opens other terminals, each in its tab with its own directory, history and command. `Ctrl` + `Shift` + `` ` `` does it from the keyboard.

It runs entirely in your browser: there is no machine behind it, and [no compute to pay for](#no-cloud-machine). It works on the files of the Web IDE, with what you haven't committed yet. The `*` after the branch says that there are changes to commit.

| | |
|---|---|
| Files | `ls`, `cd`, `pwd`, `cat`, `head`, `tail`, `wc`, `find`, `grep` |
| Text | `sed`, `awk`, `sort`, `uniq`, `xargs`, `echo` |
| Changes | `touch`, `mkdir`, `cp`, `mv`, `rm`, `sed -i` |
| Git | `git status`, `diff`, `add`, `restore`, `reset`, `rm`, `mv`, `commit`, `log`, `show`, `branch`, `switch`, `checkout`, `pull`, `push`, `tag`, `remote`, `grep` |
| Python | `python`, [with its standard library](#python) |
| Gitness | `gitness`, the [command line](./cli.md), on the project and the branch which are open |

`|`, `>`, `>>`, `<`, `&&`, `||`, `;` and the names with `*` work. `Tab` completes the commands, the files, the branches and the subcommands of `gitness`. The arrows go through the history, and `Ctrl` + `c` stops a command.

```shell
grep -rl oldName src | xargs sed -i 's/oldName/newName/g'
git diff
git switch -c rename
git commit -am "Rename oldName"
gitness mr create --title "Rename oldName"
```

`git` works the same on a scion project. Two things differ from the one of your machine:

- `git commit` sends the commit to the branch at once, so `git push` has nothing left to send. With nothing staged, it commits nothing, unless you add `-a`.
- `merge`, `rebase`, `stash` and `clone` aren't there. A merge request merges, and each branch keeps its own changes.

[`gitness tui`](./cli.md#tui) works there. `gitness configure`, `gitness scion` and `gitness ai` need a machine: they aren't there either.

### Python

Since version 1.15.3, Python 3.14 is in the terminal, with nothing to install. It's the real CPython, compiled to WebAssembly by [Pyodide](https://pyodide.org), with its standard library: `json`, `csv`, `re`, `sqlite3`, `unittest`, `asyncio`…

```shell
python tools/report.py --year 2026
cat data.csv | python -c 'import csv, sys; print(len(list(csv.reader(sys.stdin))))'
python -m unittest
```

`python` alone is interactive: `Ctrl` + `d` or `exit()` leaves it.

The scripts see the files of the project, with what you haven't committed yet. What they write, rename or delete becomes a change of the Web IDE once they end, or after each line in the interactive mode. A script which you stop with `Ctrl` + `c` changes nothing.

It runs in your browser, which has its limits:

- `pip` and the packages of PyPI aren't there.
- The scripts have no network, so a script of the repository can't call Gitness with your session. They don't have your token either.
- There are no threads and no other programs: `subprocess` fails.
- `input()` only reads what comes from a tube: `echo "text" | python script.py`.

To run an application or its whole tests, use a [pipeline](./ci-cd.md).

### Its token

Each time a terminal opens, Gitness makes an access token for `git` and `gitness`, with your rights. It's named `web-ide-` and 6 characters, and it's valid for 2 hours. It's revoked when you close the tab, the terminal or the page. If the terminal stays open longer, a new one replaces it. The token never goes into the files nor the history of the terminal.

### No cloud machine

With its files, its shell commands, git, Python and `gitness`, this terminal is like a whole operating system which your browser loads with WebAssembly. There is no virtual machine: each tool is made for the browser, and `git` works with the API of Gitness.

With most of the forges, typing a `git` command in the browser takes a machine in the cloud. The Web IDE of GitLab only has a terminal with a [workspace](https://docs.gitlab.com/user/workspace/), in a Kubernetes cluster that you provide. The web editor of GitHub has [no terminal](https://docs.github.com/en/codespaces/the-githubdev-web-based-editor), and Codespaces rents a virtual machine.

We think that a web IDE shouldn't become a cloud environment. It should run on your computer, in a browser and nothing else, with as little as possible to install. For what needs a real machine, like a build or a whole test suite, there are the [pipelines](./ci-cd.md).

### What it downloads

`python` (6.3 MB), `gitness` (5 MB) and `awk` (1.4 MB) are compiled to WebAssembly. The browser only downloads each one when you first use it, never when a page of Gitness opens.

If you serve the interface with your own proxy and a `Content-Security-Policy`, allow `'wasm-unsafe-eval'` in `script-src` for `/assets/cli.worker-*.js` and `/assets/python.worker-*.js`. The image of Gitness already does it, for these files only.

## Keyboard shortcuts

| | |
|---|---|
| `Ctrl`/`⌘` + `p` | Go to a file |
| `F1` or `Ctrl`/`⌘` + `Shift` + `p` | The commands |
| `Ctrl`/`⌘` + `s` | Commit |
| `Ctrl`/`⌘` + `Shift` + `e`, `f`, `g` | Files, search, changes |
| `Ctrl`/`⌘` + `b` | Side bar |
| `Ctrl` + `` ` `` or `Ctrl`/`⌘` + `j` | Terminal |
| `Ctrl` + `Shift` + `` ` `` or `Alt` + `t` | New terminal |
| `Ctrl`/`⌘` + `Shift` + `v` | Preview |
| `Alt` + `n`, `w`, `z` | New file, close the tab, word wrap |
| `Alt` + `PageUp`, `PageDown` | Previous tab, next tab |

The other ones are in the menus. The keys which the browser keeps for itself, such as `Ctrl` + `n` and `Ctrl` + `w`, use `Alt`.

## Not available

There is no extension, no debugger, and no completion which knows the whole project. The terminal has no other program than the ones above: nothing builds or runs your project. For these, [clone the project](./git.md).
