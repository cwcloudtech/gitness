---
title: "Git tutorial: the everyday commands"
sidebar_label: "Work with git"
description: "The git commands of every day, from the first clone to a clean history: branches, commits, stash, rebase, conflicts, merge, and how to undo a mistake."
tags:
  - gitness
  - git
---

# Work with git

The everyday commands, from the first clone to a clean history. For the projects of the scion type, see [Work with scion](./scion.md).

In this page, the reference branch is `main` and `<branch>` is the one of your work: the number of the issue is a good name for it, such as `42-prices`.

## Clone a repository

```shell
git clone https://gitness.example.com/team/shop.git
```

The address is under the *Code* button of the project. With HTTPS, the password is an [access token](./api.md) which has the scope `write_repository`. With SSH, add your public key in *User settings > SSH keys*.

## Import a repository

To bring a repository from another server, choose *New project*, then *Import a repository by URL*. Its branches, its tags and its commits are copied. For a private one, put the credentials in the address: `https://user:token@example.com/group/project.git`.

The project is there at once, and the copy goes on in the background: you can leave the page. Until its end, the repository is locked: nobody can push, change a file, a branch or a tag. The page of the project tells when it's ready, or why the import has failed. The repository is then empty: push something there, or delete the project to try again.

```shell
gitness project create my-project --group my-group --import-url https://example.com/group/project.git
gitness project import my-group/my-project
```

With the API: `import_url` in `POST /api/v4/projects`, then `GET /api/v4/projects/:id/import`. Its `import_status` goes from `started` to `finished` or `failed`. A script which pushes after the creation must wait for the end.

## Fork a project

To change a project where you can't push, choose *Fork* on its page, or `gitness project fork group/project`. You get a complete copy, of the same type (git or [scion](./scion.md)), with its branches and its tags. Push your changes there, then open a merge request to the original.

As for an import, the copy goes on in the background: the fork is there at once, and it's locked until the end. `gitness project import me/project` tells how far it is.

A fork of a private project stays private. Its storage is the one of the group or the user who gets it, not the one of the original. The issues, the merge requests and the wiki aren't copied.

To bring the new commits of the original into your fork:

```shell
git remote add upstream https://gitness.example.com/group/project.git
git fetch upstream
git switch main
git merge upstream/main
git push
```

## Keep the credentials

```shell
git config --global credential.helper osxkeychain   # macOS
git config --global credential.helper manager       # Windows
git config --global credential.helper cache         # Linux: in memory, for 15 minutes
```

`store` also exists, but it writes the token in clear in `~/.git-credentials`.

## Create a branch

All the branches start from an up-to-date `main`:

```shell
git switch main
git pull --rebase origin main
git switch -c <branch>
git push -u origin <branch>
```

Pushing it right away shows it in the interface. `git switch -c` is the `git checkout -b` of the older versions of git.

## Commit and push

Do it often, without waiting for too many changes. A commit stays on your computer: it's `push` that sends it.

```shell
git status
git add .                              # from the root of the repository
git commit -m "#42 Set the price of the apple"
git push origin <branch>
```

`#42` in the message links the commit to the issue. The answer of the first push has the address which opens the merge request. With the [command line](./cli.md): `gitness mr create`.

## Update your branch

When someone else also pushes to it:

```shell
git pull --rebase origin <branch>
```

## Put changes aside

`stash` keeps your changes apart without making a commit:

```shell
git stash          # put them aside
git stash list
git stash pop      # take back the last ones, or "git stash pop stash@{1}"
git stash clear    # forget them all
```

## Bring main into your branch

Do it regularly, so that the two don't drift apart. Update your branch first: otherwise the changes of `main` end up in the merge request as if they were yours.

```shell
git switch main
git pull --rebase origin main
git switch <branch>
git pull --rebase origin <branch>
git merge main
git push origin <branch>
```

As a script, `./update-branch.sh <branch> [main]`:

```bash
#!/usr/bin/env bash
set -euo pipefail

branch="${1:?Which branch?}"
reference="${2:-main}"

git switch "$reference"
git pull --rebase origin "$reference"
git switch "$branch"
git pull --rebase origin "$branch"
git merge "$reference"
git push origin "$branch"
```

## Solve a conflict

`git pull --rebase` and `git merge` stop when both sides have changed the same lines:

