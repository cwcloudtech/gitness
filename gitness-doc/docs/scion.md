---
mdx:
  format: mdx
tags:
  - gitness
  - scion
  - CLI
---

# Work with scion

A project of Gitness is a **git** one or a **scion** one. You choose when you create it, and git is the default. Both have the same files, merge requests, comments and pipelines: what differs is how the code gets there.

## What scion is

Anthropic described in [Redesigning source control](https://www.anthropic.com/research/redesigning-source-control) a source control where the history stays on the server and where the clients, people or agents, are always online. The article gives the architecture, but neither the code nor the format of the messages.

[CarterT27/scion](https://github.com/CarterT27/scion) is an independent implementation in Rust, under the Apache 2.0 licence, with a written specification. **Gitness speaks its protocol, `scion.v1`**, and its client works with Gitness. Thanks to its author: the protocol, its rules and the reference vectors of our tests come from there. Neither project is affiliated with Anthropic.

## The words

| | |
|---|---|
| **Changeset** | A state of all the files, with its parent, its author and its message. Its id comes from its content: `c1ee58…`. It's the commit of git |
| **Change** | What you are working on. It keeps the same id when you amend it or move it: `822ae3a2dbb8…` |
| **Revision** | One of the successive changesets of a change |
| **Land** | Put changes on a branch. The server rebases them itself |

There is no local commit, no staging area and no `push`: `commit` sends the change right away, and it waits there, on no branch, until it lands or gets a merge request.

```mermaid
flowchart BT
  subgraph main["main"]
    m1["Add the prices"]
    m2["Set two prices"]
  end
  subgraph change["change 822ae3a2dbb8"]
    r1["c1ee58…<br/>revision 1"]
    r2["c1fe9c…<br/>revision 2"]
    r3["c1ca00…<br/>revision 3"]
  end
  m2 --> m1
  r1 --> m1
  r2 --> m1
  r3 --> m2
  r1 -. amend .-> r2
  r2 -. rebase .-> r3
```

Three revisions, one change: the comments of the merge request stay on the same thing.

## The architecture of the protocol

```mermaid
flowchart TB
  subgraph clients["Clients"]
    cli["gitness scion"]
    rust["scion (Rust)"]
    git["git"]
    web["Browser"]
  end
  proxy["Reverse proxy"]
  subgraph api["gitness-api"]
    rpc["scion.v1 (gRPC)"]
    rest["REST API"]
    http["git HTTP / SSH"]
    store["Changesets, changes, merges"]
  end
  db[("PostgreSQL<br/>gitness_scion_*")]
  repo[("Git repository<br/>of the project")]
  cli -- "gRPC, HTTP/2, TLS" --> proxy
  rust -- "gRPC, HTTP/2, TLS" --> proxy
  cli -- "REST: merge requests" --> proxy
  web --> proxy
  git -- "clone, fetch" --> proxy
  proxy -- "/scion.v1.*" --> rpc
  proxy -- "/api/v4" --> rest
  proxy --> http
  rpc --> store
  rest --> store
  store -- "ids, changesets, branches" --> db
  store -- "files, commits" --> repo
  http --> repo
```

* The ids are BLAKE3 hashes of the content. The same content has the same id everywhere, so that a client checks what it receives and only sends what is missing.
* Each changeset is also a commit in the git repository of the project. That's how the merge requests, the search and the pipelines work as usual, and how `git clone` still works.
* The tables of scion are beside the ones of GitLab, which don't change.

From a change to `main`:

```mermaid
sequenceDiagram
  autonumber
  participant W as Working copy
  participant S as gitness (scion.v1)
  participant D as PostgreSQL + git
  W->>S: clone: Resolve main, GetObjects
  S-->>W: trees and files
  Note over W: You change files
  W->>S: commit: HasObjects, UploadObjects
  Note right of S: Only what the server doesn't have
  W->>S: CreateChangeset (parent, delta, message, change)
  S->>D: changeset + its git commit
  S-->>W: the id of the changeset
  W->>S: land main
  S->>D: rebase on the tip, new version of main
  alt The same lines have changed on main
    S-->>W: MERGE_CONFLICT
    Note over W: rebase, resolve, commit, land
  else
    S-->>W: new tip, version 3
  end
```

## Create the project

In the interface: *New project*, then *Repository type: Scion*. Or with the [command line](./cli.md):

```shell
gitness configure      # once: the address of the server and an access token
gitness project create shop --repository-type scion
```

With the API it's the optional `repository_type` of `POST /api/v4/projects`: `git` (by default) or `scion`. A project imported by URL can be a scion one: it keeps its commits.

### Convert an existing project

An owner of the project changes its type, from git to scion or back, in *Settings > General*, under the visibility. The commits keep their sha, and the issues, the merge requests, the comments and the pipelines stay. It's still risky for the contributors: warn them first.

* **From git to scion**: `git push` is refused from then on, so the contributors push what they have before, then work with a scion client. The scripts and the jobs which push stop working. A branch whose name scion doesn't have, `Feature/A` for example, can only be read: rename it before. The default branch must have a valid name.
* **From scion to git**: the scion clients stop working on the project, and their working copies are of no more use: the contributors send what they have before, then clone again with git. A change which is on no branch gets its own, `changes/<id>`. The identity of the changes, their revisions and the history of the branches in scion are lost: converting the project back doesn't bring them back.

The server converts the repository in the background, which may take several minutes for a long history. Until the end, the repository is locked: everyone can read it, and nobody can change its branches nor its tags. When the conversion fails, the settings tell why, and the project stays as it was.

With the API: `POST /api/v4/projects/:id/conversion` with the `repository_type`, then `GET` on the same address to follow it.

## Work with the CLI

### Get the files

```shell
gitness scion clone team/shop
cd shop
```

```
shop: c12597b62a1634 of main, 0 files
```

The working copy follows `main`, or the branch given with `--ref`. It has no history: the server does. The `.gitignore` files count, as with git.

### Send a change

```shell
gitness scion status
gitness scion diff
gitness scion commit -m "Set the price of the apple"
```

```
Committed c166ca72155715: 1 file
```

There's nothing to add before: all the files count, or only the ones you name (`gitness scion commit -m "…" prices.txt`). `gitness scion restore prices.txt` gives up a modification.

A second `commit` makes a second change on top of the first one: a stack.

If a command can't reach the server through a proxy, it says so after 15 seconds at most. The CLI uses the one of `HTTPS_PROXY`: unset it when it isn't needed, or add your server to `NO_PROXY`.

### Correct it

```shell
gitness scion amend                      # with the changes of the files
gitness scion amend -m "A better title"  # with another message
```

```
Amended as c1fe9c74d0714c: 1 file. The change is still 822ae3a2dbb837d21e3c94675604827f
```

### Have it reviewed

```shell
gitness scion mr
```

It opens the merge request of your stack, whose title is the one of your last change. You then discuss, comment on lines, approve and merge as with git. Each `amend` updates it, and *Changes* compares the versions.

What was sent without a merge request is in *Merge requests > Changes to review*, where a button opens one, and here:

```shell
gitness scion changes
gitness scion branch 822ae3a2dbb8   # its branch, changes/822ae3a2dbb8, for a merge request
```

To try the merge request of someone else: `gitness scion goto changes/822ae3a2dbb8`.

### Land it without a review

```shell
gitness scion land
```

```
c11d96e3c9a5fd is on main (version 2): 1 changeset landed
```

It's the `git push` of someone who may push to the branch: a protected one refuses the others. You don't have to be up to date, since the server rebases your changes. `--ref` lands on another branch, and creates it when needed.

### Follow the branch, solve a conflict

```shell
gitness scion rebase
```

```
Conflict: prices.txt
Error: the rebase waits: solve the conflicts, run gitness scion resolve <path> for each file, then gitness scion commit (or gitness scion rebase --abort)
```

The file has both sides. `ours` is the branch, `theirs` is your change:

```
<<<<<<< ours
apple 2
||||||| base
apple
=======
apple 1
>>>>>>> theirs
```

Keep what is right, remove the markers, then:

```shell
gitness scion resolve prices.txt
gitness scion commit
```

The other changes of the stack follow. `gitness scion rebase --abort` goes back to where you were.

### Read the history

```shell
gitness scion log -n 5
gitness scion log --path prices.txt
gitness scion show c166ca72
gitness scion blame prices.txt
gitness scion cat prices.txt main
gitness scion goto c166ca72       # then "goto main" to come back
```

A revision is the name of a branch, the beginning of an id, `main~1` for the one before, `main@2` for the version 2 of the branch, or `git:<sha>` for a commit.

### From git to scion

| git | scion |
|---|---|
| `git clone` | `gitness scion clone` |
| `git add` + `git commit` + `git push` on a branch | `gitness scion commit` |
| `git commit --amend` + `git push --force` | `gitness scion amend` |
| `git pull --rebase` | `gitness scion rebase` |
| `git add` + `git rebase --continue` | `gitness scion resolve` + `gitness scion commit` |
| `git push origin HEAD:main` | `gitness scion land` |
| `git switch`, `git checkout <sha>` | `gitness scion goto` |
| `git restore` | `gitness scion restore` |

New to git too? There's [a tutorial](./git.md).

## With the Rust client

### Install it

[CarterT27/scion](https://github.com/CarterT27/scion) publishes no binary: you build its client, `scion`, on your computer. It needs Rust and the compiler of Protocol Buffers, `protoc`:

```shell
# macOS
brew install rustup protobuf
export PATH="$(brew --prefix rustup)/bin:$PATH"   # to keep in your ~/.zshrc

# Debian, Ubuntu
sudo apt install build-essential curl git protobuf-compiler
curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh
. "$HOME/.cargo/env"
```

Then the client itself. The build takes a few minutes, and puts `scion` in `~/.cargo/bin`:

```shell
rustup toolchain install 1.98.0 --profile minimal
cargo +1.98.0 install --locked --git https://github.com/CarterT27/scion scion-cli
export PATH="$HOME/.cargo/bin:$PATH"   # to keep in your ~/.zshrc or ~/.bashrc
scion --help
```

The same `cargo` command with `--force` updates it, and `cargo uninstall scion-cli` removes it. You only need the client: the server is Gitness.

### Use it

Give it the address of the server and a session of 12 hours:

```shell
eval "$(gitness scion token -p team/shop)"
scion checkout main shop
cd shop && scion status
```

Without the CLI of Gitness, `scion login` shows a code to enter in the interface, where you choose the project. For a script, an access token with the scope `api` or `write_repository` is the secret, and the project is the name of the service:

```shell
export SCION_ENDPOINT=https://gitness.example.com
SCION_SERVICE_SECRET=glpat-... scion login --service team/shop
```

A session is for one project, with your rights on it. The working copies of the two clients aren't interchangeable, but they can follow the same project.

## With git

`git clone` and `git fetch` work, so the pipelines do too. `git push` is refused, since git doesn't know the changes: its message says so.

## Benchmark

import ScionBench from '@site/src/components/ScionBench';

Does it hold when many agents land on the same branch? We measured it on one computer: Apple M1, containers with 8 CPUs and 8 GB for the clients, the server and PostgreSQL 13 together. The project is the source code of Gitness, 768 files and 11.5 MB. Its pipelines are off.

### Against git

The same server, a git project and a scion one, and the real clients: `git` and `gitness scion`. Each agent has its own copy, changes its own files, so there is never a conflict, and sends them to `main` at the same time as the others. When git refuses a push, the agent does `git pull --rebase` and pushes again.

<ScionBench of="git" />

<details>
<summary>All the figures</summary>

| Agents × changes | | Until all is on `main` | Median for a change | 95 % of the changes under | Refused pushes |
|---|---|---|---|---|---|
| 1 × 10 | git | 1.5 s | 0.13 s | 0.22 s | 0 |
| | scion | 1.2 to 1.3 s | 0.13 to 0.14 s | 0.16 s | 0 |
| 10 × 3 | git | 7.5 to 8.5 s | 1.4 to 1.8 s | 5.2 to 6.4 s | 172 to 201 |
| | **scion** | **1.2 to 1.3 s** | **0.4 s** | **0.6 s** | **0** |
| 20 × 3 | git | 23 to 29 s | 3.7 to 4.4 s | 19 to 22 s | 777 to 790 |
| | **scion** | **2.4 to 2.6 s** | **0.7 to 0.8 s** | **1.2 s** | **0** |

</details>

A single agent goes as fast with both. Together, the agents with git spend their time starting again, as only one push wins each time. With scion, the server does the rebase: each change is sent once.

### The server alone

A small program sends the messages of the protocol without a working copy, to load the server more. Version 1.9.5 keeps the objects which don't change in memory, starts fewer git processes and only locks the branch which moves, instead of the whole project:

<ScionBench of="server" />

<details>
<summary>All the figures</summary>

| | 1.9.4 | 1.9.5 |
|---|---|---|
| Read all the files, one client | 223 to 231 ms | 54 to 67 ms |
| Read all the files, 8 clients at once, median for each | 512 to 571 ms | 146 to 235 ms |
| 50 agents, 400 changes on `main` | 6.2 to 6.4 s | 2.8 to 3.8 s |
| 50 agents, each on its own branch, 400 changes | 3.9 to 4.1 s | 1.5 to 1.7 s |
| 50 agents on `main`, median of a commit | 451 to 452 ms | 14 to 15 ms |
| 50 agents on `main`, median of a landing | 281 to 299 ms | 335 to 362 ms |

</details>

With 50 agents on `main`, a landing alone takes a little longer: the commits hardly wait any more, so more changes are in the queue of the branch at the same time. A change, commit and landing together, still gets there about twice as fast.

Each figure is the range of two to four runs, and each bar is the middle of it. After each one, all the changes were on `main`, none lost.

### What it doesn't say

* It's a single computer and a small repository. Anthropic writes about a history of 100 GB and millions of checkouts a day, on a distributed database: Gitness hasn't been measured there, and doesn't claim it.
* The landings on a same branch go one after the other. More servers don't make a single branch faster.
* A clone takes all the files of the branch: there is no partial checkout with `gitness scion`.
* Changes of the same lines still conflict, and somebody has to choose.

## Limits

* The compatibility is the one with CarterT27/scion. As Anthropic hasn't published its protocol, nobody can promise more.
* The names of the branches only have lowercase letters, digits, `.`, `_`, `-` and `/`.
* A changeset doesn't carry the signature of a git commit. A project imported by Gitness keeps its signed commits. With `scion-import`, they get another sha.
* A scion project can't be [synchronised](./synchronize.md) from another instance.
* The administration of the protocol (`scion redact`) isn't available.

The server needs HTTP/2 up to the API: see [the configuration](./configuration.md#scion).
