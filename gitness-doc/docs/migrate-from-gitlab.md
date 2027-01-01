---
description: "Replace a GitLab Omnibus by Gitness without export or import: restore a dump of its PostgreSQL database, mount its directory in the container, and start."
tags:
  - gitness
  - GitLab
---

# Migrate a GitLab Omnibus to Gitness

Gitness uses GitLab's own database schema and directories. There is no export and no import: you give it the database of GitLab or a dump of it, you mount the directory of the machine in the container, and you start.

Without access to its machine, or for a part of its groups only, [copy it with its API](./synchronize.md). If your projects are on gitlab.com, follow [this tutorial](./move-from-gitlab-com.md).

At the end, the users, passwords, personal access tokens, SSH keys, projects, issues, merge requests, CI variables and pipelines are the same, at the same addresses.

## What to check first

| Check | Why |
|---|---|
| GitLab Community Edition **19.x** | Any 19 version, from the 19.0. Upgrade an older GitLab first, and in every case wait for its background migrations (*Admin > Monitoring > Background migrations*). |
| Files on the disk, not in an object storage | It's the way which was tried. See [object storage](#object-storage). |
| PostgreSQL **13 or later** | The PostgreSQL of GitLab Omnibus 19 is a 17, so your dump comes from a 17. Gitness doesn't need it. The Compose file starts a 17. See [an older PostgreSQL](#an-external-or-older-postgresql) to use yours. |
| Docker with the Compose plugin | On the GitLab machine, or on another one which mounts the same directory. |
| A snapshot of the machine | Gitness writes in the same repositories. With a copy of the database, the snapshot is the only way back to the exact state of before. |

Some parts of GitLab are not in Gitness yet. Their data stay in place, untouched, but nobody serves them: Kubernetes agents, LDAP sign-in. The images and the packages have to be pushed again, to [the registries of Gitness](./registry.md), and the jobs of [Pages](./pages.md) to be run again. Read [the differences with GitLab](./differences-with-gitlab.md), and don't migrate yet if you need one of them.

:::tip
Do it once on a copy of the machine, with another address. You will know how long it takes, and what your users will see. Don't set an [e-mail provider](./emails.md) on this copy: your users would receive its notifications.
:::

## Recommended: first move GitLab to an external PostgreSQL

Do it if your GitLab still uses the PostgreSQL of the Omnibus package. It's a change of GitLab alone, which you can make days before the migration. Then GitLab and Gitness use **the same database**, not a copy:

