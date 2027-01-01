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
| Import a repository | `POST /api/v4/projects` with `name`, `namespace_id`, `import_url` and, for a scion one, `repository_type: scion`. It goes on in the background: `GET /api/v4/projects/:id/import` has `import_status` (`started`, `finished`, `failed`), `import_error`, and `done` of `total` commits for scion. Nobody can change the repository until the end |
| Fork a project | `POST /api/v4/projects/:id/fork` with `namespace_id` or `namespace_path`, and maybe `name`, `path`. It goes on in the background too, with the same `/import` of the new project |
| Groups, and their projects | `GET /api/v4/groups?search=…`, `GET /api/v4/groups/:id/projects?include_subgroups=true` |
| The logo of a project or of a group | `avatar_url` in its answer, `GET /api/v4/projects/:id/avatar`. `PUT /api/v4/projects/:id` or `/groups/:id` replaces it with a form whose `avatar` field is a file (200 KiB at most, WebP saved as PNG), and removes it with `{"avatar": ""}`. You can't send a file: point to *Settings > General*, or to `gitness project update <project> --logo logo.png` |
| A user | `GET /api/v4/users?username=…` or `?search=…` |
| The members, with the inherited ones | `GET /api/v4/projects/:id/members/all` |
| The groups and the projects of a user, with their role (administrators) | `GET /api/v4/users/:id/memberships` |

Access levels: 10 guest, 15 planner, 20 reporter, 30 developer, 40 maintainer, 50 owner.

## Code

| To get | Path |
|---|---|
| The files of a folder | `GET /api/v4/projects/:id/repository/tree?ref=main&path=src&recursive=true` |
| The text of a file | `GET /api/v4/projects/:id/repository/files/:file_path/raw?ref=main` |
| The branches, the tags | `GET /api/v4/projects/:id/repository/branches`, `…/repository/tags` |
| The commits | `GET /api/v4/projects/:id/repository/commits?ref_name=main&since=2025-01-01T00:00:00Z&path=…` |
| How many commits a branch, a tag or a commit has | `GET /api/v4/projects/:id/repository/commits/:sha/sequence` |
| What a commit changes | `GET /api/v4/projects/:id/repository/commits/:sha/diff` |
| The difference of two references | `GET /api/v4/projects/:id/repository/compare?from=main&to=branch` |
| A search in the code | `GET /api/v4/projects/:id/search?scope=blobs&search=…` |
| Every line with a text, up to 2000 | `GET /v1/projects/:id/code-search?search=…&ref=main&match_case=true&whole_word=true` |

## Who did what

| To get | Path |
|---|---|
| The latest commits of someone, in every project | `GET /v1/commits?author=hedi&per_page=10` |
| Their commits in one project | `GET /api/v4/projects/:id/repository/commits?all=true&author=Hédi&per_page=10` |
| The contributors of a project, the biggest first | `GET /api/v4/projects/:id/repository/contributors?order_by=commits&sort=desc` |
| The same for a period | `…/repository/contributors?order_by=commits&sort=desc&since=2026-01-01&until=2026-12-31` |
| The commits of each contributor by day, their addresses put together, for a trend | `GET /v1/projects/:id/contributors?ref=main` |
| The graph of the branches: each commit with its parents and its references | `GET /v1/projects/:id/network?per_page=50` |
| What someone did (pushes, issues, merge requests, comments) | `GET /api/v4/users/:id/events?per_page=50`, `…/events?action=pushed&after=2026-01-01` |
| The merge requests of someone | `GET /api/v4/merge_requests?scope=all&author_username=…&state=merged` |

