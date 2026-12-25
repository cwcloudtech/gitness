---
title: "Scion tutorial: source control for AI agents"
sidebar_label: "Work with scion"
description: "Work with Scion on Gitness, a source control made for AI agents: changesets, merge requests, command line, storage in an S3 bucket and benchmark against git."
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

So this protocol isn't Anthropic's, which hasn't published its own. We would like the forges to agree on a common one: we suggest it in our [open letter to the open source forges](/open-letter).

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
  repo[("Packs<br/>disk or S3 bucket")]
  cli -- "gRPC, HTTP/2, TLS" --> proxy
  rust -- "gRPC, HTTP/2, TLS" --> proxy
  cli -- "REST: merge requests" --> proxy
  web --> proxy
  git -- "clone, fetch, push" --> proxy
  proxy -- "/scion.v1.*" --> rpc
  proxy -- "/api/v4" --> rest
  proxy --> http
  rpc --> store
  rest --> store
  http --> store
  store -- "ids, changesets, branches, commits" --> db
  store -- "files" --> repo
```

* The ids are BLAKE3 hashes of the content. The same content has the same id everywhere, so that a client checks what it receives and only sends what is missing.
* Each changeset is also a commit of git, with its sha. That's how the merge requests, the search and the pipelines work as usual, and how git still works, although [there is no git repository](#git-without-git).
* The tables of scion are beside the ones of GitLab, which don't change.

From a change to `main`:

```mermaid
sequenceDiagram
  autonumber
  participant W as Working copy
  participant S as gitness (scion.v1)
  participant D as PostgreSQL + packs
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

### Where a repository is kept

```mermaid
flowchart LR
  subgraph disk["By default: the disk"]
    direction TB
    a1["gitness-api"] & a2["gitness-api"] --> d1[("PostgreSQL<br/>branches, commits, small files")]
    a1 & a2 --> v[("Directory of the data<br/>packs, shared by all")]
  end
  subgraph s3["Option: an object storage"]
    direction TB
    b1["gitness-api"] & b2["gitness-api"] --> d2[("PostgreSQL<br/>branches, commits, small files")]
    b1 & b2 --> o[("S3 bucket<br/>packs")]
  end
```