- you can [run both for a while](#run-both-for-a-while), and compare them;
- you can go back to GitLab at any time, with everything that was done in Gitness.

If GitLab already has an external PostgreSQL, go to [the step 1](#1-get-the-encryption-key). To migrate in one go, with a copy of the database, you can skip this part too.

1. Prepare a server with the PostgreSQL that your GitLab asks for: [17 or 18 for GitLab 19](https://docs.gitlab.com/install/requirements/). Gitness is less strict, but GitLab has to work with it too. As its superuser, with `psql`:

```sql
CREATE USER gitlab WITH PASSWORD '<password>';
CREATE DATABASE gitlabhq_production OWNER gitlab;
\c gitlabhq_production
CREATE EXTENSION btree_gist;
CREATE EXTENSION pg_trgm;
CREATE EXTENSION amcheck;
```

2. Take a snapshot of the machine, then stop GitLab and copy its database:

```shell
sudo gitlab-ctl stop
sudo gitlab-ctl start postgresql
sudo -u gitlab-psql /opt/gitlab/embedded/bin/pg_dump -h /var/opt/gitlab/postgresql -Fc gitlabhq_production > gitlab.dump
/opt/gitlab/embedded/bin/pg_restore -h db.example.com -U gitlab -d gitlabhq_production --no-owner --no-acl --no-comments --exit-on-error gitlab.dump
/opt/gitlab/embedded/bin/psql -h db.example.com -U gitlab -d gitlabhq_production -c ANALYZE
```

3. Tell GitLab to use it, in `/etc/gitlab/gitlab.rb`:

```ruby
postgresql['enable'] = false
gitlab_rails['db_adapter'] = 'postgresql'
gitlab_rails['db_encoding'] = 'unicode'
gitlab_rails['db_host'] = 'db.example.com'
gitlab_rails['db_port'] = 5432
gitlab_rails['db_username'] = 'gitlab'
gitlab_rails['db_password'] = '<password>'
gitlab_rails['db_database'] = 'gitlabhq_production'
```

```shell
sudo gitlab-ctl reconfigure
sudo gitlab-ctl restart
```

4. Sign in to GitLab, open a project and push a commit. The former database stays in `/var/opt/gitlab/postgresql`, but nobody writes in it anymore: it's only a backup of this moment.

See also [GitLab's documentation](https://docs.gitlab.com/administration/postgresql/external/).

## 1. Get the encryption key

The tokens and the CI variables are encrypted in the database. Gitness needs GitLab's key to read them:

```shell
sudo jq -r '.gitlab_rails.db_key_base | if type == "array" then last else . end' /etc/gitlab/gitlab-secrets.json
```

Two-factor authentication has its own key:

```shell
sudo jq -r '.gitlab_rails.otp_key_base' /etc/gitlab/gitlab-secrets.json
```

Keep them as you would keep a password. Without the first one, the CI variables are lost. Without the second one, the users who have two-factor authentication can't sign in until an administrator resets it.

## 2. Stop GitLab and dump the database

:::info
GitLab uses [an external PostgreSQL](#recommended-first-move-gitlab-to-an-external-postgresql)? There is nothing to dump: only stop GitLab, with the last commands of this step. To keep it running, see [Run both for a while](#run-both-for-a-while).
:::

Only PostgreSQL stays up, for the time of the dump:

```shell
sudo gitlab-ctl stop
sudo gitlab-ctl start postgresql
```

```shell
sudo -u gitlab-psql /opt/gitlab/embedded/bin/pg_dump -h /var/opt/gitlab/postgresql -Fc gitlabhq_production > gitlab.dump
```

Then stop everything, and prevent GitLab from starting again with the machine. **With a copy of the database, GitLab and Gitness must never run together on the same files**: each one would ignore what the other does.

```shell
sudo gitlab-ctl stop
sudo systemctl disable --now gitlab-runsvdir
```

## 3. Configure Gitness

```shell
git clone https://gitness.cwcloud.tech/oss/gitness.git
cd gitness
```

Create a `.env` file:

```shell
# The directory of GitLab, mounted as it is
GITNESS_DATA=/var/opt/gitlab

# The keys of the step 1
GITNESS_DB_KEY_BASE=<db_key_base>
GITNESS_OTP_KEY_BASE=<otp_key_base>

# The same address as external_url in /etc/gitlab/gitlab.rb
GITNESS_EXTERNAL_URL=https://gitlab.example.com
GITNESS_SSH_PUBLIC_PORT=2222

POSTGRES_PASSWORD=<a new password>
```

If GitLab uses an external PostgreSQL, give Gitness the same database in place of this last line, then add the tables of Gitness to it. The ones of GitLab don't change:

```shell
POSTGRES_HOST=db.example.com
POSTGRES_PORT=5432
POSTGRES_USER=gitlab
POSTGRES_PASSWORD=<password>
POSTGRES_DB=gitlabhq_production
```

```shell
docker run --rm -v "$PWD/gitness-db/migrations:/flyway/sql:ro" flyway/flyway:10-alpine \
  -url=jdbc:postgresql://db.example.com:5432/gitlabhq_production -user=gitlab -password='<password>' \
  -baselineOnMigrate=true -baselineVersion=1 migrate
```

Run this command again at each update of Gitness, before you start it.

With GitLab's Docker image, `GITNESS_DATA` is the directory which was mounted on `/var/opt/gitlab` (often `/srv/gitlab/data`), and `GITNESS_SSH_KEYS` the one which was mounted on `/etc/gitlab` (often `/srv/gitlab/config`).

### Sign-in with Google, GitHub or Keycloak

GitLab keeps these providers in `gitlab.rb`, which Gitness doesn't read. Write them again as [environment variables](./sign-in.md#from-gitlabrb), and add the new redirect address at the provider.

:::warning
If password sign-in is off in your GitLab, do it now: otherwise nobody could sign in to Gitness.
:::

### The mounted directory

These are the directories which Gitness uses. They are the default ones of Omnibus, so there is nothing to set:

| Content | Directory | Variable, if you moved it |
|---|---|---|
| Git repositories and wikis | `git-data/repositories` | `GITNESS_REPOS_PATH` |
| CI artifacts and archived job logs | `gitlab-rails/shared/artifacts` | `GITNESS_ARTIFACTS_PATH` |
| Logs of the running jobs | `gitlab-ci/builds` | `GITNESS_BUILDS_PATH` |
| Uploads (avatars, attached files) | `gitlab-rails/uploads` | `GITNESS_UPLOADS_PATH` |
| Git LFS | `gitlab-rails/shared/lfs-objects` | `GITNESS_LFS_PATH` |

These variables are paths **inside the container**: if a directory is on another disk, mount it too.

The container starts as root, looks at who owns the repositories (the `git` account of the machine, whatever its number) and takes this identity for good. It never changes the owner or the permissions of what is already there. `GITNESS_UID` and `GITNESS_GID` force another account.

### Git over SSH

`docker-compose-gitlab.yml` mounts the SSH host keys of the machine, read-only. Your users don't get the *host identification has changed* warning.

With Omnibus, git over SSH goes through the SSH server of the machine, on the port 22. Gitness has its own, so there are two choices:

- keep the port 2222 of the example. The users have to change the address of their clones to `ssh://git@gitlab.example.com:2222/group/project.git`;
- keep the port 22 for git, which changes nothing for them: move the SSH server of the machine to another port (`Port` in `/etc/ssh/sshd_config`), **check that you can still connect**, then set `GITNESS_SSH_PUBLIC_PORT=22`.

## 4. Restore the database

Skip this step if Gitness uses the database of GitLab.

```shell
docker compose up -d --wait db
```

```shell
docker compose exec -T db pg_restore -U gitness -d gitness --no-owner --no-acl --exit-on-error < gitlab.dump
```

:::info
Always restore before the first complete start: on an empty database, Gitness creates its tables and the restoration would fail.
:::

## 5. Start

```shell
docker compose -f docker-compose.yml -f docker-compose-gitlab.yml up -d --build
```

The administrator of `.env.example` isn't added to a GitLab which is taken over: its administrators keep their accounts and their passwords. To add one, set the three `GITNESS_ADMIN_*` variables in `.env`.

The migrations run first. On GitLab's database, they only add the tables of Gitness: the ones of GitLab are neither changed nor deleted. The first migration, which creates GitLab's schema, is only for an empty database.

If the database comes from an older GitLab, the migration stops at once with *this GitLab database is older than GitLab 19.0*, and changes nothing: upgrade GitLab first.

The database of the very first versions lacks a few columns. With GitLab 19.0, the CI/CD variables of the instance can't be hidden (*masked and hidden*): everything else is the same.

A GitLab created before 2024 keeps smaller ids (`integer` instead of `bigint`) in many tables. Gitness works with both, and doesn't convert them.

Check that the storage is the right one:

```shell
docker compose logs api | grep '"storage"'
```

`uid` has to be the number of the `git` account (`id -u git` on the machine), and `ssh_host_keys` must not be 0.

## 6. Put HTTPS in front

Omnibus had its own nginx for HTTPS. The interface of Gitness listens in HTTP on the port 3000, so put your usual reverse proxy in front of it. With [Caddy](https://caddyserver.com), which gets the certificate by itself:

```
gitlab.example.com {
    reverse_proxy localhost:3000
}
```

## 7. Check

- Sign in with your usual account and password.
- Open a project, an issue with an attached file, a merge request, an old job log.
- Clone and push, over HTTPS and SSH.
- Look at *Settings > CI/CD > Variables* of a project. If the page fails, the key of the step 1 is wrong.
- Run a pipeline. The GitLab runners need nothing: they have the same address and the same token.

## Run both for a while

It only works when GitLab and Gitness use [the same external database](#recommended-first-move-gitlab-to-an-external-postgresql) and the same directories. What you do on one side is then on the other: pushes, issues, merge requests, users, pipelines.

Leave GitLab running at the step 2, and give Gitness another address, with `GITNESS_EXTERNAL_URL=https://gitness.example.com`. When you're ready, stop GitLab and give its address to Gitness.

Meanwhile:

- keep the projects in git: GitLab can't read a [scion](./scion.md) one;
- keep the runners on one address only. A scheduled pipeline starts on one side or the other;
- set the [e-mail provider](./emails.md) on one side only, otherwise some reminders are sent twice;
- don't upgrade GitLab: its migrations change the tables which Gitness is using;
- if GitLab doesn't show a branch or a commit pushed in Gitness, empty its cache with `sudo gitlab-rake cache:clear`;
- what only Gitness has, such as its [registries](./registry.md), its [Pages](./pages.md) or its rules, isn't in GitLab.

## Go back to GitLab

If some projects are of the type scion, [convert them to git](./scion.md#convert-an-existing-project) first: GitLab can't read them. Apart from them, going back is safe: Gitness uses GitLab's schema and directories, and it adds only its own `gitness_` tables, which GitLab ignores. Nothing of GitLab's is converted or locked, so GitLab can start again at any time:

```shell
docker compose down
sudo systemctl enable --now gitlab-runsvdir
sudo gitlab-ctl start
```

What GitLab finds depends on the database Gitness used:

- **GitLab's own database** (you [moved it to an external PostgreSQL first](#recommended-first-move-gitlab-to-an-external-postgresql), and `POSTGRES_HOST` is this server): GitLab sees everything that was done in Gitness, issues, merge requests, users and pipelines, because it reads the same tables. The repositories and the directories are the same too, so the pushes and the artifacts are there.
- **A database restored from the dump** (the default of the Compose file, or [your own server](#an-external-or-older-postgresql)): it is a copy, so GitLab's original database is untouched, and it doesn't contain what was done in Gitness since the dump. The repositories and the directories are still shared, so the pushes and the artifacts are there. To bring the rest back, dump the database of Gitness and restore it in GitLab's, or restore the snapshot of the machine to forget everything.

Accounts created in Gitness with a role of its own are seen by GitLab as external users who can't create projects or groups: see [sign in](./sign-in.md).

## An external or older PostgreSQL

:::warning
This part makes **a copy** of GitLab's database, which GitLab doesn't read: it will see nothing of what is done in Gitness. To share the same one, [move GitLab to the external PostgreSQL first](#recommended-first-move-gitlab-to-an-external-postgresql).
:::

To use your own server instead of the container, create an empty database and restore the dump in it (step 4), run the migrations, then set `POSTGRES_HOST`, `POSTGRES_PORT`, `POSTGRES_USER`, `POSTGRES_PASSWORD` and `POSTGRES_DB` in the `.env` file:

```shell
docker run --rm -v "$PWD/gitness-db/migrations:/flyway/sql:ro" flyway/flyway:10-alpine \
  -url=jdbc:postgresql://db.example.com:5432/gitness -user=gitness -password=<password> \
  -baselineOnMigrate=true -baselineVersion=1 migrate
```

The user of the database must be allowed to create the extensions `btree_gist` and `pg_trgm`.

Gitness works from PostgreSQL 13. A dump made by PostgreSQL 17 can't be restored as it is in an older version, because three of its instructions don't exist there. This command rewrites them:

```shell
pg_restore -f - --no-owner --no-acl gitlab.dump \
  | sed -e '/^SET transaction_timeout/d' -e '/^.restrict /d' -e '/^.unrestrict /d' \
        -e 's/ NULLS NOT DISTINCT//' \
        -e 's/ON DELETE SET NULL ([a-z_, ]*)/ON DELETE SET NULL/' \
        -e 's/pg_inherits.inhdetachpending/false/' \
  | psql -v ON_ERROR_STOP=1 -h db.example.com -U gitness -d gitness
```

:::warning
`sed` reads the data too, not only the structure: a text which has exactly these words (an issue about PostgreSQL, for instance) would lose them. Prefer PostgreSQL 17 when you can.
:::

PostgreSQL 10, 11 and 12 can't work: GitLab's schema has triggers on partitioned tables which only exist since the 13.

## Object storage

If the artifacts, the uploads or the LFS files of your GitLab are in an object storage, the sure way is to bring them back to the disk before the step 2, with GitLab still running. Remove the object storage from `/etc/gitlab/gitlab.rb`, following [GitLab's documentation](https://docs.gitlab.com/administration/object_storage/), then:

```shell
sudo gitlab-rake gitlab:artifacts:migrate_to_local
sudo gitlab-rake gitlab:lfs:migrate_to_local
sudo gitlab-rake gitlab:uploads:migrate_to_local:all
```

Once Gitness runs, it can [move them to a bucket](./configuration.md#move-the-files) again.

Gitness gives its files the names GitLab gives them in its buckets, and reads the same columns of the database. So it should also be able to keep the buckets of GitLab as they are, one by kind of files:

```shell
GITNESS_S3_ENDPOINT=https://s3.example.com
GITNESS_S3_ACCESS_KEY=...
GITNESS_S3_SECRET_KEY=...
GITNESS_S3_ARTIFACTS=gitlab-artifacts
GITNESS_S3_UPLOADS=gitlab-uploads
GITNESS_S3_LFS=gitlab-lfs
```

:::warning
This was **not tried** with the buckets of a real GitLab: the names come from its source code. Try it on copies of the database and of the buckets first.
:::

The git repositories are never in an object storage, neither in GitLab nor in Gitness.
