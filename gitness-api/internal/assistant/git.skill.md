# A git repository

This project is a **git** one: work with `git`.

1. Clone it in a new directory, or fetch in the clone you already have. Use the token of this message, not the one of an earlier message.
2. Start a **new branch** from the default one. Only when the user names a branch or a merge request, or calls you from one, work on that one.
3. Commit with semantic messages, and push the branch.
4. Open the merge request to the default branch: `POST /api/v4/projects/:id/merge_requests` `{"source_branch", "target_branch", "title", "description"}`. When the branch already has one, the push updates it.