```
CONFLICT (content): Merge conflict in prices.txt
```

The file has the two versions:

```
<<<<<<< HEAD
apple 2
=======
apple 1
>>>>>>> 42-prices
```

Keep the right one, or write what brings them together, and remove the three markers. An editor such as VS Code does it with buttons:

* *Accept Current Change* keeps the first version;
* *Accept Incoming Change* keeps the second one;
* *Accept Both Changes* keeps the two, to correct by hand.

:::warning
During a `merge`, the first version (*current*) is the one of your branch. During a `rebase` it's the opposite: the first one is the branch you are moving onto, and the second one is your commit.
:::

Run the tests again, then:

```shell
git add prices.txt
git rebase --continue      # or: git merge --continue
```

To give up and go back to where you were:

```shell
git rebase --abort         # or: git merge --abort
```

The merge request can spare you these commands when there is no conflict: its *Rebase* button does the `git rebase` on the server.

## Merge into main

The merge request is the usual way: it runs the pipeline and keeps the review. By hand, for those who have the right to push to `main`:

```shell
git switch <branch>
git pull --rebase origin <branch>
git switch main
git pull --rebase origin main
git merge <branch>
git push origin main
git push -d origin <branch>
```

## Rename a branch

```shell
git branch -m <branch> <new-name>
git push -u origin <new-name>
git push -d origin <branch>
```

A merge request which is open on the old name doesn't follow: open another one.

## Delete a branch

```shell
git branch -d <branch>            # here
git push -d origin <branch>       # on the server
```

## Go back to the version of the server

:::danger
What you haven't pushed is lost.
:::

```shell
git fetch origin
git reset --hard origin/<branch>
```

## Clean the history

Some reasons to rewrite commits:

* the number of the issue is missing in a message;
* the review brought a lot of small commits, and the history gets hard to read;
* you want a single commit, easy to bring to another branch (`git cherry-pick`) or to undo (`git revert`).

The *interactive rebase* does it. Only use it on commits which follow each other, without a merge between them, and on a branch which isn't in `main` yet. For the last 4 commits:

```shell
git rebase -i HEAD~4
```

An editor opens, with the oldest first:

```
pick 1fcb6fb Add the prices
pick 08e84e1 Fix a typo
pick c150dcc Answer the review
pick c1efe02 Answer the review again
```

Replace the `pick` of the first one with `reword` (`r`), to write its message again, and the others with `fixup` (`f`), to melt them into it. `squash` (`s`) does the same but keeps all the messages.

```
reword 1fcb6fb Add the prices
fixup 08e84e1 Fix a typo
fixup c150dcc Answer the review
fixup c1efe02 Answer the review again
```

Save. A second editor opens for the message: sum up the whole work, with the number of the issue. Then check and send:

```shell
git log
git push --force-with-lease origin <branch>
```

`--force-with-lease` refuses to erase the commits which someone else has pushed in the meantime, unlike `--force`. The *Squash commits* box of the merge request gives a single commit without all this.

## Practice

Three people, in three terminals, on an empty project `team/training`:

```shell
# Ann: the first commit
mkdir ann && cd ann && git init -b main
echo "Prices" > README && echo "apple" > prices && git add . && git commit -m "First commit"
git remote add origin https://gitness.example.com/team/training.git
git push -u origin main

# Bob: a branch
git clone https://gitness.example.com/team/training.git bob && cd bob
git switch -c 42-prices
echo "bread" >> prices && git commit -am "#42 Add the bread"
git push -u origin 42-prices

# Carol: the same branch
git clone https://gitness.example.com/team/training.git carol && cd carol
git switch 42-prices
echo "Open every day" >> README && git commit -am "#42 Say when it is open"

# Ann: main moves, on the line after the apple
echo "cheese" >> prices && git commit -am "Add the cheese" && git push origin main

# Bob: brings main into the branch
git switch main && git pull --rebase origin main
git switch 42-prices && git merge main
# CONFLICT (content): Merge conflict in prices
# ... keep the bread and the cheese ...
git add prices && git merge --continue && git push origin 42-prices

# Carol: her commit goes on top of the work of Bob, then leaves
git pull --rebase origin 42-prices && git push origin 42-prices
```

Open the merge request of `42-prices`: it only shows the bread and the opening days, not the cheese.