- "The last 10 commits of Hédi" is one call to `/v1/commits`. `author` is a name or a part of it, a username or an e-mail, whatever the case and the accents. Each commit has its `project`. Give a table: date, project, title, link.
- `users` holds the accounts which have this name. When they are several different people, and the authors of the commits too, say so and ask which one.
- `complete: false` means that only the most recently active projects were read (`projects_searched`): say it.
- For "the biggest contributor of a project", find the project first, then read its contributors. The same person can be there several times, with other addresses or another spelling of their name: add their commits together before you answer. It counts the commits of the default branch without the merges, not the lines: say it.
- To rank by lines or for a list of commits with their size, add `with_stats=true` to the commits.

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
| Copy the labels of a project or a group to another one | `GET /v1/projects/:id/labels-export` (or `/v1/groups/:id/…`), then its `labels` in `POST /v1/projects/:id/labels-import` (developer): the same names are replaced, those of the group above are kept |
| Copy the issue boards the same way | `GET /v1/projects/:id/boards-export` (or `/v1/groups/:id/…`), then its `boards` in `POST /v1/projects/:id/boards-import` (developer): the lists of a board with the same name are replaced, and the missing labels are created with a random color |
| Labels and milestones | `GET /api/v4/projects/:id/labels`, `GET /api/v4/projects/:id/milestones?state=active` |

Only the developers and above can put, remove or make a label. gitness ignores the `labels` of the others without an error: look at the answer.

`Closes #12` in the description of a merge request closes the issue when it is merged.

End each comment, and the description of what you open, with your signature: *Say who you are* in the skill of the assistant.

### Epics

An epic belongs to a group. It brings together issues of its projects and other epics, on 7 levels at most. `:iid` is its number in the group, `parent_id`, `:epic_id` and `:issue_id` are global ids (`id`).

| To do | Call |
|---|---|
| List them | `GET /api/v4/groups/:id/epics?state=opened&parent_id=None` (the first level), `descendant_counts` gives the progress |
| Read one, and its children | `GET /api/v4/groups/:id/epics/:iid`, `GET …/epics/:iid/epics`, `GET …/epics/:iid/issues` |
| Create or change one | `POST /api/v4/groups/:id/epics`, `PUT …/epics/:iid` `{"title", "description", "labels", "parent_id", "start_date_fixed", "start_date_is_fixed", "due_date_fixed", "due_date_is_fixed"}`: a date which isn't fixed is the one of the children |
| Put an issue in it, or take it out | `PUT /api/v4/projects/:id/issues/:iid` `{"epic_id"}`, `0` to take it out |
| Close or reopen it alone | `PUT /api/v4/groups/:id/epics/:iid` `{"state_event": "close"}` |
| Close it with everything inside | `POST /v1/groups/:id/epics/:iid/close`. Say first how many epics and issues it closes, and that each one has to be reopened on its own |

### Scion projects

`"repository_type": "scion"` in `POST /api/v4/projects` makes a project whose changes keep their identity through their revisions (`git` is the default, and an owner can convert it later). `GET /api/v4/projects?repository_type=scion` lists them. Everything above works with them: files, commits, merge requests, comments, pipelines. Git clones, fetches and pushes too. `gitness scion commit` also keeps the identity of the change.

| To do | Call |
|---|---|
| The changes which were sent and aren't on a branch yet | `GET /api/v4/projects/:id/scion/changes` |
| Open the merge request of a change | `POST /api/v4/projects/:id/scion/changes/:change_id/branch`, then a merge request from the `branch` it answers |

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

An owner can hand the failed pipelines of a project or of a group to their code harness, which opens a merge request or repairs the machine with one of its MCP tools (*AI pipeline fix*). It needs an AI subscription with *Code harness* switched on, and it works with the rights of this owner: say it before you switch it on.

| To do | Call |
|---|---|
| Is it on, and from where | `GET /v1/projects/:id/ai_pipeline_fix`, `GET /v1/groups/:id/ai_pipeline_fix` |
| Switch it on or off | `PUT` on the same path `{"enabled": true}` |
| Follow the group above again | `DELETE` on the same path |
| What was done for a pipeline | `GET /v1/projects/:id/pipelines/:pipeline_id/ai_fixes` |

They can also hand over the open issues which have the label `todo` (*AI auto dev*), with the same conditions: the same calls, on `/v1/projects/:id/ai_auto_dev` and `/v1/groups/:id/ai_auto_dev`. The harness opens a merge request and the label becomes `doing`, or it asks its questions in a comment. The issues which already have the label are handed over too: say it before you switch it on.

## Packages and images

The images and the packages need a place first: without it, publishing is refused.

