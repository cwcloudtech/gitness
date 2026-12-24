---
tags:
  - gitness
---

# Back up and restore

The API writes the backup of the whole instance in one file. It's for the administrators only.

## Start a backup

Create an access token with the `admin_backup` scope, in *User settings > Access tokens*. This scope is only offered to the administrators, and gives nothing but the backups. A token with the `api` scope works too.

```shell
curl -X POST -H "X-Api-Key: $TOKEN" https://git.example.com/v1/backup
```

Or with the [command line](./cli.md):

```shell
gitness admin backup create
gitness admin backup get 12
gitness admin backup ls -o table
```

Or ask the [assistant, or an MCP client](./ai.md): "back up the instance".

The answer comes at once (`202`), and the backup goes on in the server. Follow it with its `id`:

```shell
curl -H "X-Api-Key: $TOKEN" https://git.example.com/v1/backup/12
```

`status` is `running`, `success` or `failed`. The cause of a failure is in the logs of the API, with the `cid` of the error. A backup whose instance stopped becomes `failed` two minutes later.

Only one backup runs at a time, whatever the number of instances: the others are refused with a `409`.

## The file

It's in `GITNESS_BACKUP_DIR` (`/var/opt/gitlab/backups` by default), and only has its name once it's complete: `gitness-k3v7q2mz-20261224T030000Z.tar.gz`, with the date in UTC.

| In the archive | |
|---|---|
| `git-data/repositories/` | The repositories and the wikis |
| `gitlab-rails/uploads/` | The avatars and the attached files |
| `gitlab-rails/shared/lfs-objects/` | The LFS objects |
| `database.dump` | The database, in the format of `pg_restore` |
| `gitlab-secrets.json` | The keys which Gitness knows: `db_key_base`, and `otp_key_base` when it's set |

- **It holds the secrets of the instance**: keep it in a safe place. It can't be downloaded through the API.
- **The artifacts and the logs of the jobs aren't in it.** To keep them, copy the directories of [their variables](./configuration.md#files) too.
- The old backups aren't deleted: do it once they are copied elsewhere.
- The server needs the room of the dump and of the archive at the same time.
- `pg_dump` 17 is in the image: it reads PostgreSQL 13 to 17.

## Restore

There is no command for it yet. On an empty installation, whose API is stopped:

1. Put the files back in the data directory, with their owner:

   ```shell
   sudo tar -xpzf gitness-k3v7q2mz-20261224T030000Z.tar.gz -C /var/opt/gitlab git-data gitlab-rails
   ```

2. Restore the dump in a new database, before any migration. With a `pg_restore` 17:

   ```shell
   tar -xzf gitness-k3v7q2mz-20261224T030000Z.tar.gz database.dump gitlab-secrets.json
   createdb -h localhost -U gitness gitness
   pg_restore -h localhost -U gitness -d gitness --no-owner database.dump
   ```

   On a PostgreSQL older than 17, it says that `transaction_timeout` isn't known, and ignores this error.

3. Give the keys of `gitlab-secrets.json` to the API: `db_key_base` in `GITNESS_DB_KEY_BASE`, `otp_key_base` in `GITNESS_OTP_KEY_BASE`. Without them, the tokens and the CI variables can't be read anymore.
4. Start Gitness, in the same version or a newer one.