A git project is a git repository on the disk. A scion one isn't: it's rows in PostgreSQL, and packs, which are files that never change. The packs are on the disk by default, or in an **object storage** which you choose [for a group or for a project](#storage-in-a-bucket).

* A change writes its commit, its files and the branch which moves in one transaction. It doesn't write on the disk, nor in the bucket.
* What is big goes straight to a pack: a file of more than 1 MB, or a push of more than 4 MB, once compressed.
* Every ten minutes, when the files in the database take more than 8 MB, they leave it for a pack, with only the differences between their versions.

No instance has a copy of its own, and no lock covers a whole project: two branches move at the same time, and sending a change waits for nobody. The landings on one branch go one after the other, since each one begins where the last one ended.

### Git, without git

The server doesn't run `git` for a scion project, and has no git repository for it. Yet `git clone` works. How?

**A git repository is only a set of objects, and git never looks at how the server keeps them.** It asks for them with a protocol, and checks the answer with their sha. So it's enough to give the right bytes:

1. **The objects.** A commit, a directory and a file have an exact format, and their sha is the SHA-1 of it. When a changeset arrives, Gitness writes the commit which git would have written, byte for byte, and keeps its sha beside the id of scion. A project has two names for the same content: BLAKE3 for scion, SHA-1 for git.
2. **The branches and the tags** are rows in PostgreSQL. To list them is a query.
3. **The protocol.** Gitness answers `git-upload-pack` (clone, fetch) and `git-receive-pack` (push) itself, over HTTP and SSH. To clone, git says what it wants and what it has. Gitness walks the commits, finds what is missing and sends it in a pack.
4. **The packs** are in the format of git. What was compressed once is sent as it is, without opening it.
5. **A push** goes the other way: Gitness reads the pack, checks each object, and makes changesets from the commits. Then the branch moves in a transaction, with the same rules as a landing: the rights, the protected branches, the merge requests and the pipelines.

```mermaid
sequenceDiagram
  autonumber
  participant G as git
  participant A as gitness-api
  participant P as PostgreSQL
  participant S as Packs
  G->>A: which branches?
  A->>P: names of the project
  A-->>G: main = 4f2a…
  G->>A: I want 4f2a…, I have 91c0…
  A->>P: commits between the two, and what they bring
  A->>S: these parts of the packs
  A-->>G: a pack
  Note over G: git checks every sha
```

The merges, the diffs, the blame and the archives are computed in the same way, in Go. We compared them with git 2.56 on thousands of commits. Two things aren't always the same: a diff may be cut in other places, and still apply, and a file added in a folder which the other side renamed stays where it was added.

The program `git` stays in the image for what is really git: the git projects, the conversions, and the exchanges with the other servers, such as an import by URL.

## Create the project

In the interface: *New project*, then *Repository type: Scion*. Or with the [command line](./cli.md):

```shell
gitness configure      # once: the address of the server and an access token
gitness project create shop --repository-type scion
```

With the API it's the optional `repository_type` of `POST /api/v4/projects`: `git` (by default) or `scion`. A project imported by URL can be a scion one: it keeps its commits.

With *Scion*, an owner of the group also chooses the *Storage* of the new project: *Inherit from the parent group* (the closest one which has chosen), the disk, or [a bucket](#storage-in-a-bucket) of its own. With the API, it's `scion_storage`, with the same fields as below.

### Convert an existing project

An owner of the project changes its type, from git to scion or back, in *Settings > General*, under the visibility. The commits keep their sha, and the issues, the merge requests, the comments and the pipelines stay. It's still risky for the contributors: warn them first.

* **From git to scion**: the clones of git go on working, with the same shas. A branch whose name scion doesn't have, `Feature/A` for example, can only be read: rename it before. The default branch must have a valid name.
* **From scion to git**: the scion clients stop working on the project, and their working copies are of no more use: the contributors send what they have before, then clone again with git. A change which is on no branch gets its own, `changes/<id>`. The identity of the changes, their revisions and the history of the branches in scion are lost: converting the project back doesn't bring them back.

If the project becomes a scion one again, `gitness scion` signs in by itself, but the changesets have new ids. In a working copy without any modification, go on with the current version of the branch:

```shell
gitness scion goto main
```

If it has modifications, clone the project again in another directory, and copy your files there. Another scion client needs a new token, with `gitness scion token`.

The server converts the repository in the background, which may take several minutes for a long history. Until the end, the repository is locked: everyone can read it, and nobody can change its branches nor its tags. When the conversion fails, the settings tell why, and the project stays as it was.

The old git repository stays seven days on the disk of the server, then it's deleted.

With the API: `POST /api/v4/projects/:id/conversion` with the `repository_type`, then `GET` on the same address to follow it.

### Update from a version before 1.12.0

Until 1.11, a scion project had a git repository on the server. The update converts them by itself:

1. The migration of the database plans it, and it begins five minutes later. Stop the instances of the version before.
2. Until its conversion ends, a project is read-only. The branches, the tags, the merge requests, the comments and the changes which wait stay.
3. The working copies of scion must be cloned again: the changesets have new ids. The ones of git don't change.

:::warning
The projects which are **in a bucket** with a version before must be converted to git before the update, then back to scion after it. Otherwise the migration stops, gives their names and changes nothing.
:::

[Make a backup](./backup.md) before, as for any update.

### Storage in a bucket

An owner chooses where the scion repositories are kept, in *Settings > General > Storage of the scion repositories*, of a group or of a project. The closest choice wins: the one of the project, then of its group, then of the groups above. Without any, it's the disk. *Disk of the instance* on a project keeps it there even if its group has a bucket.

Any storage with an S3 API works: give its address, the region, the bucket (which must exist), a folder if you want, and a key which can read, write and delete there. Gitness tries them before it saves them. The secret key is encrypted, and never shown again.

The existing repositories of the group then move in the background, with their wikis. Each one is read-only during its own move. The new projects go to the bucket at once. After a transfer to another group, the settings of the project offer to move it.

With the API, `GET`, `PUT` and `DELETE` (to inherit again) on `/api/v4/groups/:id/scion_storage` or `/api/v4/projects/:id/scion_storage`:

```shell
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "endpoint": "https://s3.fr-par.scw.cloud", "region": "fr-par", "bucket": "acme-scion", "access_key": "…", "secret_key": "…"}'
```

:::warning
With several instances which don't share a disk, move the repositories which are still on a disk **before** you start the second instance: only the one which has the disk can move them.
:::

### Scale out, without any state

The speed of the agents isn't the only gain. With its scion projects in a bucket, `gitness-api` is **really stateless**, and scales out as any other web service:

* start as many instances as you want, on any machine, with no NFS nor any other shared disk;
* each one reads and writes all the scion projects. There is no primary, nor a server which owns a repository;
* an instance can be stopped, replaced or lose its disk at any time: PostgreSQL and the bucket have everything, and it has no copy to build again.

For the whole instance to be stateless, three more things: the other files also go to an [object storage](./configuration.md#object-storage), the [SSH host keys](./scaling.md#the-ssh-host-keys) are given to all the instances, and no project uses git. **The git projects still need a directory which all the instances share.**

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

### Get only some folders

When the project is big and you work on a part of it:

```shell
gitness scion clone team/shop --sparse web/app --sparse docs
```

You get these folders, and the files which are directly in the folders above them (`README.md`, `web/package.json`), as `git sparse-checkout` does. The rest stays on the server: it isn't downloaded, and your changesets don't touch it. With the 11,964 files of the sources of Go, on one computer:

| | Files | Size | Time |
|---|---|---|---|
| The whole project | 11,964 | 158 MB | 3.8 s |
| `--sparse net/http` | 411 | 4.8 MB | 0.3 s |

You can change your mind at any time:

```shell
gitness scion sparse               # what you have
gitness scion sparse add api       # one more folder
gitness scion sparse remove docs   # one less
gitness scion sparse set web       # only this one
gitness scion sparse off           # the whole project
```

* A folder with changes which aren't in a changeset can't be closed: commit them first.
* A new file outside of your folders is refused by `commit`, since the project may already have one there: open its folder with `sparse add`.
* If a rebase has a conflict in a file you don't have, the file comes for you to solve it, then leaves with the `commit` which ends the rebase.

The Rust client has the same: `scion checkout main shop --sparse web/app`, then `scion sparse add` and `scion sparse remove`. It doesn't take the files of the folders above.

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
| `git clone --sparse` + `git sparse-checkout set` | `gitness scion clone --sparse`, `gitness scion sparse` |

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

A scion project is also a git one for those who prefer it: `git clone`, `git fetch` and `git push` work, over HTTP and SSH, with the tags, the partial clones and the shallow ones. A push follows the rules of git: when `main` moved, it's refused, and you rebase. Only a scion client lets the server do it.

* Each commit you push becomes a changeset, with the same sha.
* A commit you amend is another change. With `gitness scion amend`, it's a new revision of the same one.
* The name of a branch must be one that [scion has](#limits), otherwise the push is refused.

[How it works without any git repository](#git-without-git).

### Tags, releases and pipelines

They are the same as in a git project. The runners clone with git, the jobs upload their artifacts, and a job can create a release with its token, with the artifacts as assets.

* A tag is created with git, the API or the interface. The scion clients read it by its name: `gitness scion clone team/shop --ref v1.0`, `gitness scion goto v1.0`. They don't land on it, as a tag doesn't move.
* The tags, the releases and the artifacts stay when a project changes its type.
* The archives of the sources have the same files, but not always the same bytes as the ones of a git project. Don't compare their checksums after a conversion.

## Benchmark

:::note
These figures are the ones of versions 1.9.5 and 1.10.0, when a scion project still had a git repository on the server. The new ones, on the sources of Linux, are coming.
:::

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

### Disk or object storage

Does an object storage make it faster? **No: it's for scaling out and for the cost, not for the speed.** The same server, with version 1.10.0, once on its local disk and once with a bucket of SeaweedFS on the same computer:

<ScionBench of="storage" />

<details>
<summary>All the figures</summary>

| | Disk | S3 (SeaweedFS) |
|---|---|---|
| Read all the files, one client | 58 to 71 ms | 53 to 81 ms |
| Read all the files, 8 clients at once, median for each | 160 to 216 ms | 152 to 189 ms |
| 50 agents, 400 changes on `main` | 2.9 to 3.4 s | 4.3 to 4.8 s |
| 50 agents, each on its own branch, 400 changes | 1.5 to 1.8 s | 3.3 to 3.6 s |
| One agent on `main`, median of a commit | 7.1 to 7.7 ms | 8.6 to 9.1 ms |
| One agent on `main`, median of a landing | 6.0 to 6.4 ms | 6.5 to 7.0 ms |
| One agent, a commit with a file of 1 MB | 12 to 14 ms | 25 to 26 ms |

Three runs, two for the file of 1 MB.

</details>

* **Reading** costs the same: the files come from the copy or from the memory.
* **One agent** hardly sees a difference, as the small changes don't wait for the bucket.
* **Many agents on one project** wait more, since all its changes go through one journal, even on different branches. Two projects don't wait for each other.
* **An instance with an empty disk** needed 1.4 s for its first read of a repository of 15 MB in one pack, and 4.7 s for one with almost 8,000 changes which weren't packed yet. The next read took 20 to 40 ms.

So a SeaweedFS or a MinIO **on the same machine as Gitness brings nothing**: it's one more program, which writes on the same disk. It's useful when there are several machines, and it must then be on its own ones. We also killed an instance in the middle of the landings: nothing was lost, and both instances had the same branches.

These figures come from one computer. With a bucket further away, the changes of more than 128 KB and the first read take longer. The two instances shared its processor, so the gain of several machines wasn't measured.

### What the storage costs

The public prices of AWS in Paris, in December 2026 without taxes, for 100 GB of repositories during a month:

<ScionBench of="cost" />

| | Price | 100 GB for a month |
|---|---|---|
| Disk of one machine (EBS gp3) | $0.0928 per GB | $9.28 |
| Shared disk, for several machines (EFS Standard) | $0.33 per GB, plus $0.03 per GB read and $0.07 per GB written | $33, plus the traffic |
| Bucket (S3 Standard) | $0.024 per GB, $0.0053 for 1,000 writes, $0.42 for a million reads | $2.40, plus the requests |

The requests weigh little: a project which never stops sends about one pack every ten minutes, so 4,300 a month, for 2 cents. The changes of more than 128 KB add one write each, and each new instance reads each repository once.

The packs are also smaller than the files which git writes one by one: after 26,900 entries in its journal, our test repository took 15.8 MB in the bucket, and 418 MB in the directory of an instance, before any `git gc`.

What doesn't change: PostgreSQL has the objects of scion in both cases, and the journal too until it's packed. Each instance needs a small local disk for its copies. Other providers have other prices: look at the one of a GB, but also at the ones of the requests and of the outgoing traffic.

### What it doesn't say

* It's a single computer and a small repository. Anthropic writes about a history of 100 GB and millions of checkouts a day, on a distributed database: Gitness hasn't been measured there, and doesn't claim it.
* The landings on a same branch go one after the other. More servers don't make a single branch faster.
* Changes of the same lines still conflict, and somebody has to choose.

## Limits

* The compatibility is the one with CarterT27/scion. As Anthropic hasn't published its protocol, nobody can promise more.
* The names of the branches only have lowercase letters, digits, `.`, `_`, `-` and `/`.
* A changeset doesn't carry the signature of a git commit. A project imported by Gitness keeps its signed commits. With `scion-import`, they get another sha.
* A file added in a folder which was renamed meanwhile stays under the old name when it lands.
* The administration of the protocol (`scion redact`) isn't available.

The server needs HTTP/2 up to the API: see [the configuration](./configuration.md#scion).