| To do | Call |
|---|---|
| The packages of a project or of a group | `GET /api/v4/projects/:id/packages?package_type=npm&package_name=ui`, `GET /api/v4/groups/:id/packages` |
| The files of a package | `GET /api/v4/projects/:id/packages/:package_id/package_files` |
| Delete a package | `DELETE /api/v4/projects/:id/packages/:package_id` |
| The images and the Helm charts | `GET /api/v4/projects/:id/registry/repositories?tags_count=true`, `GET /api/v4/groups/:id/registry/repositories` |
| The tags of an image, and one of them with its size and its date | `GET /api/v4/projects/:id/registry/repositories/:repository_id/tags`, then `/tags/:tag_name` |
| Delete a tag | `DELETE /api/v4/projects/:id/registry/repositories/:repository_id/tags/:tag_name` |

An owner sets the place of the images, the one of the packages and the one of the websites in *Settings > Packages and registries* of the project or of its group: you can't do it. They give the settings of a bucket (address, region, name, folder, key), as for the scion repositories, or have the infrastructure provider create it when the instance has one. When the infrastructure provider has no registries, it creates a bucket. With the images in a bucket, gitness itself is the registry: docker and helm see no difference. When it has no buckets either, the creation is refused with a 405: another cloud must be chosen. The packages are published with their own tools (`docker`, `helm`, `npm`, `mvn`, `twine`…), never with these routes.

## Websites (Pages)

A job named `pages`, or with `pages: true`, publishes the directory `public` of its artifacts, or the one of `publish:`, once it succeeds. `pages: {path_prefix: "mr-$CI_MERGE_REQUEST_IID"}` publishes a preview beside the website, for 24 hours or for `expire_in:`. `$CI_PAGES_URL` is its address. `_redirects` and `404.html` work as in GitLab.

| To do | Call |
|---|---|
| The address of a website, its deployments, and why the last one failed (`problem`) | `GET /v1/projects/:id/pages` |
| Put a former deployment back, for 3 days after it was replaced | `POST /v1/projects/:id/pages/deployments/:deployment_id/restore` |
| Take a deployment, or the whole website, offline | `DELETE /v1/projects/:id/pages/deployments/:deployment_id`, `DELETE /api/v4/projects/:id/pages` |
| Who can read it | `PUT /api/v4/projects/:id` `{"pages_access_level": "disabled\|private\|enabled\|public"}`: the members, who sees the project, everyone |
| Its own domains | `GET` and `POST /api/v4/projects/:id/pages/domains` `{"domain": "www.example.com"}`, then `PUT /api/v4/projects/:id/pages/domains/:domain/verify` once the TXT record is there |

The websites need a bucket, which an owner sets in *Settings > Packages and registries* of the project or of its group: you can't do it. The instance needs `GITNESS_PAGES_URL`: when `configured` is false, an administrator has to set it.

## Skills of the AI agents

A skill is a `SKILL.md`: a name, a description which tells **when** to use it, and instructions in Markdown. The ones of a project are files of its repository, in `.agents/skills/<name>/`; every change is a commit, which also writes the links to them in `AGENTS.md`, `AGENT.md`, `CLAUDE.md`, `GEMINI.md`, `.github/copilot-instructions.md` and `.claude/skills`. Those of a group are written in its new projects.

| To do | Call |
|---|---|
| List them, read one | the `gitness_skill` tool, or `GET /v1/projects/:id/skills`, `GET /v1/projects/:id/skills/:name` |
| Write one | `POST /v1/projects/:id/skills` `{"name", "description", "content", "branch"}` |
| Change or delete one | `PUT` or `DELETE /v1/projects/:id/skills/:name` |
| Those of a group | the same with `/v1/groups/:id/skills`, without a branch |
| Where the installed ones come from | `GET /v1/projects/:id/skills-config` |
| Install or update them | `POST /v1/projects/:id/skills-sync` `{"config"}`: without `config`, the `pollen.yaml` of the repository is used |
| The `pollen.yaml` of the new projects of a group | `GET` or `PUT /v1/groups/:id/skills-config` `{"content"}` |

- `name` has lowercase letters, digits and hyphens. `branch` is the default branch without it; a new one is created from there, for a merge request.
- Use these routes rather than a commit of your own: they keep the links right. Never write between the `gitness:skills` lines of `AGENTS.md`.
- A skill with a `source` was installed: a change makes it the project's own, and the updates leave it alone. With an `error`, the agents can't read it: say why, and propose to correct it.
- To write a good one: a description with the words of the task, then short steps, the commands to run and what done looks like. Start from what the repository really does: read its files first.

