---
tags:
  - gitness
---

# Configuration

Gitness has no configuration file: everything is in environment variables. Those of the runner are in [its page](./runners.md), those of the command line in [its own](./cli.md).

## Main settings

| Variable | Default | |
|---|---|---|
| `GITNESS_EXTERNAL_URL` | `http://localhost:3000` | Public address of the interface, the API and git over HTTP |
| `GITNESS_DB_KEY_BASE` | none, **required** | At least 32 characters. It encrypts the tokens and the CI variables: `openssl rand -hex 64`, or the `db_key_base` of the GitLab you take over |
| `GITNESS_ADMIN_USERNAME`, `GITNESS_ADMIN_EMAIL`, `GITNESS_ADMIN_PASSWORD` | none (`admin`, `admin@example.com`, `changeit` in `.env.example`) | An administrator, created at the start when the three are set and neither the username nor the address is the one of an account. An existing account never changes: neither its password nor its rights. At least 8 characters for the password |
| `GITNESS_ROOT_USERNAME`, `GITNESS_ROOT_EMAIL`, `GITNESS_ROOT_PASSWORD` | `root`, `admin@example.com`, drawn at random and written in the logs | The first administrator, only if there still isn't any |
| `GITNESS_SIGNUP_ENABLED` | empty | `true` or `false` lets or not anyone create an account. Empty: the setting of the administration |
| `GITNESS_SESSION_TTL_HOURS` | `336` | Life of a session |
| `GITNESS_ALLOW_LOCAL_WEBHOOKS` | `false` | Lets the webhooks reach the local network |
| `GITNESS_REGISTRY` | none | Address of your container registry, given to the jobs as `CI_REGISTRY` |
| `GITNESS_CORS_ALLOWED_ORIGINS` | none | Other sites whose pages may call the API, separated by commas |
| `GITNESS_TRUSTED_PROXY` | none | Reverse proxies which reach the API directly and whose `X-Real-Ip` is trusted, separated by commas. The private networks always are |
| `GITNESS_AUDIT_ENABLED`, `GITNESS_IP_GUARD_ENABLED`... | | See [Audit trail and IP addresses](audit.md) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `PORT` | `8080` | HTTP port of the API |

## Database

PostgreSQL 13 or later.

| Variable | Default |
|---|---|
| `POSTGRES_HOST` | `localhost` |
| `POSTGRES_PORT` | `5432` |
| `POSTGRES_USER` | `gitness` |
| `POSTGRES_PASSWORD` | `gitness` |
| `POSTGRES_DB` | `gitness` |
| `POSTGRES_SSLMODE` | `disable` |
| `POSTGRES_POOL_SIZE` | `20` |

## Files

The default values are the directories of a GitLab Omnibus.

| Variable | Default | |
|---|---|---|
| `GITNESS_DATA_PATH` | `/var/opt/gitlab` | The next ones are in it |
| `GITNESS_REPOS_PATH` | `…/git-data/repositories` | Repositories and wikis |
| `GITNESS_ARTIFACTS_PATH` | `…/gitlab-rails/shared/artifacts` | Artifacts and archived job logs |
| `GITNESS_BUILDS_PATH` | `…/gitlab-ci/builds` | Logs of the running jobs |
| `GITNESS_UPLOADS_PATH` | `…/gitlab-rails/uploads` | Avatars and attached files |
| `GITNESS_LFS_PATH` | `…/gitlab-rails/shared/lfs-objects` | Git LFS |
| `GITNESS_BACKUP_DIR` | `…/backups` | The [backups](./backup.md) |
| `GITNESS_UID`, `GITNESS_GID` | the owner of the repositories | The account which Gitness takes |

With Docker Compose, `GITNESS_DATA` is the directory of the **machine** which is mounted on `/var/opt/gitlab`.

## SSH

| Variable | Default | |
|---|---|---|
| `GITNESS_SSH_PORT` | `2222` | The port on which it listens |
| `GITNESS_SSH_PUBLIC_PORT` | `22` | The one the users see in the clone addresses |
| `GITNESS_SSH_HOST` | host of `GITNESS_EXTERNAL_URL` | The host they see |
| `GITNESS_SSH_HOST_KEY_DIR` | `…/gitness/ssh` | The host keys, created when there is none |

## Interface

For the `ui` image.

| Variable | Default | |
|---|---|---|
| `GITNESS_API_UPSTREAM` | `api:8080` | The API |
| `GITNESS_EXTERNAL_URL` | `http://localhost:3000` | For the link previews and the search engines |
| `GITNESS_TRUSTED_PROXY` | `127.0.0.1` | Address or network of your reverse proxy, whose `X-Forwarded-For` is trusted |

## Other settings

- [Sign-in](./sign-in.md): `GITNESS_OIDC_*`, `GITNESS_OTP_KEY_BASE`
- [AI](./ai.md): `GITNESS_AI_*`
- [Observability](./observability.md): `GITNESS_OTEL_*`, `DISCORD_TOKEN`
