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

So this protocol isn't Anthropic's, which hasn't published its own. We would like the forges to agree on a common one, and we invite them to a discussion group to freeze its specification in our [open letter to the open source forges](/open-letter).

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

Any storage with an S3 API works: give its address, the region, the bucket (which must exist, unless [CWCloud creates it](#have-the-bucket-created)), a folder if you want, and a key which can read, write and delete there. Gitness tries them before it saves them. The secret key is encrypted, and never shown again.

The existing repositories of the group then move in the background, with their wikis. Each one is read-only during its own move. It works in every direction: from the disk to a bucket, from a bucket to another one, and back to the disk. The former place is emptied an hour after the move. The new projects go to the bucket at once. After a transfer to another group, the settings of the project offer to move it.

With the API, `GET`, `PUT` and `DELETE` (to inherit again) on `/api/v4/groups/:id/scion_storage` or `/api/v4/projects/:id/scion_storage`:

```shell
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "endpoint": "https://s3.fr-par.scw.cloud", "region": "fr-par", "bucket": "acme-scion", "access_key": "…", "secret_key": "…"}'
```

:::warning
With several instances which don't share a disk, move the repositories which are still on a disk **before** you start the second instance: only the one which has the disk can move them.
:::

#### Have the bucket created

An administrator can connect the instance to [CWCloud](https://console.cwcloud.tech), in *Admin > Infrastructure*, with the API key of an **administrator** of CWCloud and the address of its API if it isn't the public one. When CWCloud already sends [the e-mails](./emails.md), *Reuse the CWCloud connection as the infrastructure provider* takes its address and its key instead. The key is encrypted and never shown again, and only the server talks to CWCloud.

*Create the bucket* then appears with *Object storage (S3)*, for a new scion project and in the settings of a project or of a group. Choose the provider and the region: nothing else is asked.

* The bucket is private. It has the name of the project, or of the group in its settings, and CWCloud adds a few characters which make it unique. Gitness keeps the real name, which the settings show.
* The creation takes from a few seconds to a few minutes. Gitness waits for the bucket and its key, tries them, then saves them. If something fails, nothing is saved, and the project isn't created.
* If the API key isn't, or isn't anymore, the one of an administrator of CWCloud, Gitness answers that you don't have the right to create a bucket on the infrastructure (403).
* If the provider doesn't implement it, the answer is a 405, at once and without creating anything: choose another one. The same goes for a key which it can't renew: replace it by hand.
* When CWCloud creates the bucket without a key, the form asks for its access key and its secret key.
* Everyone who can choose the storage of a project or of a group can create a bucket, on the account of the instance at CWCloud.
* Gitness never deletes a bucket: neither with the project, nor after a failure. Look for the ones you don't need in the console of CWCloud.

With the API, `GET /v1/infrastructure/clouds` and `GET /v1/infrastructure/regions?cloud={cloud}` give the choices:

```shell
curl -X PUT -H "PRIVATE-TOKEN: $TOKEN" -H "Content-Type: application/json" \
  https://git.example.com/api/v4/groups/acme/scion_storage \
  -d '{"type": "s3", "create_bucket": true, "cloud": "scaleway", "region": "fr-par"}'
```

#### Replace the key

Type another access key and its secret key in the same settings, at any time: Gitness tries them, then uses them at once. Nothing moves, and it works even when the project is archived or during a move, whose key may have expired.

When the instance is connected to [CWCloud](#have-the-bucket-created), *Refresh the credentials* does it for you: CWCloud makes a new key, and Gitness writes it wherever it used the former one, in the other groups and projects too. The former stops working at once, so change it in your other tools. The bucket doesn't have to come from Gitness, but it must be a bucket of CWCloud.

With the API, it's `PUT` with the new key, or `POST /api/v4/groups/:id/scion_storage/key` and `POST /api/v4/projects/:id/scion_storage/key` for CWCloud.

#### The copy on the disk

An instance keeps on its own disk what it has read from a bucket, to not ask for it again: up to 2 GB, then what was used the longest ago leaves. It's only a copy. It can be lost or deleted at any time, a damaged part is read again from the bucket, and the rights are always checked in the database.

[Its place and its size](./configuration.md#scion) can be changed. Give it as much as the packs of the projects which are often read, and check that the disk has the room: in Kubernetes, it counts in the ephemeral storage of the pod. What a deleted project had there leaves with time, as the rest.

Beside it, since version 1.12.6 and for all the scion projects, an instance keeps **the files which it has sent, compressed with zstd**, up to 1 GB more. The packs are the ones of git, which the clients of scion don't read: without this copy, the server opens them again for each read. The first read is sent as it was before, and the files are compressed after it, in the background. The next ones are sent as they are kept. It's emptied when the instance starts, nothing changes in the repositories, and the clients have nothing to update.

In all, plan [3 GB of disk for each instance](./installation.md#the-room-on-the-disk) with a bucket, 1 GB without.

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

You get these folders, and the files which are directly in the folders above them (`README.md`, `web/package.json`), as `git sparse-checkout` does. The rest stays on the server: it isn't downloaded, and your changesets don't touch it. With the sources of Linux, on one computer:

| | Files | Size | Time |
|---|---|---|---|
| The whole project | 97,314 | 1.7 GB | 32 to 34 s |
| `--sparse net/ipv4` | 161 | 4.7 MB | 0.35 s |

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

### Download the files only once

Since version 1.12.9, `gitness scion` keeps on your machine the files which it has received, for all your working copies. The next clone, of an agent or of a job for example, only asks the server for the branch, and for the files which changed. If several clones begin together, one downloads and the others wait for it.

The server then sends almost nothing: see [what we measured](#with-the-cache-of-the-cli).

There is nothing to run nor to configure. Two [settings](./cli.md#settings-of-the-cache) change its place and its size, 2 GB by default: beyond it, what was used the longest ago leaves.

* The branches are never kept: you always get the last version, and the server checks your rights each time.
* Each file is checked against its id when it leaves the cache. A lost or damaged cache is only downloaded again: you can delete it at any time.
* Only your user can read it. It keeps the files even if you lose the access to the project, as a working copy does.
* In a job of CI which runs in a container, the cache is lost with it: put it in a volume, with `GITNESS_SCION_LOCAL_CACHE_PATH`. All the jobs which have this volume can then read what is in it, so don't share it between projects whose members aren't the same.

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

### Its cache on a machine

This client doesn't have the cache of `gitness scion`, but the same project has `scion-daemon`: a program which runs on a machine, and answers in place of the server what it already has. It works with Gitness. After a first checkout, the next ones got no file from the server.

```toml
# scion-daemon.toml
socket = "/run/scion/shop.sock"
upstream = "https://gitness.example.com"
cache_dir = "/var/cache/scion/shop"
```

```shell
scion-daemon --config scion-daemon.toml
SCION_ENDPOINT=unix:///run/scion/shop.sock scion checkout main shop
```

:::warning
* **Run one for each project**, with its own socket and its own directory. It was made for servers which have a single repository: with two projects, it takes the `main` of one for the `main` of the other.
* **Update Gitness to 1.12.8 before.** With an older version, the daemon can give a file to a user who has no access to its project, if they know its id.
:::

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

import ScionBench from '@site/src/components/ScionBench';
import ScionScale from '@site/src/components/ScionScale';
import ScionNeeds from '@site/src/components/ScionNeeds';

Does it hold with a big project, and when many agents land on the same branch? We measured it with **the sources of Linux 7.4**: 97,000 files and 1.7 GB, in one commit without the history before. Everything runs on one computer: Apple M1, with the server and PostgreSQL 13 in containers with 8 CPUs and 8 GB. The pipelines are off.

### Against git

The same server with version 1.12.1, a git project and a scion one, and the real clients: `git` and `gitness scion`. Each agent has its own copy, with only the folder `net/ipv4` as twenty whole copies don't fit on this computer. It changes its own files, so there is never a conflict, and sends them to `main` at the same time as the others. When git refuses a push, the agent does `git pull --rebase` and pushes again.

<ScionBench of="git" />

<details>
<summary>All the figures</summary>

| Agents × changes | | Until all is on `main` | Median for a change | 95 % of the changes under | Refused pushes |
|---|---|---|---|---|---|
| 1 × 10 | git | 2.9 to 3.9 s | 0.29 to 0.34 s | 0.3 to 0.4 s | 0 |
| | scion | 4.3 to 4.9 s | 0.43 to 0.46 s | 0.5 to 0.6 s | 0 |
| 10 × 3 | git | 22.9 to 25.4 s | 0.79 to 0.84 s | 19.7 to 22.1 s | 91 to 95 |
| | **scion** | **1.7 to 1.9 s** | **0.53 to 0.58 s** | **0.6 to 0.8 s** | **0** |
| 20 × 3 | git | 76.8 to 83.3 s | 1.51 to 1.86 s | 70.6 to 74.9 s | 357 to 406 |
| | **scion** | **3 to 3.4 s** | **0.95 to 1.02 s** | **1.1 to 1.3 s** | **0** |

Three runs of each.

</details>

**Alone, git is a little faster.** Together, the agents with git spend their time starting again, as only one push wins each time. With scion, the server does the rebase: each change is sent once, and 20 agents are done about 25 times sooner.

#### With more agents

The gain isn't exponential, it grows about as fast as the number of agents: 13 times at 10 agents, 25 times at 20. With twice as many agents, git refuses four times as many pushes, as each push which wins makes all the others start again. Scion only has more changes to land.

<ScionScale />

After 20 agents, nothing was measured. The projection continues the slope of git between 10 and 20 agents, and counts scion in proportion to the changes. It says how it grows, not what you'll get: with thousands of agents, the server, the network and the queue of `main` have limits which it doesn't know, and a team with git would use a merge queue long before.

#### Alone

To get a copy, and to work alone in it:

| | git | scion |
|---|---|---|
| The whole project, 97,000 files | 27 to 28 s | 32 to 34 s |
| Only `net/ipv4` | 0.65 s | 0.35 s |
| One change in a whole copy, median | 0.40 to 0.42 s | 1.6 to 1.7 s |

In a whole copy, `gitness scion` is four times slower than git for one change: each command looks at the 97,000 files again. So with a project of this size, [only get the folders you need](#get-only-some-folders).

### Against Sapling

[Sapling](https://sapling-scm.com) is the source control of Meta, and Anthropic names it among what came before Scion. We compared what everybody can install: its client, `sl` 0.2, **with a git server**. Here with the sources of Go (15,573 files, one commit), whole copies without any cache, and Gitness 1.12.9 as the server of the three. When a push is refused, the agent gets `main`, rebases and pushes again at once.

<ScionBench of="sapling" />

<details>
<summary>All the figures</summary>

| | git 2.47 | Sapling and a git server | scion |
|---|---|---|---|
| Get the whole project | 2 to 2.2 s | 2.4 to 2.7 s | 1 to 1.3 s |
| One agent, 5 changes: median for a change | 0.15 to 0.18 s | 0.65 to 0.78 s | 0.22 to 0.24 s |
| 8 agents, 24 changes: until all is on `main` | 7.9 to 9.8 s | 39.5 to 47.9 s | 3 to 5.2 s |
| 8 agents: refused pushes | 86 to 104 | 73 to 78 | 0 |

Four runs for the copies, three for the rest. Nothing was lost.

</details>

:::warning These figures don't say that scion is faster than what Meta has
* **With 8 agents, the limit comes from git, not from Sapling.** A git server refuses a push as soon as `main` has moved. Sapling has to start again, as git does, and as each of its commands takes longer than the ones of git, each new try costs more. This last point is its own: it's also why it's slower when an agent is alone.
* **At Meta, Sapling doesn't work with a git server.** It has its own, Mononoke, and a virtual file system, EdenFS, which downloads a file only when it's opened. That's what makes it hold with tens of millions of files and commits.
* **We couldn't compare with them.** Their code is [public](https://github.com/facebook/sapling), but Meta doesn't support their use outside: it can only be built to experiment. And the infrastructure which runs them at Meta is private. We'd have measured our own installation, not theirs.
* The project is small and without history, on a single computer. Sapling was made for much bigger ones.
:::

### The server alone

A small program sends the messages of the protocol without a working copy, to load the server more. Since version 1.12.0, a scion project has no git repository on the server any more. Does it cost anything?

<ScionBench of="server" />

<details>
<summary>All the figures</summary>

| | 1.11.4 | 1.12.1 |
|---|---|---|
| Read all the files, one client | 8.2 to 9.3 s | 6.6 to 6.8 s |
| Read all the files, 8 clients at once, median for each | 28 to 35 s | 29 to 32 s |
| 50 agents, 400 changes on `main` | 3.2 to 4.2 s | 2.7 to 3 s |
| 50 agents, each on its own branch, 400 changes | 1.6 to 1.8 s | 1.4 to 1.7 s |
| 50 agents on `main`, median of a commit | 14 to 18 ms | 14 to 15 ms |
| 50 agents on `main`, median of a landing | 352 to 405 ms | 281 to 307 ms |

</details>

No: one client reads faster, and the agents on `main` land a little faster. With 8 clients which read the whole project at once, or with one branch for each agent, the difference is within what changes from one run to the next: there, the processor of this computer is the limit.

Each figure is the range of three runs, one version after the other each time, and each bar is the middle of it. After each one, all the changes were on `main`, none lost.

### Disk or object storage

Does an object storage make it faster? **No: it's for scaling out and for the cost, not for the speed.** The same server, with version 1.12.1, once on its local disk and once with a bucket of SeaweedFS on the same computer:

<ScionBench of="storage" />

<details>
<summary>All the figures</summary>

| | Disk | S3 (SeaweedFS) |
|---|---|---|
| Read all the files, one client | 6.6 to 6.8 s | 7.9 to 8.6 s |
| Read all the files, 8 clients at once, median for each | 29 to 32 s | 38 to 52 s |
| 50 agents, 400 changes on `main` | 2.7 to 3 s | 3.4 to 6.1 s |
| 50 agents, each on its own branch, 400 changes | 1.4 to 1.7 s | 1.6 s |
| One agent on `main`, median of a commit | 8.5 to 9 ms | 8.7 to 9.9 ms |
| One agent on `main`, median of a landing | 6.6 to 7.4 ms | 7.1 to 7.9 ms |
| One agent, a commit with a file of 1 MB | 26 to 29 ms | 26 ms |

Three runs, two for the file of 1 MB.

</details>

* **Reading** the whole project takes longer from the bucket, above all with several clients at once.
* **One agent** hardly sees a difference, as its changes go to PostgreSQL and don't wait for the bucket.
* **Many agents on one project** neither, when each one has its branch. On `main`, two of the three runs were a little slower than the disk, and the first one twice as slow.
* **An instance with an empty disk** has nothing to build again: its first read of Linux took 10 to 13 s, and the next one 9 to 10 s.

So a SeaweedFS or a MinIO **on the same machine as Gitness brings nothing**: it's one more program, which writes on the same disk. It's useful when there are several machines, and it must then be on its own ones.

#### With a bucket further away

A real bucket is rarely on the same computer. Here a small program holds everything back between Gitness and SeaweedFS, as a network with a round trip of 10 ms and 1 Gbit/s for each connection would. Since version 1.12.5, an instance keeps [a copy of what it reads](#the-copy-on-the-disk), and opens the compressed files with less work:

<ScionBench of="far" />

<details>
<summary>All the figures</summary>

| Read all the files, bucket 10 ms away | 1.12.4 | 1.12.5 |
|---|---|---|
| One client, with an empty copy | 13.4 to 16 s | 8.6 to 13.1 s |
| One client, the next times | 12.8 to 13.9 s | 6.8 to 8.4 s |
| 8 clients at once, median for each | 42 to 51 s | 30 to 39 s |

| Read all the files, packs on the disk | 1.12.4 | 1.12.5 |
|---|---|---|
| One client | 6.7 to 7.3 s | 6 to 8.4 s |
| One client, time of the processors | 18.1 to 20 s | 13.3 to 17.7 s |
| 8 clients at once, median for each | 28 to 43 s | 25 to 30 s |

Two to five runs, one version after the other.

</details>

Once the copy is there, a far bucket is about as fast to read as the disk. What limits then is the processor, which opens and checks 97,314 files: from the disk, one client hardly sees a difference with 1.12.4.

All this comes from one computer, and the distance is simulated. The changes which go straight to a pack still wait for the bucket. The gain of several machines wasn't measured.

#### Send the files compressed

Since version 1.12.6, an instance [keeps the files compressed as the clients take them](#the-copy-on-the-disk), and doesn't open the packs for each read:

<ScionBench of="zstd" />

<details>
<summary>All the figures</summary>

| Read all the files | 1.12.5 | 1.12.6 |
|---|---|---|
| Packs on the disk, 8 clients at once, median for each | 20.9 to 23 s | 15.4 to 17.5 s |
| Bucket 10 ms away, 8 clients at once, median for each | 23.7 to 29.2 s | 15.2 to 15.4 s |
| Packs on the disk, processors of the server for one read | 11.7 to 12.5 s | 5 to 5.7 s |
| Bucket 10 ms away, processors of the server for one read | 13.2 to 15.5 s | 4.7 to 4.9 s |
| Packs on the disk, one client, first read | 5.6 to 6.3 s | 6.3 to 7.7 s |
| Packs on the disk, one client, second read | 5.6 to 6.1 s | 5.1 to 5.4 s |
| Sent to one client | 1,680 MB | 442 MB |

Two to four runs, one version after the other. The project was created with version 1.12.1.

</details>

The first read costs a little more, as the files are compressed after it. Two or three reads are needed before everything is there. Then the server works two to three times less, and sends four times less. The clients are on the same computer and open the files themselves: with their own machines, 8 of them would leave more to the server.

#### With the cache of the CLI

Since version 1.12.9, `gitness scion` [downloads the files only once for each machine](#download-the-files-only-once). Here with the sources of Go (15,575 files), a server 10 ms away (simulated), and everything on the same computer:

<ScionBench of="node" />

<details>
<summary>All the figures</summary>

| | Sent by the server | CPU of the server | Time |
|---|---|---|---|
| 1 clone, without the cache | 45.9 MB | 0.34 s | 1.1 s |
| 1 clone, the first with the cache | 45.9 MB | 0.34 s | 1.1 s |
| 1 clone, the next ones | less than 0.1 MB | 0.01 s or less | 0.8 s |
| 8 clones at once, without the cache | 366.8 MB | 3.7 s | 6.2 s |
| 8 clones at once, the cache is empty | 46.2 MB | 0.55 s | 7.1 s |
| 8 clones at once, the cache is full | less than 0.1 MB | 0.03 s | 5.6 s |

Two runs for one clone, one for 8 clones.

</details>

It's mostly the server and the network which gain: here, most of the time goes in writing the working copies. When the cache is empty, 8 clones at once are a little slower, as seven wait for the first one.

### What the storage costs

The public prices of AWS in Paris, in December 2026 without taxes, for 100 GB of repositories during a month:

<ScionBench of="cost" />

| | Price | 100 GB for a month |
|---|---|---|
| Disk of one machine (EBS gp3) | $0.0928 per GB | $9.28 |
| Shared disk, for several machines (EFS Standard) | $0.33 per GB, plus $0.03 per GB read and $0.07 per GB written | $33, plus the traffic |
| Bucket (S3 Standard) | $0.024 per GB, $0.0053 for 1,000 writes, $0.42 for a million reads | $2.40, plus the requests |

The requests weigh little: the small changes wait in PostgreSQL and leave together in a pack, at most every ten minutes. Even 10,000 writes a month are 5 cents. Only the reads of what an instance has neither in memory nor [on its disk](#the-copy-on-the-disk) go to the bucket.

The packs are compressed: the 1.7 GB of Linux take 288 MB.

What doesn't change: PostgreSQL has the changes in both cases until they are packed. Other providers have other prices: look at the one of a GB, but also at the ones of the requests and of the outgoing traffic.

### And at the size of Anthropic?

[Its article](https://www.anthropic.com/research/redesigning-source-control) gives two figures, for September 2026: more than 30,000 changes merged in a day, and about 25 million checkouts, only for its CI. Here is what one computer, an Apple M1 with 8 cores, would do in a day:

<ScionNeeds />

* **The changes** would go through. 20 agents landed 60 changes in 3 to 3.4 s, which makes about 1.6 million in a day, on a single branch. That's an average: when everybody sends at the same time, the last ones wait.
* **The reads** wouldn't, not with one computer: 8 clients at once got 8 copies in 15.4 to 17.5 s, about 42,000 in a day. It would take about 600 computers like this one, if PostgreSQL follows, and we haven't tried more than two instances.
* **The projects aren't comparable.** Compressed, Linux is less than 0.5 GB. Anthropic's working copy is more than 25 GB, and its history almost 100 GB. Copies of that size would ask for some 60 times more.

Anthropic doesn't send whole copies to everybody either: its jobs only take the folders they need, and a cache on each machine and in each region answers more than 99% of the requests. Gitness can [send only some folders](#get-only-some-folders), and has [a cache on each machine](#download-the-files-only-once) since version 1.12.9. The figures above are without it. If it answered 99% of the reads, the server would have a hundred times less to send, but that's a calculation: it depends on how long the machines live, and we haven't measured it with many of them. Gitness has no cache for a region, and nothing here was measured with a history.

### What it doesn't say

* It's a single computer, and Linux without its history. Anthropic writes about a history of 100 GB and millions of checkouts a day, on a distributed database: Gitness hasn't been measured there, and doesn't claim it.
* The landings on a same branch go one after the other. More servers don't make a single branch faster.
* Changes of the same lines still conflict, and somebody has to choose.

## Limits

* The compatibility is the one with [CarterT27/scion](https://github.com/CarterT27/scion). As Anthropic hasn't published its protocol, nobody can promise more.
* The names of the branches only have lowercase letters, digits, `.`, `_`, `-` and `/`.
* A changeset doesn't carry the signature of a git commit. A project imported by Gitness keeps its signed commits. With `scion-import`, they get another sha.
* A file added in a folder which was renamed meanwhile stays under the old name when it lands.
* The administration of the protocol (`scion redact`) isn't available.

The server needs HTTP/2 up to the API: see [the configuration](./configuration.md#scion).