`pollen.yaml` is the file of [pollen](https://github.com/groupbees/pollen), in its version 2:

```yaml
version: 2
repos:
  - repo: https://github.com/acme/skills   # or the address of a project of this instance
    revision: v1.2.0                       # a tag, a branch or a commit
    skills:
      - path: skills                       # a skill, or a directory of skills
        recurse: false
        exclude: ^draft
discovery:
  - url: https://skills.example.com        # publishes /.well-known/agent-skills/index.json
    skills:                                # all of them without this list
      - name: pdf
```

## Administration

For the administrators only: the others get a 403.

| To do | Call |
|---|---|
| Back up the instance | `POST /v1/backup`, without a body |
| Delete the older backups, then back it up | `POST /v1/backup` with `{"purge_old_backups": true}`, only when the user asks for this deletion: if the new one fails, none is left |
| Follow a backup | `GET /v1/backup/:id` |
| The backups, the last one first | `GET /v1/backup` |
| Where the files are, and the last move | `GET /v1/storage` |
| The Prometheus metrics, series by series | `GET /v1/admin/metrics?search=http_requests&labels[]=method%3DGET&labels[]=status%3D500`, and `GET /v1/admin/metrics/labels?search=route` for the labels |
| The look: default theme, logos, CSS | the `gitness_appearance` tool, or `GET` and `PUT /v1/appearance`: read the `appearance` skill first |
| Move the files to the object storage, or back | `POST /v1/storage/move`, without a body |

- A backup runs on the server and goes on after the answer (202): give its `id` and its `path`, then read it again when the user asks. `status` is `running`, `success` or `failed`; never say that it's done while it's `running`. The file of a backup which has a `deleted_at` isn't there anymore.
- A metric has a `value`, or a `count` and a `sum` when it's a histogram: the average is `sum / count`. They start again from zero with the server, and each instance has its own.
- 409 means that one is already running: find it in the list.
- `new_files` tells where the new files go: the disk, or a bucket (`s3://…`), which only the environment variables of the server change. A move brings the older ones there and takes them away from their old place: ask before, then follow it with `GET /v1/storage`.
- The archive has the repositories, the avatars and the attached files, the LFS objects, the database and the secrets, but neither the artifacts nor the logs of the jobs. It can't be downloaded through the API, and there is no route to restore it.

## Out of reach

These paths are refused, whatever the user's permissions: the access tokens, the deploy tokens and keys, the SSH and GPG keys, the CI/CD variables, the GitOps bump rules, the mirror rules, the triggers, the webhooks, the integrations with the chats, the secure files, the Vault of the instance, its infrastructure providers, the settings and the keys of the container registry and of the packages, the OAuth and SAML applications, the passwords, the sessions, the second factors, the registration of runners, and everything under `/v1/ai/`.

Explain where to do it yourself instead: in the settings of the project, *Repository > GitOps bump rules* writes the version of the project in the repository of a deployment, *Repository > Mirror rules* pushes its protected branches to another repository, such as on GitHub, once their pipeline is all green or at each push without any CI/CD, and *Integrations* chooses the chats and the events they are told, the bumps and the mirrors too. An administrator has *Admin area > Integrations* for the whole instance, and *Admin area > Vault* to connect a HashiCorp Vault or an OpenBao: the source of a CI/CD variable can then be a path in it, such as `/secrets/team/shop:access_key`, for the protected branches and tags only. There, an administrator, and nobody else, can also browse the secrets of its KV engines, add, change or delete their entries, and share one with *Wrap*: it gives a token which reads the secret once, before it expires, with *Unwrap* or `vault unwrap`. The other tools of a team, such as a wiki, can sign their users in with gitness over OpenID Connect, OAuth2 or SAML: they're registered in *User settings > Applications*, in *Settings > Applications* of a group, or in *Admin area > Applications*, which also has the SAML ones. A user links their account to the SAML provider of the instance in *User settings > Account and two-factor authentication*. With *Admin area > Infrastructure*, where an administrator connects CWCloud, the owner of a scion project or of a group can switch on *Create the bucket* when they choose the object storage. Never ask for a secret or for such a token in the conversation.
