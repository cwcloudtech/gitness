# ai-instruct-1

Recreate `~/gitlab` (CE) in go+chi and react following the architecture of `~/cwclock`.

* gitness-api (go)
* gitness-ui (react)
* gitness-runner (go)
* gitness-cli (go)

## UX/UI

* Similar UI/UX (gitlab it's in vue.js but I want it in react and in SPA)
* Logo in [`assets/gitness-logo.svg`](./assets/gitness-logo.svg)

## Rules

* I want to keep the same PostgreSQL database but with a new Flywaydb migration system. The first migration must be transparent on an existing database (`if not exists` etc).
* The same filesystem : git directories, jobs logs and artifacts, etc
* Same environment variables in jobs
* Configuration : everything in environments variables, no config file
* Same API endpoints, including webhook for issue, merge requests, releases, etc
* Same CICD system and auto-devops system : an existing gitlab runner should continue to work with replacement
* Same issue and kanban board system with labels and so on

No AI features coming from gitlab.

=> Switching from gitlab to gitness should be completely transparent

On the same model of `~/cwclock` I want a local docker-compose to build and run the full stack and a `VERSION` file set to `0.0.1` and same CICD

Single binary also for async jobs like deleting old repos etc using goroutines.

I want it lighter.

## Some new features

* Personal access token should be kept longer : in gitlab it's stopped after one year but I prefer to have unlimited access
* OTEL/Prometheus metrics, logs and traces
* Discord notifyer
* OAS `/` route that document well the payloads
* `/v1/ai/mcp` route like cwcloud and embeded skills to use the API
* Same AI subscriptions and assistant feature (shareable with other users or entire groups)
* `/v1/ai/adapter` endpoint for cwcloud
* OIDC using Google, Github or Keycloack like cwcloud (do not re-use how it's implemented in gitlab)
* MFA/TOPT like cwclock (do not re-use how it's implemented in gitlab)
* Go cli like `~/cwc` with also embedded MCP server and agent

## Licence

MIT licence like cwclock (use the same LICENCE file).


## Implementation (shipped, 0.0.1)

Everything is documented in [gitness-doc](../gitness-doc/docs/README.md) (English and French), with a [tutorial to migrate an Omnibus GitLab](../gitness-doc/docs/migrate-from-gitlab.md).

### What was delivered

| | |
|---|---|
| `gitness-db/migrations` | Flyway 10. The first migration is the schema of GitLab CE, for an empty database only. The database of an existing GitLab (any 19.x) begins after it (`baselineVersion=1`), and the next ones only add the tables of gitness. `beforeMigrate.sql` refuses a GitLab older than 19.0, `beforeValidate.sql` repairs the databases which 0.0.4 refused. PostgreSQL 13 to 17 |
| `gitness-api` | Go/chi, one binary: REST API v4, git over HTTP and SSH, LFS, webhooks, CI/CD engine, runner protocol, artifacts, Auto DevOps, background jobs. The queue, the locks and the schedules are in PostgreSQL, so that several instances can run |
| `gitness-ui` | React SPA in 8 languages (en, fr, es, it, de, ar from right to left, zh, ru), the themes of GitLab (orange buttons by default), SEO and Open Graph for the public pages |
| `gitness-runner` | docker, docker-windows, docker-autoscaler, kubernetes, shell, ssh, instance, custom, virtualbox, parallels. Image, binaries, `.deb`, `.rpm` |
| `gitness-cli` | Cobra, `pretty`/`json`/`table`, `gitness admin`, MCP server and agent. Only needs a personal access token |
| `helm`, `docker-compose*.yml`, `ci`, `.gitlab-ci.yml` | A push lints, tests and runs gosec. A bump of `VERSION` delivers the images that changed on `CI_REGISTRY` (`<version>` and `latest`), then `ci/app/upgrade-version.py` upgrades the infrastructure repositories, like in cwmerch. `ci/common/mirror.sh` pushes `main` to GitHub. A tag releases the CLI and the runner with goreleaser |

* `.gitness-ci.yml` is read first, then `.gitlab-ci.yml`, unless the project has another name in its settings.
* New features: unlimited personal access tokens, OTEL/Prometheus, Discord, OpenAPI on `/`, `/v1/ai/mcp`, `/v1/ai/adapter`, AI subscriptions and assistant shared with users and groups, prompt for an external chat, `/v1/health`, `/v1/manifest`.
* MFA: the second factors of GitLab are in its database and are taken over (with its `otp_key_base`). OIDC: GitLab has it in its configuration file, so it's redone with environment variables.

### E-mails (0.0.2)

* `gitness-api/internal/mail`: one adapter for each provider (CWCloud, Brevo, SendGrid, SMTP), like `internal/adapters/emails` of cwcloud. The first one which is set sends, like in cwmerch. Everything is in the database (`V5__mail.sql`), the secrets are encrypted.
* The queue is `gitness_jobs`, with its own workers. A refusal of the provider isn't tried again, the other failures are.
* Notifications with the levels, the subscriptions and the API of GitLab (`notification_settings`), forgotten password, confirmation of the addresses, invitation of a user, security notices. In the 8 languages.
* See [E-mails](../gitness-doc/docs/emails.md).
* Fixed on the way: the runners of a project or a group got an error 500 when they asked for a job.

### First administrator (0.0.3)

`GITNESS_ADMIN_USERNAME`, `GITNESS_ADMIN_EMAIL` and `GITNESS_ADMIN_PASSWORD`: when the three are set, the API creates this administrator at its start, unless the username or the address already is the one of an account (`EnsureAdmin` in `gitness-api/internal/core/users.go`). `.env.example` has `admin` / `changeit`, which `docker-compose-gitlab.yml` doesn't apply to a GitLab which is taken over.

### Toasts and correlation id (0.0.4)

* `gitness-ui/src/ui/toast.jsx`: react-toastify with the options of cwclock. Each error of the API is a red toast instead of a message in the page, each action which changes something is a green one (`tell`). They live in the dialog which is open, to stay clickable.
* The id of the request is shown like in cwcloud (`message, CID: …`), except for a sign-in which is refused. It's in the `X-Cid` header, in the body of each error (`cid`) and in the logs.
* What describes the content stays in the page: errors of a CI file, reason of a failed job, AI consoles.

### Any GitLab 19.x (0.0.5)

0.0.4 refused the databases older than GitLab 19.8. Now any 19.x is taken over, from the 19.0, and GitLab's own tables are never changed. The columns which came after the 19.0 are optional in the code (`db.HasColumn`): `ci_runners.uuid`, `merge_request_reviewers.updated_at`, `ci_instance_variables.hidden`. Checked on the schemas of 19.0.0 and 19.7.0 with PostgreSQL 13, and on an empty database: same answers of the API, pipelines included.

### The ids of an old GitLab (0.0.6)

A GitLab created before 2024 keeps `integer` ids where the newer ones have `bigint`: `namespaces.traversal_ids` is `integer[]`, and `V2` failed on it. GitLab's columns stay as they are, gitness works with both types:

* `V6` replaces the functions of the rights: they go down the groups with `parent_id` instead of comparing arrays. `beforeEachMigrate.sql` lets `V2` and `V3` pass without checking theirs, so that the files already applied elsewhere don't change.
* In the API, an array of ids is compared with a parameter, which takes the type of the column, and an id used twice in an `INSERT` or an `UPDATE` says its type (`$1::bigint`).

Checked on PostgreSQL 13 with the schema of 19.7 and 535 columns in `integer`, next to a new database: same rights and same answers for the 240 `GET` routes, projects, groups, merge requests, pipelines and runners, without any SQL error.

### Documentation site (0.0.7)

`gitness-doc` is a Docusaurus site like the wiki of uprodit (English, French in `i18n/fr`, local search), with a contact form which uses the `contactreq` API of cwcloud like cwcloud-website. The home page (`src/pages/index.mdx`, French in `i18n/fr/docusaurus-plugin-content-pages`) has the blocks and the image slider of cwmerch.eu, with screenshots of a demonstration instance in both languages; the documentation is under `/docs`. The `gitness-doc` image (nginx) is delivered with the others: its address and the contact form are environment variables, written in the site when it starts. The `gitness` role of infra-playbook deploys it when `gitness_doc_enabled` is true, on https://www.gitness.eu for cwcloud.

### Look of GitLab (1.0.0)

* `Avatar` (`src/ui/bits.jsx`): nothing is drawn behind a picture, which may be transparent. Without one, the letter has GitLab's translucent colors, picked by the id like GitLab does.
* `src/ui/ci.jsx`: the status icons of `@gitlab/svgs` (MIT) and GitLab's colors. Like in GitLab, the icon of what runs doesn't turn.
* `src/styles.css`: the palette of `@gitlab/ui` (MIT), the page as a sheet on the frame, and the glow of the frame and of the sign-in page, made of CSS gradients instead of GitLab's pictures.

### Languages of a repository (1.0.0)

`internal/api/languages.go` detects them with go-enry, the Go port of GitHub's Linguist that Gitaly uses: only the programming and markup languages, without what is vendored, generated or documentation, and with the `linguist-*` attributes of `.gitattributes`. The result is kept in memory for the last commit of each project. It also gives `CI_PROJECT_REPOSITORY_LANGUAGES`. The `.gitattributes` of this repository marks the schema of GitLab as generated.

### Search and keyboard shortcuts (1.0.1)

Like GitLab: `/` opens "Search or go to…" (`src/layout/Palette.jsx`: places, pages, actions, projects, groups, users, issues, files, with the `>`, `:`, `@` and `~` of GitLab) and `?` lists the shortcuts with a search (`src/layout/Shortcuts.jsx`, keys in `src/lib/shortcuts.js`). The search of the top bar opens the first one. `GET /projects/:id/repository/tree` has a `search` parameter of its own to find a file. The shortcuts of the pages that gitness doesn't have, and the ones inside an issue, a merge request or a diff, aren't there.

### Cancel of a pipeline (1.0.1)

`cancelJobs` (`internal/api/ci_process.go`) always forces: the jobs are `canceled` at once, the ones already `canceling` too, whoever cancels (a user, a newer pipeline, a failed job). The runner learns it from the answers to its requests and kills the script; `gitness-runner` asks every 5 seconds when the job writes nothing. The cancel of a single job stays soft, and forces the second time.

### Logs and variables of the jobs (1.0.2)

* The page of a job reads its log and the job in parallel (`gitness-ui/src/pages/job.jsx`), the API reads the job once, and a refresh doesn't cancel the previous one when it's slow (`useApi.js`). The connections of gitness turn the JIT of PostgreSQL off, unless the URL sets it.
* `CI_REGISTRY_USER` and `CI_REGISTRY_PASSWORD` are given to every job, even without `GITNESS_REGISTRY`, like GitLab does whatever its documentation says. `ci/app/compute-env.sh` prefers `CI_REGISTRY_USERNAME`, the variable of the repository.
* A CI/CD variable is renamed with `new_key` (API, interface, CLI) at the three levels. A hidden one keeps its value when none is written.

### Audit trail and IP addresses (1.1.0)

Ported from cwcloud (`internal/ipguard`, `internal/geo`, `V112`) and cwclock.

* `V7__audit_and_ips.sql`: `gitness_ips` (geo and ban in jsonb), `gitness_ip_users`, `gitness_audit`, seeded with the addresses of the open sessions.
* `internal/core/audit.go`: each request has a `Trail`, filled by the layers which answer it, and written in the background. The bans are kept 20 seconds in memory; the last list stays when the database doesn't answer. `internal/geo`: ip-api.com, then ipinfo.io.
* `internal/api/audit.go`: `/v1/admin/ips` (list, stats, ban, unban, locate) and `/v1/admin/audit`. 409 `ip_ban_admin` for an address seen with an administrator, 409 `ip_ban_self` for one's own, 403 `ip_banned` for a banned visitor. The SSH connections are refused too.
* Audited: every write of a declared route, the sign-ins and the pushes. Not the runners, nor the values of the parameters. An administrator who uses `sudo` is recorded under their own name.
* `X-Real-Ip` is only believed from a private network or `GITNESS_TRUSTED_PROXY`: before, a direct request to the API could choose its address.
* Interface: `src/pages/audit.jsx` (`/admin/ips`, `/admin/audit`, card on the page of a user). CLI: `gitness admin ip` and `gitness admin audit`.

### Chat button (1.1.0)

The round button of cwmerch (`VisitorChat.jsx`), for the users who have an AI subscription, their own or a shared one: `src/ui/ChatButton.jsx` and `ChatWindow.jsx`, on every page but the assistant's. The window and the page share `src/ui/Chat.jsx`, and `/-/assistant?conversation=<id>` opens a conversation. The assistant has a robot icon in the menu.

The version is in a badge at the bottom of the sidebar, as in cwcloud. The pipelines of this repository are in `.gitness-ci.yml`.

### Downloads, chat and authors of the commits (1.1.1)

* `/-/releases/<tag>/downloads/<path>` and `permalink/latest` answer the file (`releaseFile` in `internal/api/releases.go`), through a location of nginx. The addresses which GitLab stored with two slashes (`https://host//-/project/…`) are accepted.
* The page of the assistant follows `CwaiChat` and `SecondarySidebar` of cwcloud-ui: a narrow column of conversations, grouped by date, with a search, which can be closed.
* `GET /v1/commits?author=` (`internal/api/commits.go`): the latest commits of someone in every project that the caller may read, whatever the case and the accents, and with all the confirmed addresses of the account. It reads the 60 most recently active projects at most, `complete` tells it. `repository/contributors` has `order_by`, `sort`, `since` and `until`. The skill has a section “Who did what”, the CLI `gitness commit ls|get|contributors`.

### Licenses and pictures of the authors (1.1.2)

* `internal/api/licenses.go`: `GET /projects/:id?license=true` answers `license` and `license_url`, like GitLab. The file is LICENSE, LICENCE, UNLICENSE or COPYING at the root, whatever its case and its extension; its text is recognised by `google/licensecheck`, `other` otherwise. The result is kept for the last commit of each project.
* `internal/api/commit_authors.go`: each commit has an `author`, the account whose main, secondary (both confirmed) or private address (`12-alice@users.noreply.…`) signed it, null without any.
* `DELETE /v1/ai/conversations` deletes all the conversations of the assistant.

### Benchmark (1.1.3)

* `benchmark/run.py` fills a GitLab CE, measures it, then gitness takes over its database, its files and its address and is measured in the same way. Results in the documentation (`docs/benchmark.mdx`); the chart (`src/components/Footprint`, with `src/data/benchmark.json`) is also on the home page.
* It showed that a push was slower than GitLab's: each hook of git starts the binary of the API, which computed a bcrypt hash at each start (`internal/core/users.go`). A push went from 0.61 s to 0.10 s.

### Reference projects

cwclock (structure, MFA, OIDC, AI subscriptions, CI/CD), cwcloud (health, manifest, adapter, MCP), cwmerch (SEO, Open Graph), uprodit (delivery of the images that changed), edtctl and cwc (CLI, output formats, `admin`), goreleaser as in the other CLIs.

### Checked

The API, the pipelines and two instances at the same time on PostgreSQL 13 and 17. An official `gitlab-runner` and `gitness-runner` (docker, kubernetes, shell). The Compose stack and the chart, on a new installation. The `.deb` and `.rpm` on Debian 12 and Rocky 9.

### Not checked

* A real GitLab in production: do the tutorial on a copy first.
* `docker-windows`, `virtualbox` and `parallels` on real machines, the Windows binaries.
* Several API machines on a shared volume (NFS), the real OIDC providers, the real Discord, the publication of a release.
* The translations haven't been read by native speakers.
* The e-mails with the real CWCloud, Brevo, SendGrid and an SMTP server with TLS: only with local servers which imitate them.

### Not done

* Answers by e-mail, summary of a push by e-mail.
* PostgreSQL 10 to 12: the schema of GitLab needs the version 13.
* Container and package registries, Pages, object storage, SAML, LDAP, WebAuthn, OAuth provider, GraphQL: see [Differences with GitLab](../gitness-doc/docs/differences-with-gitlab.md).
* The `deploy` job upgrades `roles/gitness` of infra-playbook (`ci/app/upgrades/main.json`): it hasn't run for real yet.
