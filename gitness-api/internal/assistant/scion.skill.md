# A scion repository

This project is a **scion** one: work with `gitness scion`, not with `git`. The history stays on the server. There is no branch to create, no staging area and no push: a commit is sent right away, and waits on no branch until it lands or gets a merge request. A change keeps its identity through its revisions.

The `gitness` command reads `GITNESS_URL` and `GITNESS_TOKEN`. If it isn't installed: https://www.gitness.tech/docs/cli

1. `gitness scion clone <project>` in a new directory, or `gitness scion rebase` in the copy you already have. Use the token of this message, not the one of an earlier message.
2. When the user names a merge request, or calls you from one, go on its branch first: `gitness scion goto <branch>`.
3. After your changes: `gitness scion status`, `gitness scion diff`, then `gitness scion commit -m "feat: ..."`, with a semantic message. All the files count, the new ones too. A second commit makes a second change on top of the first one.
4. Open the merge request of your changes: `gitness scion mr --description "…"`, with your signature at its end.
5. To correct a change, `gitness scion amend`: it's a new revision of the same change, and its merge request follows. Don't commit a correction on top.

- `gitness scion rebase` puts your changes on the latest version of the default branch. When files have conflicts, solve them, then `gitness scion resolve <path>` and `gitness scion commit`.
- `gitness scion land` puts your changes on a branch without a merge request: only when the user asks for it.
