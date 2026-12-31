---
title: "Configuration: the environment variables"
sidebar_label: "Configuration"
description: "Every environment variable of Gitness with its default value: database, addresses, storage, S3, security, AI and more. There is no configuration file."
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
| `GITNESS_SIGNUP_ENABLED` | empty | `true` or `false` lets or not anyone create an account. Empty: the setting of the administration, [with the role of the new accounts](sign-in.md#sign-up) |
| `GITNESS_NOINDEX` | `true` | Asks the search engines not to index the instance, until an administrator chooses in [*Appearance*](./appearance.md#search-engines) |
| `GITNESS_SESSION_TTL_HOURS` | `336` | Life of a session |
| `GITNESS_ALLOW_LOCAL_WEBHOOKS` | `false` | Lets the webhooks and the [synchronization](./synchronize.md) reach the local network |
| `GITNESS_REGISTRY` | none | Address of another container registry, given to the jobs as `CI_REGISTRY` in place of [the one of Gitness](./registry.md) |
| `GITNESS_PACKAGE_MAX_MB` | `5120` | Size of a file in the [package registry](./registry.md#packages), at most |
| `GITNESS_PAGES_URL` | none | Address of the [websites of Pages](./pages.md#install), such as `https://pages.example.com`: each group has its subdomain. Without it, they are published but not served |
| `GITNESS_PAGES_NAMESPACE_IN_PATH` | `false` | [One host](./pages.md#one-host) for all these websites, with the group in the path. Only the ones which everyone can read are then served |
| `GITNESS_CORS_ALLOWED_ORIGINS` | none | Other sites whose pages may call the API, separated by commas |
| `GITNESS_TRUSTED_PROXY` | none | Reverse proxies which reach the API directly and whose `X-Real-Ip` is trusted, separated by commas. The private networks always are |
| `GITNESS_AUDIT_ENABLED`, `GITNESS_IP_GUARD_ENABLED`... | | See [Audit trail and IP addresses](audit.md) |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `PORT` | `8080` | HTTP port of the API |
| `DISCORD_TOKEN` | empty | Discord webhook (`id/token`) of the [notices of the instance](./observability.md), such as each start, when Discord isn't set in the administration |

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

## Object storage

Without any of these variables, all the files are on the disk. With a bucket, the avatars and the attached files, the LFS objects, the artifacts, the logs of the finished jobs and the [backups](./backup.md) go to a storage with an S3 API: AWS, MinIO, Scaleway, OVHcloud, Ceph...

**The git repositories always stay on the disk.** The ones of the scion projects may go to a bucket, with [the settings of a group or of a project](./scion.md#storage-in-a-bucket) and not with these variables. Git needs a real file system: locks, renames which are done at once, and reads anywhere in big files. Don't mount a bucket as a directory (s3fs, Mountpoint...) for `GITNESS_REPOS_PATH`: the repositories would be slow, and could be damaged. The directory of the data also has the log of a job taken over from GitLab while it was running, and the files which are being received.

| Variable | Default | |
|---|---|---|
| `GITNESS_S3_BUCKET` | none | The bucket, which must exist, or a folder in it: `my-bucket/gitness` |
| `GITNESS_S3_ENDPOINT` | `https://s3.amazonaws.com` | Address of the storage |
| `GITNESS_S3_REGION` | `us-east-1` | |
| `GITNESS_S3_ACCESS_KEY`, `GITNESS_S3_SECRET_KEY` | none | Without them, the ones of AWS: `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, or the role of the machine or of the pod |
| `GITNESS_S3_PATH_STYLE` | `auto` | `true`: the bucket is in the path of the addresses, `false`: in the name of the host. `auto` is right for AWS and most of the others |
| `GITNESS_S3_UPLOADS` | `<GITNESS_S3_BUCKET>/uploads` | Another bucket (or `bucket/folder`) for these files, or `off` to keep them on the disk |
| `GITNESS_S3_LFS` | `<GITNESS_S3_BUCKET>/lfs-objects` | The same, for Git LFS |
| `GITNESS_S3_ARTIFACTS` | `<GITNESS_S3_BUCKET>/artifacts` | The same, for the artifacts and the logs of the jobs |
| `GITNESS_S3_BACKUPS` | `<GITNESS_S3_BUCKET>/backups` | The same, for the backups |
| `GITNESS_S3_WRITE` | `true` | `false`: the new files go to the disk, and the ones of the bucket are still read. It's the way [back](#move-the-files) |

Keep the bucket private: nobody but Gitness needs to read it. The files go through the API, which checks the rights: the users never get an address of the bucket. The key needs to list the bucket, and to read, write and delete its objects.

When the storage doesn't answer, git and the pages go on working, but not these files. At the start, the logs tell which places can be used (`object storage`) and which can't.

### Move the files

The database knows where each file is. When a bucket is configured, the new files go to it, and the older ones are still read on the disk. To move them too, with an administrator's token:

```shell
gitness admin storage move
gitness admin storage show
```

Or `POST /v1/storage/move` and `GET /v1/storage`. The move goes on in the server while Gitness is used. A file leaves the disk once it's in the bucket. If the server stops, the move goes on when it's back. If it ends as `failed`, the logs tell which files couldn't be moved: start another one. `missing` counts the files which the database knows but which weren't found.

The move always goes where the new files go. To come back to the disk, set `GITNESS_S3_WRITE` to `false`, start a move, then remove the bucket from the configuration once `bucket_files` is 0 everywhere.

The attached files of the groups and of the snippets, which GitLab has and Gitness doesn't show, stay where they are.

## SSH

| Variable | Default | |
|---|---|---|
| `GITNESS_SSH_PORT` | `2222` | The port on which it listens |
| `GITNESS_SSH_PUBLIC_PORT` | `22` | The one the users see in the clone addresses |
| `GITNESS_SSH_HOST` | host of `GITNESS_EXTERNAL_URL` | The host they see |
| `GITNESS_SSH_HOST_KEY_DIR` | `…/gitness/ssh` | The host keys, created when there is none |

## Scion

For the [scion projects](./scion.md), which work with a scion client, or with git.

| Variable | Default | |
|---|---|---|
| `GITNESS_SCION_URL` | scheme and host of `GITNESS_EXTERNAL_URL` | The address of the scion clients: `https://` and a host, without a path |
| `GITNESS_SCION_S3_ALLOW_PRIVATE_NETWORK` | `true` | `false`: the [buckets which the owners give](./scion.md#storage-in-a-bucket) can't have a private address. To set when the owners aren't people you trust |
| `GITNESS_SCION_CACHE_PATH` | `gitness-scion-cache` in the temporary directory | Where an instance [keeps what it has read from the buckets](./scion.md#the-copy-on-the-disk). Each instance needs its own directory |
| `GITNESS_SCION_CACHE_MB` | `2048` | The most it keeps there, in MB. `0`: nothing |
| `GITNESS_SCION_ZSTD_CACHE_MB` | `1024` | The most it keeps there of the files [compressed for the scion clients](./scion.md#the-copy-on-the-disk), in MB and on top of the other one. `0`: the files are sent without compression |

The clients speak gRPC over HTTPS. A reverse proxy in front of Gitness must send them with HTTP/2, which nginx does with `grpc_pass`:

```nginx
location /scion.v1. {
    grpc_pass grpc://127.0.0.1:3000;
    grpc_set_header Host $host;
    grpc_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    grpc_set_header X-Forwarded-Proto https;
    grpc_read_timeout 1h;
    grpc_send_timeout 1h;
}
```

`http2 on;` is needed in this `server`, and `client_max_body_size 0;` as for git. The rest of Gitness and the git projects work without it.

## Interface

For the `ui` image.

| Variable | Default | |
|---|---|---|
| `GITNESS_API_UPSTREAM` | `api:8080` | The API |
| `GITNESS_EXTERNAL_URL` | `http://localhost:3000` | For the link previews and the search engines |
| `GITNESS_TRUSTED_PROXY` | `127.0.0.1` | Address or network of your reverse proxy, whose `X-Forwarded-For` is trusted |

## Other settings

- [Sign-in](./sign-in.md): `GITNESS_OIDC_*`, `GITNESS_SAML_*`, `GITNESS_OTP_KEY_BASE`
- [AI](./ai.md): `GITNESS_AI_*`
- [Observability](./observability.md): `GITNESS_OTEL_*`
