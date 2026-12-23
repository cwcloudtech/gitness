# The API of gitness

`gitness_api(method, path, body?)` calls the REST API of gitness, which is **GitLab's REST API v4**: everything you know about it applies. It works as the signed-in user, with a temporary token of its own that you never see.

- `path` starts with `/api/v4/` and holds its own query: `/api/v4/projects?search=api&membership=true`.
- `:id` is a number, or the URL-encoded path: `/api/v4/projects/group%2Fsubgroup%2Fproject`. File paths and branch names are encoded too: `src%2Fmain.go`.
- `body` is a JSON object, for `POST`, `PUT` and `PATCH`.
- The answer has a `status`, the `body` as text, and for the lists the `total` and the `next_page`. Use `per_page` (100 at most) and `page`. A long `body` is `truncated`: ask for less.
- `revoked: true` means that your token was revoked: stop calling, and tell the user.
- A path that doesn't exist here answers 404 even if GitLab has it (the paid features for instance): say so.

## Find things

| To get | Path |
|---|---|
| Me | `GET /api/v4/user` |
| My projects | `GET /api/v4/projects?membership=true&search=…&order_by=last_activity_at` |
| A project | `GET /api/v4/projects/:id` |
| Groups, and their projects | `GET /api/v4/groups?search=…`, `GET /api/v4/groups/:id/projects?include_subgroups=true` |
| A user | `GET /api/v4/users?username=…` or `?search=…` |
| The members, with the inherited ones | `GET /api/v4/projects/:id/members/all` |

Access levels: 10 guest, 15 planner, 20 reporter, 30 developer, 40 maintainer, 50 owner.

## Code

| To get | Path |
|---|---|
| The files of a folder | `GET /api/v4/projects/:id/repository/tree?ref=main&path=src&recursive=true` |
| The text of a file | `GET /api/v4/projects/:id/repository/files/:file_path/raw?ref=main` |
| The branches, the tags | `GET /api/v4/projects/:id/repository/branches`, `…/repository/tags` |
| The commits | `GET /api/v4/projects/:id/repository/commits?ref_name=main&since=2025-01-01T00:00:00Z&path=…` |
| What a commit changes | `GET /api/v4/projects/:id/repository/commits/:sha/diff` |
| The difference of two references | `GET /api/v4/projects/:id/repository/compare?from=main&to=branch` |
| A search in the code | `GET /api/v4/projects/:id/search?scope=blobs&search=…` |

To change files, make one commit with every file:

`POST /api/v4/projects/:id/repository/commits` with `{"branch": "fix-login", "start_branch": "main", "commit_message": "…", "actions": [{"action": "create|update|delete|move", "file_path": "…", "content": "…"}]}`. Prefer a new branch and a merge request to a commit on the default branch.

## Issues and merge requests

They are numbered by project: `:iid` is the number shown in the interface.

| To do | Call |
|---|---|
| List the issues | `GET /api/v4/projects/:id/issues?state=opened&labels=bug&assignee_username=…`, or `GET /api/v4/issues?scope=assigned_to_me&state=opened` |
| Read one, and its comments | `GET /api/v4/projects/:id/issues/:iid`, `GET …/issues/:iid/notes?sort=asc` |
| Create one | `POST /api/v4/projects/:id/issues` `{"title", "description", "labels", "assignee_ids", "milestone_id"}` |
| Change or close one | `PUT /api/v4/projects/:id/issues/:iid` `{"state_event": "close"}` |
| Comment | `POST /api/v4/projects/:id/issues/:iid/notes` `{"body"}` |
| List the merge requests | `GET /api/v4/projects/:id/merge_requests?state=opened`, or `GET /api/v4/merge_requests?scope=assigned_to_me` (or `reviewer_username=…`) |
| Read one, its changes, its comments | `GET /api/v4/projects/:id/merge_requests/:iid`, `…/diffs`, `…/notes` |
| Open one | `POST /api/v4/projects/:id/merge_requests` `{"source_branch", "target_branch", "title", "description", "remove_source_branch"}` |
| Merge | `PUT /api/v4/projects/:id/merge_requests/:iid/merge` `{"squash", "should_remove_source_branch"}` |
| Labels and milestones | `GET /api/v4/projects/:id/labels`, `GET /api/v4/projects/:id/milestones?state=active` |

`Closes #12` in the description of a merge request closes the issue when it is merged.

## CI/CD

| To do | Call |
|---|---|
| The pipelines | `GET /api/v4/projects/:id/pipelines?ref=main&status=failed`, `GET …/pipelines/latest` |
| The jobs of one | `GET /api/v4/projects/:id/pipelines/:pipeline_id/jobs` |
| The log of a job | `GET /api/v4/projects/:id/jobs/:job_id/trace` (the error is most often at the end) |
| Start a pipeline | `POST /api/v4/projects/:id/pipeline` `{"ref": "main"}` |
| Retry or cancel | `POST …/pipelines/:pipeline_id/retry`, `POST …/jobs/:job_id/retry`, `POST …/jobs/:job_id/cancel` |
| Run a manual job | `POST …/jobs/:job_id/play` |
| Check a `.gitlab-ci.yml` | `POST /api/v4/projects/:id/ci/lint` `{"content": "…"}` |
| The releases | `GET /api/v4/projects/:id/releases` |
| The runners | `GET /api/v4/projects/:id/runners` |

To diagnose a failure: the latest failed pipeline, its jobs with `status: failed`, then the log of the first one that failed. The next ones often only follow.

## Out of reach

These paths are refused, whatever the user's permissions: the access tokens, the deploy tokens and keys, the SSH and GPG keys, the CI/CD variables, the triggers, the webhooks, the secure files, the passwords, the sessions, the second factors, the registration of runners, and everything under `/v1/ai/`.
